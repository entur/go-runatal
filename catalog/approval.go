package catalog

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Choice supplies evidence and visibility for every approval, a scheme only
// for a new concept and a label ID only for an example. AbbreviationOf, the
// written-out form of an abbreviation, applies only to an alternative label.
type Choice struct {
	SchemeID       string
	SourceIDs      SourceIDs
	Disclose       bool
	LabelID        string
	AbbreviationOf string
}

// Addition contains exactly one new concept, alternative label or example.
// ConceptID and LabelID identify existing parents, where applicable.
type Addition struct {
	ConceptID string
	LabelID   string
	Concept   *Concept
	Label     *Label
	Example   *Example
}

// Resolution is the proposal and exact edit to confirm at Revision.
type Resolution struct {
	Record   runatal.Suggestion
	Choice   Choice
	Addition Addition
	Revision int64
}

// Resolve reads the proposal and catalog in a single snapshot. The host binds
// the action, canonical proposal, addition and revision into its confirmation
// and passes Approve the returned Resolution unchanged: Record.At is compared
// exactly, so a copy rebuilt from canonical fields or stored at lower time
// precision can let a published twin be taken for this proposal's approval.
func (s *Suggestions) Resolve(ctx context.Context, id string, choice Choice) (Resolution, error) {
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	var plan Resolution
	err := s.client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		d, rec, err := s.get(tx, id)
		if err != nil {
			return err
		}
		if !d.open(time.Now()) {
			return ErrStaleSuggestion
		}
		meta, docs, err := read(s.client, tx)
		if err != nil {
			return err
		}
		if meta.Revision < 1 {
			return ErrStaleSuggestion
		}
		c, err := Decode(docs)
		if err != nil {
			return err
		}
		choice.SourceIDs = slices.Clone(choice.SourceIDs)
		addition, err := addProposal(&c, rec, choice)
		if err != nil {
			return err
		}
		plan = Resolution{rec, choice, addition, meta.Revision}
		return nil
	}, firestore.ReadOnly)
	if err != nil {
		return Resolution{}, err
	}
	return plan, nil
}

// Approve publishes both editions and decides the proposal in one Write.
// A retry can recognize the published addition after TTL deletes the approval.
func (s *Suggestions) Approve(ctx context.Context, curator Owner, plan Resolution) error {
	if !curator.valid() || !s.matches(plan.Record) {
		return ErrStaleSuggestion
	}
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	_, err := Write(ctx, s.client, WriteOptions{}, func(_ context.Context, tx *firestore.Transaction, c *Catalog) error {
		d, rec, err := s.get(tx, plan.Record.ID)
		if err != nil {
			return err
		}
		if d == nil {
			// The exact addition, including its IDs and position, is a receipt even
			// after TTL deletes the row. It does not tell which proposal or revision
			// published it.
			if plan.Addition.present(c) {
				return errReceived
			}
			return ErrStaleSuggestion
		}
		if !bytes.Equal(rec.Canonical(), plan.Record.Canonical()) {
			return ErrStaleSuggestion
		}
		if d.Status == approved {
			return errReceived // abort Write before it can bump the revision
		}
		// WriteOptions.ExpectedRevision would reject an already approved retry
		// before we could check the receipt. Check it here in the same transaction.
		meta, err := tx.Get(s.client.Doc("meta/catalog"))
		if err != nil {
			return err
		}
		if meta.Data()["revision"] != plan.Revision {
			if !rec.At.Equal(plan.Record.At) && plan.Addition.present(c) {
				return errReceived // leave an identical resubmission pending
			}
			return ErrStaleRevision
		}
		addition, err := addProposal(c, rec, plan.Choice)
		if err != nil || !reflect.DeepEqual(addition, plan.Addition) {
			return ErrStaleSuggestion
		}
		if err := s.finish(d, curator, approved); err != nil {
			return err
		}
		return tx.Set(s.client.Collection("suggestions").Doc(rec.ID), d)
	})
	if !errors.Is(err, ErrCommitUnknown) && errors.Is(err, errReceived) {
		return nil
	}
	return err
}

func (a Addition) present(c *Catalog) bool {
	if a.Concept != nil {
		return reflect.DeepEqual(find(c.Concepts, a.Concept.ID), a.Concept)
	}
	parent := find(c.Concepts, a.ConceptID)
	if parent == nil {
		return false
	}
	if a.Label != nil {
		return slices.ContainsFunc(parent.Labels, func(l Label) bool { return reflect.DeepEqual(l, *a.Label) })
	}
	i := slices.IndexFunc(parent.Labels, func(l Label) bool { return l.ID == a.LabelID })
	return a.Example != nil && i >= 0 && slices.ContainsFunc(parent.Labels[i].Examples, func(e Example) bool {
		return reflect.DeepEqual(e, *a.Example)
	})
}

func find[T row](rows []T, id string) *T {
	for i := range rows {
		if rows[i].record().ID == id {
			return &rows[i]
		}
	}
	return nil
}

// addProposal edits a detached catalog in Resolve and repeats the same edit
// inside Write. Eligibility uses the current edition, including all transitive
// partner exclusions. The actual edit always addresses the full catalog by ID.
func addProposal(c *Catalog, rec runatal.Suggestion, choice Choice) (Addition, error) {
	view := *c
	if rec.Edition == runatal.EditionPartner {
		view = project(*c, true)
	}
	if len(choice.SourceIDs) == 0 || (rec.ConceptID != "" && choice.SchemeID != "") {
		return Addition{}, ErrStaleSuggestion
	}
	available := make(map[string]bool, len(view.Sources))
	for _, source := range view.Sources {
		available[source.ID] = source.ID != withheldID
	}
	for _, id := range choice.SourceIDs {
		if !available[id] {
			return Addition{}, ErrStaleSuggestion
		}
		delete(available, id)
	}
	// New IDs depend only on the proposal and the full catalog. Published fact
	// IDs never contain the proposal ID, which is subject to deletion with the queue row.
	internal := !choice.Disclose
	language := rec.Language
	sources := slices.Clone(choice.SourceIDs)
	word := rec.Kind == runatal.SuggestionTerm || rec.Kind == runatal.SuggestionSense
	if word && (rec.Meaning == "" || choice.LabelID != "") {
		return Addition{}, ErrStaleSuggestion
	}
	// An abbreviation joins the concept it abbreviates and never becomes a concept of its own.
	if choice.AbbreviationOf != "" && (!word || rec.ConceptID == "" || !termText(choice.AbbreviationOf)) {
		return Addition{}, ErrStaleSuggestion
	}
	if word && rec.ConceptID == "" {
		if len(c.Concepts) == 0 || find(view.Schemes, choice.SchemeID) == nil {
			return Addition{}, ErrStaleSuggestion
		}
		concepts := make(map[string]bool, len(c.Concepts))
		for _, concept := range c.Concepts {
			concepts[concept.ID] = true
		}
		id := newID(rec.Term, concepts)
		position := c.Concepts[len(c.Concepts)-1].Position + 1
		concept := Concept{
			Record:   Record{id, position},
			SchemeID: choice.SchemeID, RenderingMode: "preferredTerm", Internal: internal, SourceIDs: sources,
			PreferredLabels: []PreferredLabel{{ID: newID(id+" "+language, labelIDs(c)),
				Form: rec.Term, Language: language, Internal: internal, SourceIDs: sources}},
			Definitions: []Note{{Text: rec.Meaning, Language: &language, Internal: internal, SourceIDs: sources}},
		}
		c.Concepts = append(c.Concepts, concept)
		return Addition{Concept: &concept}, nil
	}
	concept := find(view.Concepts, rec.ConceptID)
	if concept == nil {
		return Addition{}, ErrStaleSuggestion
	}
	target := find(c.Concepts, rec.ConceptID)
	if word {
		for _, id := range rec.Contexts {
			if find(view.Contexts, id) == nil {
				return Addition{}, ErrStaleSuggestion
			}
		}
		label := Label{ID: newID(rec.ConceptID+" "+rec.Term, labelIDs(c)), Kind: "alternative", Form: rec.Term,
			Language: &language, Contexts: slices.Clone(rec.Contexts), Internal: internal, SourceIDs: sources}
		if choice.AbbreviationOf != "" {
			label.AbbreviationOf = new(choice.AbbreviationOf)
		}
		target.Labels = append(target.Labels, label)
		return Addition{ConceptID: rec.ConceptID, Label: &label}, nil
	}
	if rec.Kind != runatal.SuggestionExample || rec.Example == "" || rec.Meaning != "" || choice.LabelID == "" {
		return Addition{}, ErrStaleSuggestion
	}
	var match string
	for _, label := range concept.Labels {
		if label.Form == rec.Term {
			if match != "" {
				return Addition{}, ErrStaleSuggestion
			}
			match = label.ID
		}
	}
	if match != choice.LabelID {
		return Addition{}, ErrStaleSuggestion
	}
	i := slices.IndexFunc(target.Labels, func(l Label) bool { return l.ID == match })
	example := Example{ID: newID(rec.ConceptID+" "+rec.Term+" example", labelIDs(c)), Text: rec.Example,
		Internal: internal, SourceIDs: sources}
	target.Labels[i].Examples = append(target.Labels[i].Examples, example)
	return Addition{ConceptID: rec.ConceptID, LabelID: choice.LabelID, Example: &example}, nil
}

// labelIDs returns the namespace that preferred labels, labels and examples share (A.3).
func labelIDs(c *Catalog) map[string]bool {
	ids := map[string]bool{}
	for _, concept := range c.Concepts {
		for _, l := range concept.PreferredLabels {
			ids[l.ID] = true
		}
		for _, l := range concept.Labels {
			ids[l.ID] = true
			for _, e := range l.Examples {
				ids[e.ID] = true
			}
		}
	}
	return ids
}

// termText reports whether s is term text (A.1) as Load checks it: valid UTF-8
// without control characters other than white space, at most 256 bytes and 128
// runes before and after lookup key normalisation, and after it nonblank with
// at most 16 tokens.
func termText(s string) bool {
	const maxBytes, maxRunes, maxTokens = 256, 128, 16
	// White space is Unicode White_Space and U+001C to U+001F ("Normalisation").
	space := func(r rune) bool { return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f' }
	fits := func(s string) bool { return len(s) <= maxBytes && utf8.RuneCountInString(s) <= maxRunes }
	if !utf8.ValidString(s) || !fits(s) || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && !space(r) }) {
		return false
	}
	key := strings.Join(strings.FieldsFunc(norm.NFC.String(cases.Fold().String(norm.NFC.String(s))), space), " ")
	tokens := strings.FieldsFunc(key, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' && r != ':'
	})
	return key != "" && fits(key) && len(tokens) <= maxTokens
}

// newID returns the first of base, base-2, base-3 and so on that is not taken.
// The base is the lookup key form of text with every run of characters other
// than letters and decimal digits replaced by one "-" and the ends trimmed, or
// "concept" if that is empty. Before the suffix, the base is cut at a rune
// boundary, and a trailing "-" removed, so that the ID fits in 512 bytes.
func newID(text string, taken map[string]bool) string {
	const maxBytes = 512
	words := strings.FieldsFunc(norm.NFC.String(cases.Fold().String(norm.NFC.String(text))), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	base := strings.Join(words, "-")
	if base == "" {
		base = "concept"
	}
	for n := 1; ; n++ {
		id, suffix := base, ""
		if n > 1 {
			suffix = "-" + strconv.Itoa(n)
		}
		if size := maxBytes - len(suffix); len(id) > size {
			for !utf8.RuneStart(id[size]) {
				size--
			}
			id = strings.TrimSuffix(id[:size], "-")
		}
		if id += suffix; !taken[id] {
			return id
		}
	}
}
