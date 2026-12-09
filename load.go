package runatal

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// Load reads the payload that m names from r, verifies its exact size and SHA-256 before decoding, validates it
// against the snapshot contract and builds an immutable engine for opts.View.
//
// Any violation rejects the whole snapshot: errors wrap ErrInvalidSnapshot, ErrUnsupportedVersion or
// ErrEditionMismatch, or ErrInvalidView for the view. With PartnerView, Load accepts only a partner edition and
// checks the partner rules over the whole payload before indexing anything; a violation wraps ErrPartnerProvenance
// as well as ErrInvalidSnapshot. A payload error never quotes a value from the payload: it names a field path
// such as concepts[3].labels[1].sourceIDs and a fixed reason, or for malformed JSON a byte offset. A valid empty
// snapshot is accepted.
func Load(r io.Reader, m Manifest, opts LoadOptions) (*Engine, error) {
	want, err := opts.View.Edition()
	if err != nil {
		return nil, err
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	if m.Edition != want {
		return nil, fmt.Errorf("%w: manifest edition %q, view %s", ErrEditionMismatch, m.Edition, opts.View)
	}
	data, err := readBounded(r, m.Bytes)
	switch {
	case errors.Is(err, errTooLong):
		return nil, fmt.Errorf("%w: payload is longer than the manifest's %d bytes", ErrInvalidSnapshot, m.Bytes)
	case err != nil:
		return nil, fmt.Errorf("runatal: read payload: %w", err)
	case int64(len(data)) != m.Bytes:
		return nil, fmt.Errorf("%w: payload is %d bytes, manifest says %d", ErrInvalidSnapshot, len(data), m.Bytes)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return nil, fmt.Errorf("%w: payload SHA-256 does not match the manifest", ErrInvalidSnapshot)
	}
	var w wirePayload
	if err := decodeStrict(data, &w); err != nil {
		return nil, fmt.Errorf("%w: payload: %w", ErrInvalidSnapshot, redactJSON(err))
	}
	b := newBuilder(opts.View)
	if err := b.build(&w, &m); err != nil {
		return nil, err
	}
	return b.e, nil
}

// builder validates a decoded payload and builds the engine.
type builder struct {
	e          *Engine
	partner    bool   // the partner edition: no inheritance, only permitted sources (see partner.go)
	permitted  []bool // partner edition: per catalog source, whether it is permitted for partners
	sourceIdx  map[string]int
	schemeIdx  map[string]int
	standards  map[string]*standardRecord
	conceptIdx map[string]int
	factIDs    map[string]struct{} // preferred label, label and example IDs
	entryIdx   map[string]int      // lookup entry ID -> entries index
	stdVocab   []int               // perspectives with standardVocabulary, sorted
	sets       map[string][]int    // interned source sets, see intern
}

type standardRecord struct {
	index    int      // position in standards[]
	ref      Standard // Name and Documentation are "" when absent
	english  string   // "" when absent
	sources  []int
	anchored bool // some concept anchors it with exact or close
}

func newBuilder(v View) *builder {
	return &builder{
		e: &Engine{
			meta:         Metadata{View: v},
			perspectives: map[string]int{},
			contexts:     map[string]int{},
			words:        map[string][]int{},
			pointers:     map[string][]pointer{},
			vocab:        vocabulary{},
		},
		sourceIdx:  map[string]int{},
		schemeIdx:  map[string]int{},
		standards:  map[string]*standardRecord{},
		conceptIdx: map[string]int{},
		factIDs:    map[string]struct{}{},
		entryIdx:   map[string]int{},
		sets:       map[string][]int{},
		partner:    v == PartnerView,
	}
}

// Payload errors. Each names a field path and a fixed reason; none quotes a value from the payload, so a load error
// never carries fact text, source titles, URIs or IDs into a log.
var (
	errRequired      = errors.New("required")
	errExplicitEmpty = errors.New("explicitly empty")
	errUnknownValue  = errors.New("unknown value")
	errUnknownID     = errors.New("names no known ID")
	errListDuplicate = errors.New("lists one ID twice")
	errDuplicateFact = errors.New("duplicates another preferred label, label or example ID")
	errDuplicateRef  = errors.New("names the same target twice")
)

// fieldError is a payload violation at a field path such as concepts[3].labels[1].sourceIDs[0]. Its message is the
// path and a fixed reason, never a value from the payload.
type fieldError struct {
	path string
	err  error
}

func (e *fieldError) Error() string { return e.path + ": " + e.err.Error() }

func (e *fieldError) Unwrap() error { return e.err }

// at places err at the field path that format and args give (a member such as "sourceIDs", an element such as
// "labels[3]", or an index such as "[3]"), in front of the path err already has.
func at(err error, format string, args ...any) error {
	prefix := fmt.Sprintf(format, args...)
	fe, ok := err.(*fieldError) //nolint:errorlint // only an unwrapped path is continued; at never wraps one
	if !ok {
		return &fieldError{prefix, err}
	}
	if strings.HasPrefix(fe.path, "[") {
		return &fieldError{prefix + fe.path, fe.err}
	}
	return &fieldError{prefix + "." + fe.path, fe.err}
}

// invalid wraps a payload violation in ErrInvalidSnapshot.
func invalid(err error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, err) }

// duplicates reports a repeated ID or IRI by the position of its first occurrence.
func duplicates(list string, first int) error { return fmt.Errorf("duplicates %s[%d]", list, first) }

// build checks the header, applies the partner rules to the whole payload in the partner edition, and only then
// validates the structure and indexes it.
func (b *builder) build(w *wirePayload, m *Manifest) error {
	if err := b.header(w, m); err != nil {
		return err
	}
	if b.partner {
		if err := checkPartner(w); err != nil {
			return invalid(err)
		}
	}
	return b.index(w)
}

// index validates the payload's structure and builds the engine from it: the payload is the only input, and any
// violation discards everything built so far.
func (b *builder) index(w *wirePayload) error {
	steps := []func(*wirePayload) error{
		b.sources, b.perspectives, b.contexts, b.schemes, b.standardBundles, b.concepts, b.weights, b.standardPointers,
	}
	for _, step := range steps {
		if err := step(w); err != nil {
			return invalid(err)
		}
	}
	for form := range b.e.words {
		for word := range strings.SplitSeq(form, " ") {
			b.e.vocab[word] = struct{}{}
		}
	}
	b.e.conceptIdx = b.conceptIdx
	b.e.meta.Concepts = len(b.e.concepts)
	b.e.meta.LookupEntries = len(b.e.entries)
	b.e.meta.Sources = len(b.e.sources)
	return nil
}

// header checks the payload header against the supported versions and profiles and against the manifest.
func (b *builder) header(w *wirePayload, m *Manifest) error {
	if w.RequiredCapabilities == nil {
		return invalid(at(errRequired, "requiredCapabilities"))
	}
	if err := checkVersion(w.SchemaMajor, w.SchemaMinor, *w.RequiredCapabilities); err != nil {
		return err
	}
	if w.RulesVersion != rulesV1 && w.RulesVersion != rulesV2 {
		return fmt.Errorf("%w: payload rulesVersion is not %q or %q", ErrUnsupportedVersion, rulesV1, rulesV2)
	}
	for _, p := range []struct{ field, got, want string }{
		{"normalizationVersion", w.NormalizationVersion, normalizationProfile},
		{"weightPolicyVersion", w.WeightPolicyVersion, weightPolicyProfile},
	} {
		if p.got != p.want {
			return fmt.Errorf("%w: payload %s is not %q", ErrUnsupportedVersion, p.field, p.want)
		}
	}
	published, err := parseUTC(w.PublishedAt)
	if err != nil {
		return invalid(at(err, "publishedAt"))
	}
	switch {
	case w.SchemaMajor != m.SchemaMajor, w.SchemaMinor != m.SchemaMinor:
		return invalid(errors.New("header mismatch: schema version"))
	case !slices.Equal(*w.RequiredCapabilities, m.RequiredCapabilities):
		return invalid(errors.New("header mismatch: requiredCapabilities"))
	case Edition(w.Edition) != m.Edition:
		return invalid(errors.New("header mismatch: edition"))
	case w.Sequence != m.Sequence:
		return invalid(errors.New("header mismatch: sequence"))
	case !published.Equal(m.PublishedAt):
		return invalid(errors.New("header mismatch: publishedAt"))
	}
	b.e.meta.Edition = m.Edition
	b.e.meta.SchemaMajor = m.SchemaMajor
	b.e.meta.SchemaMinor = m.SchemaMinor
	b.e.meta.Sequence = m.Sequence
	b.e.meta.PublishedAt = m.PublishedAt
	b.e.meta.Object = m.Object
	b.e.meta.Bytes = m.Bytes
	b.e.meta.SHA256 = m.SHA256
	b.e.meta.RulesVersion = w.RulesVersion
	b.e.meta.NormalizationVersion = w.NormalizationVersion
	b.e.meta.WeightPolicyVersion = w.WeightPolicyVersion
	return nil
}

func (b *builder) sources(w *wirePayload) error {
	if len(w.Sources) > maxSources {
		return at(fmt.Errorf("%d entries, limit %d", len(w.Sources), maxSources), "sources")
	}
	b.e.sources = make([]Source, 0, len(w.Sources))
	for i := range w.Sources {
		s := &w.Sources[i]
		if err := checkFactID(s.ID); err != nil {
			return at(err, "sources[%d].id", i)
		}
		if first, dup := b.sourceIdx[s.ID]; dup {
			return at(duplicates("sources", first), "sources[%d].id", i)
		}
		if err := checkDisplay(s.Title); err != nil {
			return at(err, "sources[%d].title", i)
		}
		out := Source{ID: s.ID, Title: s.Title}
		for _, f := range []struct {
			name string
			in   *string
			out  *string
		}{{"uri", s.URI, &out.URI}, {"audience", s.Audience, &out.Audience}, {"classification", s.Classification, &out.Classification}} {
			if f.in == nil {
				continue
			}
			if err := checkDisplay(*f.in); err != nil {
				return at(err, "sources[%d].%s", i, f.name)
			}
			*f.out = *f.in
		}
		b.sourceIdx[s.ID] = len(b.e.sources)
		b.e.sources = append(b.e.sources, out)
		if b.partner {
			b.permitted = append(b.permitted, permittedForPartners(s))
		}
	}
	return nil
}

func (b *builder) perspectives(w *wirePayload) error {
	for i := range w.Perspectives {
		p := &w.Perspectives[i]
		if err := checkQueryID(p.ID); err != nil {
			return at(err, "perspectives[%d].id", i)
		}
		if first, dup := b.e.perspectives[p.ID]; dup {
			return at(duplicates("perspectives", first), "perspectives[%d].id", i)
		}
		mode, err := renderingMode(p.AddressWith)
		if err != nil {
			return at(err, "perspectives[%d].addressWith", i)
		}
		if err := b.description(p.Description, p.SourceIDs); err != nil {
			return at(err, "perspectives[%d]", i)
		}
		idx := len(b.e.standardTerm)
		b.e.perspectives[p.ID] = idx
		b.e.standardTerm = append(b.e.standardTerm, mode)
		b.e.perspectiveIDs = append(b.e.perspectiveIDs, p.ID)
		if p.StandardVocabulary {
			b.stdVocab = append(b.stdVocab, idx)
		}
	}
	return nil
}

func (b *builder) contexts(w *wirePayload) error {
	for i := range w.Contexts {
		id := w.Contexts[i].ID
		if err := checkQueryID(id); err != nil {
			return at(err, "contexts[%d].id", i)
		}
		if first, dup := b.e.contexts[id]; dup {
			return at(duplicates("contexts", first), "contexts[%d].id", i)
		}
		if err := b.description(w.Contexts[i].Description, w.Contexts[i].SourceIDs); err != nil {
			return at(err, "contexts[%d]", i)
		}
		b.e.contexts[id] = len(b.e.contexts)
		b.e.contextIDs = append(b.e.contextIDs, id)
	}
	return nil
}

func (b *builder) schemes(w *wirePayload) error {
	for i := range w.Schemes {
		id := w.Schemes[i].ID
		if err := checkFactID(id); err != nil {
			return at(err, "schemes[%d].id", i)
		}
		if first, dup := b.schemeIdx[id]; dup {
			return at(duplicates("schemes", first), "schemes[%d].id", i)
		}
		if err := b.description(w.Schemes[i].Description, w.Schemes[i].SourceIDs); err != nil {
			return at(err, "schemes[%d]", i)
		}
		b.schemeIdx[id] = len(b.schemeIdx)
	}
	return nil
}

// description validates the optional description of a perspective, context or scheme and the record's own
// sourceIDs, which cover only the description. Lookups do not use descriptions. Its errors are relative to the record.
func (b *builder) description(text *string, sources idList) error {
	if text != nil {
		if err := checkNote(*text); err != nil {
			return at(err, "description")
		}
	}
	if text == nil && !sources.present {
		return nil
	}
	if _, err := b.resolve(sources, nil, false); err != nil {
		return at(err, "sourceIDs")
	}
	return nil
}

func (b *builder) standardBundles(w *wirePayload) error {
	iris := map[string]int{}
	for i := range w.Standards {
		s := &w.Standards[i]
		if err := checkFactID(s.ID); err != nil {
			return at(err, "standards[%d].id", i)
		}
		if first, dup := b.standards[s.ID]; dup {
			return at(duplicates("standards", first.index), "standards[%d].id", i)
		}
		if err := checkDisplay(s.IRI); err != nil {
			return at(err, "standards[%d].iri", i)
		}
		if first, dup := iris[s.IRI]; dup {
			return at(fmt.Errorf("duplicates standards[%d].iri", first), "standards[%d].iri", i)
		}
		iris[s.IRI] = i
		if err := checkDisplay(s.Standard); err != nil {
			return at(err, "standards[%d].standard", i)
		}
		rec := &standardRecord{index: i, ref: Standard{Scheme: s.Standard, IRI: s.IRI}}
		for _, f := range []struct {
			name string
			in   *string
			out  *string
		}{{"name", s.Name, &rec.ref.Name}, {"english", s.English, &rec.english}} {
			if f.in == nil {
				continue
			}
			if _, _, err := termLimits().prepare(*f.in); err != nil {
				return at(err, "standards[%d].%s", i, f.name)
			}
			*f.out = *f.in
		}
		if s.Definition != nil {
			if err := checkNote(*s.Definition); err != nil {
				return at(err, "standards[%d].definition", i)
			}
		}
		if b.e.meta.SchemaMinor >= 1 && len(s.Documentation) > 0 && s.Documentation.Kind() != 'n' {
			doc, err := documentation(s.Documentation)
			if err != nil {
				return at(err, "standards[%d].documentation", i)
			}
			rec.ref.Documentation = doc
		}
		src, err := b.resolve(s.SourceIDs, nil, true)
		if err != nil {
			return at(err, "standards[%d].sourceIDs", i)
		}
		rec.sources = src
		b.standards[s.ID] = rec
	}
	return nil
}

func (b *builder) concepts(w *wirePayload) error {
	if len(w.Concepts) > maxConcepts {
		return at(fmt.Errorf("%d entries, limit %d", len(w.Concepts), maxConcepts), "concepts")
	}
	for i := range w.Concepts {
		id := w.Concepts[i].ID
		if err := checkFactID(id); err != nil {
			return at(err, "concepts[%d].id", i)
		}
		if first, dup := b.conceptIdx[id]; dup {
			return at(duplicates("concepts", first), "concepts[%d].id", i)
		}
		b.conceptIdx[id] = i
	}
	b.e.concepts = make([]concept, 0, len(w.Concepts))
	for i := range w.Concepts {
		if err := b.concept(&w.Concepts[i]); err != nil {
			return at(err, "concepts[%d]", i)
		}
	}
	return nil
}

// concept validates one concept and adds its lookup entries: preferred labels, then labels in order, then names
// derived from all exact and then all close anchors (the prototype-v1 index order).
func (b *builder) concept(wc *wireConcept) error {
	ci := len(b.e.concepts)
	c := concept{id: wc.ID, firstEntry: len(b.e.entries)}
	scheme, ok := b.schemeIdx[wc.Scheme]
	if !ok {
		return at(errUnknownID, "scheme")
	}
	c.scheme = scheme
	src, err := b.resolve(wc.SourceIDs, nil, true)
	if err != nil {
		return at(err, "sourceIDs")
	}
	c.sources = src
	mode, err := renderingMode(wc.RenderingMode)
	if err != nil {
		return at(err, "renderingMode")
	}
	c.standardMode = mode
	if len(wc.PreferredLabels) == 0 {
		return at(errors.New("at least one is required"), "preferredLabels")
	}
	if n := len(wc.PreferredLabels) + len(wc.Labels); n > maxLabelsPerConcept {
		return fmt.Errorf("%d preferred and other labels, limit %d", n, maxLabelsPerConcept)
	}
	keys := map[string]struct{}{} // normalised forms this concept already has
	languages := map[string]struct{}{}
	for i := range wc.PreferredLabels {
		p := &wc.PreferredLabels[i]
		if err := b.newFactID(p.ID); err != nil {
			return at(err, "preferredLabels[%d].id", i)
		}
		key, _, err := termLimits().prepare(p.Form)
		if err != nil {
			return at(err, "preferredLabels[%d].form", i)
		}
		if err := checkLanguage(p.Language); err != nil {
			return at(err, "preferredLabels[%d].language", i)
		}
		if _, dup := languages[p.Language]; dup {
			return at(errors.New("a second preferred label in this language"), "preferredLabels[%d].language", i)
		}
		languages[p.Language] = struct{}{}
		ps, err := b.resolve(p.SourceIDs, c.sources, false)
		if err != nil {
			return at(err, "preferredLabels[%d].sourceIDs", i)
		}
		if p.Language == "nb" {
			c.prefNb, c.prefNbSources = p.Form, ps
		}
		if i == 0 {
			c.prefFallback, c.prefFallbackSources = p.Form, ps
		}
		if err := b.addEntry(key, entry{id: p.ID, concept: ci, form: p.Form, language: p.Language, status: statusPref, sources: ps}); err != nil {
			return at(err, "preferredLabels[%d]", i)
		}
		keys[key] = struct{}{}
	}
	if c.prefNb != "" {
		c.prefFallback, c.prefFallbackSources = c.prefNb, c.prefNbSources
	}
	for i := range wc.Labels {
		lf, err := b.label(&wc.Labels[i], ci, c.sources)
		if err != nil {
			return at(err, "labels[%d]", i)
		}
		c.labels = append(c.labels, lf.rl)
		if err := b.addEntry(lf.key, lf.entry); err != nil {
			return at(err, "labels[%d]", i)
		}
		keys[lf.key] = struct{}{}
	}
	if c.definition, err = b.notes(wc.Definitions, c.sources, true); err != nil {
		return at(err, "definitions")
	}
	if c.scope, err = b.notes(wc.ScopeNotes, c.sources, false); err != nil {
		return at(err, "scopeNotes")
	}
	if err := b.anchors(wc, ci, &c, keys); err != nil {
		return err
	}
	c.endEntry = len(b.e.entries)
	if c.related, err = b.relations(wc); err != nil {
		return err
	}
	b.e.concepts = append(b.e.concepts, c)
	return nil
}

// labelFacts is a validated label: its normalised form, what rendering reads and its lookup entry.
type labelFacts struct {
	key   string
	rl    renderLabel
	entry entry
}

// label validates one alternative or hidden label. Its errors are relative to the label.
func (b *builder) label(l *wireLabel, ci int, conceptSources []int) (labelFacts, error) {
	var rl renderLabel
	if err := b.newFactID(l.ID); err != nil {
		return labelFacts{}, at(err, "id")
	}
	key, _, err := termLimits().prepare(l.Form)
	if err != nil {
		return labelFacts{}, at(err, "form")
	}
	rl.form = l.Form
	if l.Language != nil {
		if err := checkLanguage(*l.Language); err != nil {
			return labelFacts{}, at(err, "language")
		}
		rl.language = *l.Language
	}
	var abbreviationOf string
	if b.e.meta.SchemaMinor >= 2 && len(l.AbbreviationOf) > 0 && l.AbbreviationOf.Kind() != 'n' {
		if json.Unmarshal(l.AbbreviationOf, &abbreviationOf) != nil {
			return labelFacts{}, at(errNotString, "abbreviationOf")
		}
		if _, _, err := termLimits().prepare(abbreviationOf); err != nil {
			return labelFacts{}, at(err, "abbreviationOf")
		}
	}
	switch l.Kind {
	case "alternative":
	case "hidden":
		rl.hidden = true
	default:
		return labelFacts{}, at(errUnknownValue, "kind")
	}
	status := statusAdmitted
	if l.Status != nil {
		switch *l.Status {
		case "preferred":
			status, rl.preferred = statusPreferred, true
		case "admitted":
		case "deprecated":
			status = statusDeprecated
		default:
			return labelFacts{}, at(errUnknownValue, "status")
		}
	}
	if rl.hidden {
		status = statusHidden
	}
	if rl.by, err = indexList(l.Perspectives, b.e.perspectives); err != nil {
		return labelFacts{}, at(err, "perspectives")
	}
	if rl.ctx, err = indexList(l.Contexts, b.e.contexts); err != nil {
		return labelFacts{}, at(err, "contexts")
	}
	if rl.sources, err = b.resolve(l.SourceIDs, conceptSources, false); err != nil {
		return labelFacts{}, at(err, "sourceIDs")
	}
	if len(l.Examples) > maxExamplesPerLabel {
		return labelFacts{}, at(fmt.Errorf("%d entries, limit %d", len(l.Examples), maxExamplesPerLabel), "examples")
	}
	shapes := make([]exampleShape, 0, len(l.Examples))
	for j := range l.Examples {
		x := &l.Examples[j]
		if err := b.newFactID(x.ID); err != nil {
			return labelFacts{}, at(err, "examples[%d].id", j)
		}
		lim := phraseLimits()
		lim.required = true
		_, toks, err := lim.prepare(x.Text)
		if err != nil {
			return labelFacts{}, at(err, "examples[%d].text", j)
		}
		xs, err := b.resolve(x.SourceIDs, rl.sources, false)
		if err != nil {
			return labelFacts{}, at(err, "examples[%d].sourceIDs", j)
		}
		shape := shapeExample(toks)
		shape.text, shape.sources = x.Text, xs
		shapes = append(shapes, shape)
	}
	en := entry{
		id: l.ID, concept: ci, form: l.Form, language: rl.language, hidden: rl.hidden, status: status,
		by: rl.by, ctx: rl.ctx, examples: shapes, abbreviationOf: abbreviationOf, sources: rl.sources,
	}
	return labelFacts{key, rl, en}, nil
}

// notes validates definitions (language required, one per language) or scope notes (language optional) and
// returns the one rendering uses: Bokmål, or for scope notes also the first without a language. Its errors are
// relative to the list.
func (b *builder) notes(ns []wireNote, conceptSources []int, languageRequired bool) (note, error) {
	var chosen note
	found := false
	seen := map[string]struct{}{}
	for i := range ns {
		n := &ns[i]
		lang := ""
		if n.Language != nil {
			if err := checkLanguage(*n.Language); err != nil {
				return note{}, at(err, "[%d].language", i)
			}
			lang = *n.Language
		} else if languageRequired {
			return note{}, at(errRequired, "[%d].language", i)
		}
		if _, dup := seen[lang]; dup {
			return note{}, at(errors.New("a second note in this language"), "[%d].language", i)
		}
		seen[lang] = struct{}{}
		if err := checkNote(n.Text); err != nil {
			return note{}, at(err, "[%d].text", i)
		}
		src, err := b.resolve(n.SourceIDs, conceptSources, false)
		if err != nil {
			return note{}, at(err, "[%d].sourceIDs", i)
		}
		if !found && (lang == "nb" || (lang == "" && !languageRequired)) {
			chosen, found = note{text: n.Text, sources: src}, true
		}
	}
	return chosen, nil
}

// anchors validates anchor associations, sets the referent and standard display, and adds the derived lookup
// entries of all exact anchors and then all close anchors. Broad, narrow and related anchors give neither lookup
// forms nor identity.
func (b *builder) anchors(wc *wireConcept, ci int, c *concept, keys map[string]struct{}) error {
	if len(wc.Anchors) > maxAnchorsPerConcept {
		return at(fmt.Errorf("%d entries, limit %d", len(wc.Anchors), maxAnchorsPerConcept), "anchors")
	}
	type strong struct {
		at      int // position in anchors[]
		id      string
		rec     *standardRecord
		sources []int
	}
	var exact, closeMatches []strong
	seen := map[string]struct{}{}
	for i := range wc.Anchors {
		a := &wc.Anchors[i]
		rec, ok := b.standards[a.StandardID]
		if !ok {
			return at(errUnknownID, "anchors[%d].standardID", i)
		}
		if _, dup := seen[a.StandardID]; dup {
			return at(errDuplicateRef, "anchors[%d].standardID", i)
		}
		seen[a.StandardID] = struct{}{}
		src, err := b.resolve(a.SourceIDs, c.sources, false)
		if err != nil {
			return at(err, "anchors[%d].sourceIDs", i)
		}
		s := strong{i, a.StandardID, rec, src}
		switch a.Kind {
		case "exact":
			exact = append(exact, s)
		case "close":
			closeMatches = append(closeMatches, s)
		case "broad", "narrow", "related":
		default:
			return at(errUnknownValue, "anchors[%d].kind", i)
		}
	}
	c.referent = "concept " + c.id
	if len(exact) > 0 {
		c.referent = "anchor " + exact[0].id
	}
	all := slices.Concat(exact, closeMatches)
	if len(all) > 0 && all[0].rec.ref.Name != "" {
		c.standard = &standardName{ref: all[0].rec.ref, association: all[0].sources, content: all[0].rec.sources}
	}
	for _, s := range all {
		s.rec.anchored = true
		for _, f := range []struct{ field, form, language string }{{"name", s.rec.ref.Name, ""}, {"english", s.rec.english, "en"}} {
			if f.form == "" {
				continue
			}
			key := normalize(f.form)
			if _, has := keys[key]; has {
				continue
			}
			en := entry{
				id: derivedEntryID(c.id, s.id, f.field), concept: ci, form: f.form, language: f.language, status: statusStandard,
				by: b.stdVocab, sources: s.sources, standardSources: s.rec.sources,
			}
			if err := b.addEntry(key, en); err != nil {
				return at(err, "anchors[%d]", s.at)
			}
			keys[key] = struct{}{}
		}
	}
	return nil
}

// relations validates a concept's relations and returns the sourced ones in array order. A relation never inherits:
// an internal relation without its own list loads and is not kept.
func (b *builder) relations(wc *wireConcept) ([]relation, error) {
	var out []relation
	seen := map[string]struct{}{}
	for i := range wc.Relations {
		r := &wc.Relations[i]
		if r.Kind != "broader" && r.Kind != "related" {
			return nil, at(errUnknownValue, "relations[%d].kind", i)
		}
		target, ok := b.conceptIdx[r.TargetID]
		if !ok {
			return nil, at(errUnknownID, "relations[%d].targetID", i)
		}
		if r.TargetID == wc.ID {
			return nil, at(errors.New("names its own concept"), "relations[%d].targetID", i)
		}
		k := r.Kind + " " + r.TargetID
		if _, dup := seen[k]; dup {
			return nil, at(errors.New("repeats an earlier relation"), "relations[%d]", i)
		}
		seen[k] = struct{}{}
		src, err := b.resolve(r.SourceIDs, nil, false)
		if err != nil {
			return nil, at(err, "relations[%d].sourceIDs", i)
		}
		if len(src) > 0 {
			out = append(out, relation{kind: r.Kind, target: target, sources: src})
		}
	}
	return out, nil
}

func (b *builder) weights(w *wirePayload) error {
	seen := map[string]int{}
	for i := range w.Weights {
		wt := &w.Weights[i]
		ei, ok := b.entryIdx[wt.EntryID]
		if !ok {
			return at(errors.New("names no lookup entry"), "weights[%d].entryID", i)
		}
		if first, dup := seen[wt.EntryID]; dup {
			return at(fmt.Errorf("names the entry of weights[%d] again", first), "weights[%d].entryID", i)
		}
		seen[wt.EntryID] = i
		if wt.Observed < 0 || wt.Observed > maxWeight {
			return at(fmt.Errorf("must be 0..%d", maxWeight), "weights[%d].observed", i)
		}
		if wt.Editorial < 0 || wt.Editorial > maxWeight {
			return at(fmt.Errorf("must be 0..%d", maxWeight), "weights[%d].editorial", i)
		}
		if _, err := parseUTC(wt.AsOf); err != nil {
			return at(err, "weights[%d].asOf", i)
		}
		nonzero := wt.Observed != 0 || wt.Editorial != 0
		if nonzero && !wt.SourceIDs.present {
			return at(errors.New("required for a nonzero weight"), "weights[%d].sourceIDs", i)
		}
		src, err := b.resolve(wt.SourceIDs, nil, false)
		if err != nil {
			return at(err, "weights[%d].sourceIDs", i)
		}
		en := &b.e.entries[ei]
		en.observed, en.editorial = wt.Observed, wt.Editorial
		if nonzero {
			en.weightSources = src
		}
	}
	return nil
}

// standardPointers indexes the eligible standard bundles by their normalised name: those with a name and a
// documentation link that no concept anchors with exact or close. Each list is ordered by scheme, then IRI.
func (b *builder) standardPointers(w *wirePayload) error {
	for i := range w.Standards {
		rec := b.standards[w.Standards[i].ID]
		if rec.ref.Name == "" || rec.ref.Documentation == "" || rec.anchored {
			continue
		}
		key := normalize(rec.ref.Name)
		if len(b.e.pointers[key]) == maxPointersPerName {
			return at(fmt.Errorf("more than %d documented standards share this name", maxPointersPerName), "standards[%d].name", i)
		}
		b.e.pointers[key] = append(b.e.pointers[key], pointer{rec.ref, rec.sources})
	}
	for _, ps := range b.e.pointers {
		slices.SortFunc(ps, func(x, y pointer) int {
			return cmp.Or(cmp.Compare(x.ref.Scheme, y.ref.Scheme), cmp.Compare(x.ref.IRI, y.ref.IRI))
		})
	}
	return nil
}

// Documentation link errors. Like every payload error, they name no value.
var (
	errNotString    = errors.New("must be a string")
	errNotLinkText  = errors.New("must hold only characters a URI allows unescaped, and at most one #")
	errBadEscape    = errors.New("has an invalid percent escape")
	errNotHTTPSLink = errors.New("must be an absolute https URL with a host and no userinfo")
)

// uriPunctuation is the punctuation RFC 3986 allows unescaped in a URI (unreserved, sub-delims and gen-delims)
// without the square brackets, which only enclose an IP literal host: a documentation link escapes them.
const uriPunctuation = "-._~!$&'()*+,;=:/?#@"

// documentation validates a standard's documentation link (schema 1.1) and returns it exactly as written: an
// absolute https URL with a nonempty host and no userinfo, of ASCII letters, digits, uriPunctuation and valid
// percent escapes, with at most one #, and at most maxDocumentationBytes as encoding/json writes it without the
// quotes (& is 6 bytes there), the measure of the MCP projection.
func documentation(raw jsontext.Value) (string, error) {
	var s string
	if raw.Kind() != '"' || json.Unmarshal(raw, &s) != nil {
		return "", errNotString
	}
	n := len(s) + strings.Count(s, "&")*(len(`\u0026`)-1) // encoding/json writes & as \u0026
	if strings.Count(s, "#") > 1 {
		return "", errNotLinkText
	}
	for i := range len(s) {
		switch c := s[i]; {
		case c == '%':
			if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
				return "", errBadEscape
			}
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte(uriPunctuation, c) >= 0:
		default:
			return "", errNotLinkText
		}
	}
	if n > maxDocumentationBytes {
		return "", fmt.Errorf("longer than %d bytes JSON-encoded", maxDocumentationBytes)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return "", errNotHTTPSLink
	}
	return s, nil
}

func isHex(c byte) bool { return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F' }

// addEntry indexes one lookup entry under its normalised form.
func (b *builder) addEntry(key string, en entry) error {
	if len(b.e.entries) >= maxLookupEntries {
		return fmt.Errorf("more than %d lookup entries", maxLookupEntries)
	}
	if len(b.e.words[key]) >= maxEntriesPerForm {
		return fmt.Errorf("more than %d lookup entries for one form", maxEntriesPerForm)
	}
	if _, dup := b.entryIdx[en.id]; dup {
		return errors.New("its lookup entry ID is already taken")
	}
	idx := len(b.e.entries)
	b.entryIdx[en.id] = idx
	b.e.entries = append(b.e.entries, en)
	b.e.words[key] = append(b.e.words[key], idx)
	return nil
}

// newFactID registers a preferred label, label or example ID, which share one namespace.
func (b *builder) newFactID(id string) error {
	if err := checkFactID(id); err != nil {
		return err
	}
	if _, dup := b.factIDs[id]; dup {
		return errDuplicateFact
	}
	b.factIDs[id] = struct{}{}
	return nil
}

// resolve returns the effective sources of a fact: its own list, or inherit when the list is omitted. A present
// list must be nonempty, free of duplicates and resolve in the catalog. A required list must be present.
//
// In the partner edition every list is required and every source must be permitted, so inherit is never used.
// checkPartner has already enforced this over the whole payload; resolve enforces it again where sets enter the
// engine, so no code path can give a partner engine an inherited or unpermitted set.
func (b *builder) resolve(l idList, inherit []int, required bool) ([]int, error) {
	if !l.present {
		if b.partner {
			return nil, partnerError(reasonOmitted)
		}
		if required {
			return nil, errRequired
		}
		return inherit, nil
	}
	if len(l.ids) == 0 {
		return nil, errExplicitEmpty
	}
	out, err := indexList(l.ids, b.sourceIdx)
	if err != nil {
		return nil, err
	}
	if b.partner {
		for _, i := range out {
			if !b.permitted[i] {
				return nil, partnerError(reasonNotPermitted)
			}
		}
	}
	return b.intern(out), nil
}

// indexList maps a list of known, distinct IDs to sorted indexes in O(n log n). Its errors are relative to the list.
func indexList(ids []string, known map[string]int) ([]int, error) {
	if len(ids) > len(known) {
		return nil, errors.New("more entries than known IDs")
	}
	out := make([]int, 0, len(ids))
	for j, id := range ids {
		i, ok := known[id]
		if !ok {
			return nil, at(errUnknownID, "[%d]", j)
		}
		out = append(out, i)
	}
	slices.Sort(out)
	for j := 1; j < len(out); j++ {
		if out[j] == out[j-1] {
			return nil, errListDuplicate
		}
	}
	return out, nil
}

// intern returns the shared copy of a sorted source-index set. Equal sets, such as a standard's sources repeated
// by thousands of concepts or every fact citing the same few sources, share one backing array, and the engine
// never stores a union of sets: lookups union a candidate's sets on demand. Retained provenance is therefore
// bounded by the source lists written in the payload. Interned sets are never modified.
func (b *builder) intern(s []int) []int {
	var key []byte
	for _, v := range s {
		key = binary.AppendUvarint(key, uint64(v)) //nolint:gosec // v is a non-negative index
	}
	if shared, ok := b.sets[string(key)]; ok {
		return shared
	}
	s = slices.Clip(s)
	b.sets[string(key)] = s
	return s
}

// unionSorted merges two sorted index lists without duplicates into a new list.
func unionSorted(a, b []int) []int {
	out := make([]int, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// shapeExample prepares an example's tokens for the example cue.
func shapeExample(toks []string) exampleShape {
	var s exampleShape
	for _, t := range toks {
		if hasDecimalDigit(t) {
			s.hasNumber = true
			continue
		}
		if utf8.RuneCountInString(t) > overlapMinRunes && !isStopword(t) && !slices.Contains(s.words, t) {
			s.words = append(s.words, t)
		}
	}
	return s
}

func renderingMode(s string) (standardTerm bool, err error) {
	switch s {
	case "preferredTerm":
		return false, nil
	case "standardTerm":
		return true, nil
	default:
		return false, errUnknownValue
	}
}

// checkFactID accepts a nonempty ID of at most maxFactIDBytes bytes of valid UTF-8 without whitespace or
// control characters.
func checkFactID(id string) error {
	if id == "" || len(id) > maxFactIDBytes {
		return errors.New("must be 1..512 bytes")
	}
	if err := checkRawText(id, maxFactIDBytes, maxFactIDBytes); err != nil {
		return err
	}
	if strings.IndexFunc(id, isSpace) >= 0 {
		return errors.New("contains whitespace")
	}
	return nil
}

// checkQueryID accepts a perspective or context ID: 1..64 printable ASCII bytes without spaces.
func checkQueryID(id string) error {
	if id == "" || len(id) > maxQueryIDBytes {
		return fmt.Errorf("must be 1..%d bytes", maxQueryIDBytes)
	}
	for i := range len(id) {
		if id[i] <= ' ' || id[i] > '~' {
			return errors.New("must be printable ASCII without spaces")
		}
	}
	return nil
}

// checkLanguage accepts a simple language tag such as "nb", "en" or "und".
func checkLanguage(tag string) error {
	if tag == "" || len(tag) > maxLanguageTagBytes {
		return errors.New("must be a language tag")
	}
	for i := range len(tag) {
		c := tag[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return errors.New("must be a language tag")
		}
	}
	return nil
}

// checkDisplay accepts nonblank display text of at most maxDisplayBytes bytes.
func checkDisplay(s string) error {
	if err := checkRawText(s, maxDisplayBytes, maxDisplayBytes); err != nil {
		return err
	}
	if strings.TrimFunc(s, isSpace) == "" {
		return errBlank
	}
	return nil
}

// checkNote accepts a nonblank definition or scope note of at most maxNoteBytes bytes.
func checkNote(s string) error {
	if err := checkRawText(s, maxNoteBytes, maxNoteBytes); err != nil {
		return err
	}
	if strings.TrimFunc(s, isSpace) == "" {
		return errBlank
	}
	return nil
}
