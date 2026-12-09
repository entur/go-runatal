package mcptool

import (
	"encoding/json"
	"time"

	"github.com/entur/go-mcpkit/output"
	"github.com/entur/go-mcpkit/retrieved"

	"github.com/entur/go-runatal"
)

// Output budget. Claude Code moves a tool result over 50,000 characters to a file, so the envelope stays at
// 48 KiB. The projector fills lists only while the payload fits payloadBytes, which leaves envelopeReserve for the
// envelope root (schema_version, an event_id of at most 128 bytes) and the omitted counters. A full row counts the
// wrapper around it (wrapperBytes). One meaning at its field and list caps fits payloadBytes with the payload root,
// and one standard pointer is far below it, so the best candidate and the first pointer are always shown. A short
// row is capped so that ten of them at their maximum fit (doc/contract.adoc, "Output budget"), so no term is ever
// left out.
const (
	maxEnvelopeBytes = 48 * output.KiB
	envelopeReserve  = 512
	payloadBytes     = maxEnvelopeBytes - envelopeReserve
	// maxStringBytes is the kit's per-string backstop. No projected string is longer, so it never cuts one.
	maxStringBytes = definitionBytes
	// wrapperBytes is `{"results":[]}`.
	wrapperBytes = len(`{"results":[]}`)
)

// List caps. The engine bounds a result by the entries of one form (256); the tool shows the leading ones.
const (
	maxCandidates   = 8
	maxAlternatives = 8
	maxSources      = 5
	maxReasons      = 8
	maxPointers     = 8 // the engine's limit per name
	maxLabels       = 6 // label rows of a candidate; an alternative shows only its matched row
	maxRelated      = 6 // relations of a candidate; an alternative shows none
	maxDetail       = 5 // detail sources
	maxPerspectives = 8 // perspective IDs per label row
	maxContexts     = 4 // context IDs per label row
)

// Field caps, in JSON-encoded bytes as retrieved measures them.
const (
	idBytes         = 512   // concept and source IDs; a fact ID is at most 512 bytes
	termBytes       = 512   // terms, forms, labels, rendered text, standard names and schemes
	definitionBytes = 4_096 // a note is at most 8,192 bytes
	scopeBytes      = 2_048
	titleBytes      = 512
	uriBytes        = 1_024 // source URIs, standard IRIs and documentation links
	codeBytes       = 64    // enumerated values: edition, confidence, reason code, audience, classification
	valueBytes      = 128   // a reason's value: a status or a perspective ID
	rowTextBytes    = 256   // a label row's form, written-out form and example, a related term, a detail source title
	languageBytes   = 35    // a language tag
	queryIDBytes    = 64    // perspective and context IDs
	shortNoteBytes  = 384   // a short row's definition
)

// answer is the tool's payload, below untrusted_data. A row is a result, short by default and full with full set; the
// two share one type, and a short row leaves the full-only members of its meaning out.
type answer struct {
	Results []result `json:"results" jsonschema:"One row per term, in input order. A short row has missing, ambiguous, the leading candidate or the first standard pointer, the counts of what was left out and the snapshot that answered; with full set, the row is the full record."`
}

// result is one row: short, or with full set the full record.
type result struct {
	NormalizedTerm      string    `json:"normalized_term" jsonschema:"The term in lookup form: normalised, case-folded, whitespace collapsed."`
	Missing             bool      `json:"missing" jsonschema:"True when the guide knows no form of the term, no standard pointer matches and no compound-head meaning is found. Candidates and alternatives are then empty."`
	MatchedForm         string    `json:"matched_form,omitempty" jsonschema:"The key that matched, which may be the final part of an unknown compound (confidence.basis compound-head)."`
	Ambiguous           bool      `json:"ambiguous" jsonschema:"True when several meanings score too close to tell apart. The leading ones are in candidates; candidates_omitted counts any left out."`
	Candidates          []meaning `json:"candidates" jsonschema:"The plausible meanings, best first. candidates_omitted counts any left out."`
	Alternatives        []meaning `json:"alternatives" jsonschema:"Other meanings the guide knows for the term, less likely here."`
	CandidatesOmitted   int       `json:"candidates_omitted,omitempty" jsonschema:"Candidates left out to keep the result small. Absent means none."`
	AlternativesOmitted int       `json:"alternatives_omitted,omitempty" jsonschema:"Alternatives left out to keep the result small. Absent means none."`
	StandardPointers    []pointer `json:"standard_pointers,omitempty" jsonschema:"Present when the word is a class in a public transport data standard that the guide does not explain: it is not a ranked meaning, and candidates are empty. Show the standard and its documentation link."`
	PointersOmitted     int       `json:"standard_pointers_omitted,omitempty" jsonschema:"Standard pointers left out to keep the result small. Absent means none."`
	Snapshot            snapshot  `json:"snapshot" jsonschema:"The published dictionary snapshot that answered."`
}

// pointer is a standard class the guide does not explain.
type pointer struct {
	Standard       standard `json:"standard"`
	Sources        []source `json:"sources" jsonschema:"Sources of the standard content."`
	SourcesOmitted int      `json:"sources_omitted,omitempty" jsonschema:"Sources left out to keep the result small. Absent means none."`
}

type standard struct {
	Scheme        string `json:"scheme" jsonschema:"The standard, for example NeTEx."`
	Name          string `json:"name" jsonschema:"The class name in the standard."`
	IRI           string `json:"iri,omitempty" jsonschema:"Identifies the class. Absent when it cannot be shown exactly."`
	Documentation string `json:"documentation,omitempty" jsonschema:"Link to the class's documentation; show it unchanged. Absent when there is none or it cannot be shown exactly."`
}

// meaning is one candidate or alternative.
type meaning struct {
	ConceptID      string     `json:"concept_id" jsonschema:"Stable ID of the meaning. Empty when it cannot be shown exactly."`
	Text           string     `json:"text" jsonschema:"The answer rendered for the recipient, for example Linje (rute)."`
	PreferredLabel *string    `json:"preferred_label,omitempty" jsonschema:"The recipient's preferred word for this meaning. Full record only."`
	StandardName   string     `json:"standard_name,omitempty" jsonschema:"The name in a public transport data standard, when there is one. Full record only."`
	Standard       *standard  `json:"standard,omitempty" jsonschema:"The standard class standard_name names, with its documentation link when there is one. Full record only."`
	Definition     string     `json:"definition,omitempty" jsonschema:"Definition, in Norwegian Bokmål."`
	Scope          string     `json:"scope,omitempty" jsonschema:"When the meaning applies, in Norwegian Bokmål. Full record only."`
	Confidence     confidence `json:"confidence"`
	RuleScore      *int       `json:"rule_score,omitempty" jsonschema:"Integer score from the lookup rules. Ambiguity and the shortlist come from it. Full record only."`
	Observed       *int       `json:"observed,omitempty" jsonschema:"Observed-use weight, 0 to 1000. Full record only."`
	Editorial      *int       `json:"editorial,omitempty" jsonschema:"Editorial weight, 0 to 1000. Full record only."`
	RankMillis     *int       `json:"rank_millis,omitempty" jsonschema:"The rule score with the weights as a tie-break, in thousandths. Lists are ordered by it. Full record only."`
	Reasons        []reason   `json:"reasons,omitzero" jsonschema:"What made up the rule score. Full record only."`
	ReasonsOmitted int        `json:"reasons_omitted,omitempty" jsonschema:"Reasons left out. Absent means none."`
	Sources        []source   `json:"sources" jsonschema:"Sources this meaning rests on."`
	SourcesOmitted int        `json:"sources_omitted,omitempty" jsonschema:"Sources left out to keep the result small. Absent means none."`

	Labels               []label        `json:"labels,omitzero" jsonschema:"The written forms of this meaning: the form that matched first, then the others. An alternative shows only the matched form. Full record only."`
	LabelsOmitted        int            `json:"labels_omitted,omitempty" jsonschema:"Written forms left out. Absent means none."`
	Related              []related      `json:"related,omitzero" jsonschema:"Related meanings: broader ones and related ones. Empty for an alternative. Full record only."`
	RelatedOmitted       int            `json:"related_omitted,omitempty" jsonschema:"Related meanings left out. Absent means none."`
	DetailSources        []detailSource `json:"detail_sources,omitzero" jsonschema:"Further sources behind labels and related that are not in sources. Full record only."`
	DetailSourcesOmitted int            `json:"detail_sources_omitted,omitempty" jsonschema:"Detail sources left out. Absent means none."`
}

// label is one written form of a meaning.
type label struct {
	Matched             bool     `json:"matched,omitempty" jsonschema:"True on the form that matched the term."`
	Form                string   `json:"form"`
	Language            string   `json:"language,omitempty" jsonschema:"Language tag, for example nb or en."`
	Status              string   `json:"status" jsonschema:"The stored status: primary, preferred, admitted, deprecated, hidden (a search aid for the same meaning; snapshots on the newer rules do not list it) or standard."`
	Type                string   `json:"type,omitempty" jsonschema:"standard-name, translation (the English name) or abbreviation. Absent when the guide does not say."`
	AbbreviationOf      string   `json:"abbreviation_of,omitempty" jsonschema:"What the abbreviation stands for."`
	Perspectives        []string `json:"perspectives,omitempty" jsonschema:"Perspective IDs of those who use this form."`
	PerspectivesOmitted int      `json:"perspectives_omitted,omitempty" jsonschema:"Perspective IDs left out. Absent means none."`
	Contexts            []string `json:"contexts,omitempty" jsonschema:"Context IDs where this form is used."`
	ContextsOmitted     int      `json:"contexts_omitted,omitempty" jsonschema:"Context IDs left out. Absent means none."`
	Example             string   `json:"example,omitempty" jsonschema:"An example of the form in use."`
}

// related is a concept a meaning relates to.
type related struct {
	Kind      string `json:"kind" jsonschema:"broader (a more general meaning) or related."`
	ConceptID string `json:"concept_id" jsonschema:"Stable ID of the related meaning. Empty when it cannot be shown exactly."`
	Term      string `json:"term" jsonschema:"The related meaning's preferred word."`
}

type detailSource struct {
	ID    string `json:"id" jsonschema:"Source ID. Empty when it cannot be shown exactly."`
	Title string `json:"title"`
}

type confidence struct {
	Level      string `json:"level" jsonschema:"low, medium or high. A categorical heuristic, not a probability."`
	Basis      string `json:"basis" jsonschema:"Why: ambiguous, sole-referent, margin-with-cue, margin-without-cue, alternative or compound-head (the whole term is unknown; this is a meaning of matched_form, its possible final part)."`
	RuleMargin int    `json:"rule_margin" jsonschema:"Rule score minus the best rule score of the other meanings; 0 when there are none."`
}

type reason struct {
	Code   string `json:"code" jsonschema:"status, sender, context-match, context-mismatch, example-cue or same-domain."`
	Value  string `json:"value,omitempty" jsonschema:"For status, the status scored for this query: primary, preferred, admitted, deprecated, hidden or standard. For sender, the sender ID."`
	Points int    `json:"points"`
}

type source struct {
	ID             string `json:"id" jsonschema:"Source ID. Empty when it cannot be shown exactly."`
	Title          string `json:"title"`
	URI            string `json:"uri,omitempty" jsonschema:"Link to the source. Absent when there is none or it cannot be shown exactly."`
	Audience       string `json:"audience,omitempty"`
	Classification string `json:"classification,omitempty"`
}

type snapshot struct {
	Edition     string `json:"edition"`
	Sequence    int64  `json:"sequence" jsonschema:"Publication sequence number; higher is newer."`
	PublishedAt string `json:"published_at" jsonschema:"Publication time, RFC 3339 in UTC."`
}

func projectSnapshot(m runatal.Metadata) snapshot {
	return snapshot{
		Edition:     retrieved.Structural(string(m.Edition), codeBytes),
		Sequence:    m.Sequence,
		PublishedAt: retrieved.Structural(m.PublishedAt.UTC().Format(time.RFC3339), codeBytes),
	}
}

// projectShort builds the short row for r: the first candidate, or on a pointer hit the first pointer, and the
// counts of everything else. Its caps are fixed, so it needs no fitting. Its meaning leaves the full-only members nil.
func projectShort(r runatal.Result) result {
	row := result{
		NormalizedTerm:      retrieved.Inline(r.NormalizedTerm, termBytes),
		Missing:             r.Missing,
		MatchedForm:         retrieved.Inline(r.MatchedForm, termBytes),
		Ambiguous:           r.Ambiguous,
		Candidates:          []meaning{},
		Alternatives:        []meaning{},
		AlternativesOmitted: len(r.Alternatives),
		Snapshot:            projectSnapshot(r.Snapshot),
	}
	if len(r.Candidates) > 0 {
		c := r.Candidates[0]
		m := meaning{
			ConceptID:  retrieved.Opaque(c.ConceptID, idBytes),
			Text:       retrieved.Inline(c.Text, rowTextBytes),
			Definition: retrieved.Block(c.Definition, shortNoteBytes),
			Confidence: confidence{
				Level:      retrieved.Structural(string(c.Confidence.Level), codeBytes),
				Basis:      retrieved.Structural(string(c.Confidence.Basis), codeBytes),
				RuleMargin: c.Confidence.RuleMargin,
			},
		}
		m.Sources, m.SourcesOmitted = projectShortSources(c.Sources)
		row.Candidates = append(row.Candidates, m)
	}
	row.CandidatesOmitted = len(r.Candidates) - len(row.Candidates)
	if len(r.StandardPointers) > 0 {
		sp := r.StandardPointers[0]
		p := pointer{Standard: standard{
			Scheme:        retrieved.Structural(sp.Standard.Scheme, codeBytes),
			Name:          retrieved.Inline(sp.Standard.Name, rowTextBytes),
			Documentation: retrieved.Opaque(sp.Standard.Documentation, uriBytes),
		}}
		p.Sources, p.SourcesOmitted = projectShortSources(sp.Sources)
		row.StandardPointers = []pointer{p}
		row.PointersOmitted = len(r.StandardPointers) - 1
	}
	return row
}

// projectShortSources projects the first source, with its ID, title and link, and counts the rest.
func projectShortSources(ss []runatal.Source) ([]source, int) {
	out := []source{}
	if len(ss) > 0 {
		out = append(out, source{
			ID:    retrieved.Opaque(ss[0].ID, idBytes),
			Title: retrieved.Inline(ss[0].Title, rowTextBytes),
			URI:   retrieved.Opaque(ss[0].URI, uriBytes),
		})
	}
	return out, len(ss) - len(out)
}

// project builds the full row for r. Strings go through retrieved: Inline for terms, labels and titles, Block for
// definitions and scope notes, Opaque for IDs and links that must not be rewritten (empty when they cannot be shown
// exactly), Structural for enumerated values. Lists keep their order and stop at their cap or at the first item
// that would take the payload past payloadBytes, wrapper included; the counters say how many were left out.
func project(r runatal.Result) (result, error) {
	out := result{
		NormalizedTerm: retrieved.Inline(r.NormalizedTerm, termBytes),
		Missing:        r.Missing,
		MatchedForm:    retrieved.Inline(r.MatchedForm, termBytes),
		Ambiguous:      r.Ambiguous,
		Candidates:     []meaning{},
		Alternatives:   []meaning{},
		Snapshot:       projectSnapshot(r.Snapshot),
		// The counters count what fitting leaves out and only fall from here, so their input lengths bound their
		// final encodings: measuring with them reserves their bytes before any list is fitted.
		CandidatesOmitted:   len(r.Candidates),
		AlternativesOmitted: len(r.Alternatives),
		PointersOmitted:     len(r.StandardPointers),
	}
	used, err := encodedSize(out)
	if err != nil {
		return result{}, err
	}
	used += wrapperBytes
	if out.Candidates, used, err = fit(r.Candidates, maxCandidates, used, projectCandidate); err != nil {
		return result{}, err
	}
	if out.Alternatives, used, err = fit(r.Alternatives, maxAlternatives, used, projectAlternative); err != nil {
		return result{}, err
	}
	if len(r.StandardPointers) > 0 {
		// The member name, its quotes, the colon, the brackets and the separating comma: `,"standard_pointers":[]`.
		used += len(`,"standard_pointers":[]`)
		if out.StandardPointers, _, err = fit(r.StandardPointers, maxPointers, used, projectPointer); err != nil {
			return result{}, err
		}
	}
	out.CandidatesOmitted = len(r.Candidates) - len(out.Candidates)
	out.AlternativesOmitted = len(r.Alternatives) - len(out.Alternatives)
	out.PointersOmitted = len(r.StandardPointers) - len(out.StandardPointers)
	return out, nil
}

// fit projects the leading items, at most limit, while the payload stays within payloadBytes. used is the
// payload's encoded size so far; fit returns it with the added items, each counted with a separating comma.
func fit[T, P any](items []T, limit, used int, project func(T) P) ([]P, int, error) {
	out := []P{}
	for _, it := range items[:min(len(items), limit)] {
		p := project(it)
		n, err := encodedSize(p)
		if err != nil {
			return nil, 0, err
		}
		if used+n+1 > payloadBytes {
			break
		}
		used += n + 1
		out = append(out, p)
	}
	return out, used, nil
}

func projectPointer(sp runatal.StandardPointer) pointer {
	p := pointer{Standard: projectStandard(sp.Standard)}
	p.Sources, p.SourcesOmitted = projectSources(sp.Sources)
	return p
}

func projectStandard(s runatal.Standard) standard {
	return standard{
		Scheme:        retrieved.Inline(s.Scheme, termBytes),
		Name:          retrieved.Inline(s.Name, termBytes),
		IRI:           retrieved.Opaque(s.IRI, uriBytes),
		Documentation: retrieved.Opaque(s.Documentation, uriBytes),
	}
}

// projectSources projects the leading sources, at most maxSources, and counts the rest.
func projectSources(ss []runatal.Source) ([]source, int) {
	out := make([]source, 0, min(len(ss), maxSources))
	for _, s := range ss[:min(len(ss), maxSources)] {
		out = append(out, source{
			ID:             retrieved.Opaque(s.ID, idBytes),
			Title:          retrieved.Inline(s.Title, titleBytes),
			URI:            retrieved.Opaque(s.URI, uriBytes),
			Audience:       retrieved.Structural(s.Audience, codeBytes),
			Classification: retrieved.Structural(s.Classification, codeBytes),
		})
	}
	return out, len(ss) - len(out)
}

func projectCandidate(c runatal.Candidate) meaning { return project1(c, true) }

func projectAlternative(c runatal.Candidate) meaning { return project1(c, false) }

// project1 projects a meaning. A candidate shows up to maxLabels label rows in full and up to maxRelated relations;
// an alternative shows only its matched row, without perspectives, contexts or example, and no relations. A meaning
// without a matched row (a hidden winner under prototype-v2) shows none, and an alternative counts every row omitted.
func project1(c runatal.Candidate, candidate bool) meaning {
	labels, relations := 1, 0
	if candidate {
		labels, relations = maxLabels, maxRelated
	}
	m := meaning{
		ConceptID:      retrieved.Opaque(c.ConceptID, idBytes),
		Text:           retrieved.Inline(c.Text, termBytes),
		PreferredLabel: new(retrieved.Inline(c.PreferredLabel, termBytes)),
		StandardName:   retrieved.Inline(c.StandardName, termBytes),
		Definition:     retrieved.Block(c.Definition, definitionBytes),
		Scope:          retrieved.Block(c.Scope, scopeBytes),
		Confidence: confidence{
			Level:      retrieved.Structural(string(c.Confidence.Level), codeBytes),
			Basis:      retrieved.Structural(string(c.Confidence.Basis), codeBytes),
			RuleMargin: c.Confidence.RuleMargin,
		},
		RuleScore:  &c.RuleScore,
		Observed:   &c.Observed,
		Editorial:  &c.Editorial,
		RankMillis: &c.RankMillis,
		Reasons:    make([]reason, 0, min(len(c.Reasons), maxReasons)),
	}
	if c.Standard != nil {
		s := projectStandard(*c.Standard)
		m.Standard = &s
	}
	for _, r := range c.Reasons[:min(len(c.Reasons), maxReasons)] {
		m.Reasons = append(m.Reasons, reason{
			Code:   retrieved.Structural(string(r.Code), codeBytes),
			Value:  retrieved.Structural(r.Value, valueBytes),
			Points: r.Points,
		})
	}
	m.Sources, m.SourcesOmitted = projectSources(c.Sources)
	m.ReasonsOmitted = len(c.Reasons) - len(m.Reasons)
	shown := c.Labels[:min(len(c.Labels), labels)]
	if !candidate && len(shown) > 0 && !shown[0].Matched {
		shown = nil
	}
	m.Labels = make([]label, 0, len(shown))
	for _, l := range shown {
		m.Labels = append(m.Labels, projectLabel(l, candidate))
	}
	m.Related = make([]related, 0, min(len(c.Related), relations))
	for _, r := range c.Related[:min(len(c.Related), relations)] {
		m.Related = append(m.Related, related{
			Kind:      retrieved.Structural(r.Kind, codeBytes),
			ConceptID: retrieved.Opaque(r.ConceptID, idBytes),
			Term:      retrieved.Inline(r.Term, rowTextBytes),
		})
	}
	m.DetailSources = make([]detailSource, 0, min(len(c.DetailSources), maxDetail))
	for _, s := range c.DetailSources[:min(len(c.DetailSources), maxDetail)] {
		m.DetailSources = append(m.DetailSources, detailSource{ID: retrieved.Opaque(s.ID, idBytes), Title: retrieved.Inline(s.Title, rowTextBytes)})
	}
	m.LabelsOmitted = len(c.Labels) - len(m.Labels)
	m.RelatedOmitted = len(c.Related) - len(m.Related)
	m.DetailSourcesOmitted = len(c.DetailSources) - len(m.DetailSources)
	return m
}

// projectLabel projects one label row; full adds its perspectives, contexts and example. Each ID list shows the row's
// leading IDs up to its cap, leaving out any of them that cannot be shown exactly; its counter says how many of the
// row's IDs are not shown.
func projectLabel(l runatal.Label, full bool) label {
	p := label{
		Matched:        l.Matched,
		Form:           retrieved.Inline(l.Form, rowTextBytes),
		Language:       retrieved.Structural(l.Language, languageBytes),
		Status:         retrieved.Structural(l.Status, codeBytes),
		Type:           retrieved.Structural(string(l.Type), codeBytes),
		AbbreviationOf: retrieved.Inline(l.AbbreviationOf, rowTextBytes),
	}
	if full {
		p.Perspectives, _ = retrieved.OpaqueSlice(l.Perspectives[:min(len(l.Perspectives), maxPerspectives)], queryIDBytes, maxPerspectives)
		p.Contexts, _ = retrieved.OpaqueSlice(l.Contexts[:min(len(l.Contexts), maxContexts)], queryIDBytes, maxContexts)
		p.Example = retrieved.Inline(l.Example, rowTextBytes)
	}
	p.PerspectivesOmitted = len(l.Perspectives) - len(p.Perspectives)
	p.ContextsOmitted = len(l.Contexts) - len(p.Contexts)
	return p
}

// encodedSize is v's length as encoding/json writes it, which is what the kit measures.
func encodedSize(v any) (int, error) {
	b, err := json.Marshal(v)
	return len(b), err
}
