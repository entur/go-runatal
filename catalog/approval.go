package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
)

// Choice supplies evidence and visibility for every approval, a scheme only
// for a new concept and a label ID only for an example.
type Choice struct {
	SchemeID  string
	SourceIDs SourceIDs
	Disclose  bool
	LabelID   string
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
		c, err := Decode(docs)
		if err != nil {
			return err
		}
		choice.SourceIDs = slices.Clone(choice.SourceIDs)
		addition, err := addProposal(&c, rec, choice, meta.Revision)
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
func (s *Suggestions) Approve(ctx context.Context, curator Owner, plan Resolution, policy int64) error {
	if !curator.valid() || !s.matches(plan.Record) {
		return ErrStaleSuggestion
	}
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	_, err := Write(ctx, s.client, WriteOptions{Policy: policy}, func(_ context.Context, tx *firestore.Transaction, c *Catalog) error {
		d, rec, err := s.get(tx, plan.Record.ID)
		if err != nil {
			return err
		}
		if d == nil {
			// New IDs embed plan.Revision + 1. Only one commit can move R to R+1,
			// so the exact addition is a receipt even after TTL deletes the row.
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
		addition, err := addProposal(c, rec, plan.Choice, plan.Revision)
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
func addProposal(c *Catalog, rec runatal.Suggestion, choice Choice, revision int64) (Addition, error) {
	view := *c
	if rec.Edition == runatal.EditionPartner {
		view = project(*c, true)
	}
	if len(choice.SourceIDs) == 0 || revision < 1 || (rec.ConceptID != "" && choice.SchemeID != "") {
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
	// A single approval occupies the next revision. Published fact IDs never
	// contain the proposal ID, which is subject to deletion with the queue row.
	internal := !choice.Disclose
	language := rec.Language
	sources := slices.Clone(choice.SourceIDs)
	word := rec.Kind == runatal.SuggestionTerm || rec.Kind == runatal.SuggestionSense
	if word && (rec.Meaning == "" || choice.LabelID != "") {
		return Addition{}, ErrStaleSuggestion
	}
	if word && rec.ConceptID == "" {
		if len(c.Concepts) == 0 || find(view.Schemes, choice.SchemeID) == nil {
			return Addition{}, ErrStaleSuggestion
		}
		position := c.Concepts[len(c.Concepts)-1].Position + 1
		concept := Concept{
			Record:   Record{fmt.Sprintf("concept-r%d", revision+1), position},
			SchemeID: choice.SchemeID, RenderingMode: "preferredTerm", Internal: internal, SourceIDs: sources,
			PreferredLabels: []PreferredLabel{{ID: fmt.Sprintf("preferred-r%d", revision+1),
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
		label := Label{ID: fmt.Sprintf("label-r%d", revision+1), Kind: "alternative", Form: rec.Term,
			Language: &language, Contexts: slices.Clone(rec.Contexts), Internal: internal, SourceIDs: sources}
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
	example := Example{ID: fmt.Sprintf("example-r%d", revision+1), Text: rec.Example, Internal: internal, SourceIDs: sources}
	target.Labels[i].Examples = append(target.Labels[i].Examples, example)
	return Addition{ConceptID: rec.ConceptID, LabelID: choice.LabelID, Example: &example}, nil
}
