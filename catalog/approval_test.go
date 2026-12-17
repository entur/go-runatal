package catalog

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
)

func TestAddProposal(t *testing.T) {
	rec := runatal.Suggestion{Edition: runatal.EditionPartner, Kind: runatal.SuggestionTerm,
		Term: "azure", Meaning: "A shade", Language: "nb"}
	choice := Choice{SchemeID: "palette", SourceIDs: SourceIDs{"index"}}
	c := fixture()
	a, err := addProposal(&c, rec, choice)
	want := Concept{Record: Record{"azure", 5}, SchemeID: "palette", RenderingMode: "preferredTerm",
		SourceIDs: SourceIDs{"index"}, Internal: true,
		PreferredLabels: []PreferredLabel{{ID: "azure-nb", Form: "azure", Language: "nb", Internal: true, SourceIDs: SourceIDs{"index"}}},
		Definitions:     []Note{{Text: "A shade", Language: new("nb"), Internal: true, SourceIDs: SourceIDs{"index"}}}}
	if err != nil || !reflect.DeepEqual(a, Addition{Concept: &want}) || !reflect.DeepEqual(c.Concepts[5], want) {
		t.Fatalf("new concept: %+v, %v", a.Concept, err)
	}
	if find(project(c, true).Concepts, want.ID) != nil {
		t.Fatal("private concept visible")
	}
	rec.Kind, rec.ConceptID, rec.Contexts = runatal.SuggestionSense, "blue", []string{"art"}
	choice.SchemeID, choice.Disclose = "", true
	a, err = addProposal(&c, rec, choice)
	label := Label{ID: "blue-azure", Form: "azure", Language: new("nb"), Kind: "alternative",
		Contexts: []string{"art"}, SourceIDs: SourceIDs{"index"}}
	visible := project(c, true).Concepts[0].Labels
	if err != nil || !reflect.DeepEqual(a, Addition{ConceptID: "blue", Label: &label}) || !a.present(&c) ||
		!reflect.DeepEqual(visible[len(visible)-1], label) {
		t.Fatalf("alternative label: %+v, %v", a.Label, err)
	}
	if _, err := Render(c, 10, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	// Approving the same sense and term again skips the IDs now taken in each namespace.
	if a, err := addProposal(&c, rec, choice); err != nil || a.Label.ID != "blue-azure-2" {
		t.Fatalf("second label: %+v, %v", a.Label, err)
	}
	rec.Kind, rec.ConceptID, rec.Contexts, choice.SchemeID = runatal.SuggestionTerm, "", nil, "palette"
	a, err = addProposal(&c, rec, choice)
	if err != nil || a.Concept.ID != "azure-2" || a.Concept.PreferredLabels[0].ID != "azure-2-nb" {
		t.Fatalf("second concept: %+v, %v", a.Concept, err)
	}
	// The label ID "sky" leaves the concept ID "sky" free.
	rec.Term = "Sky"
	a, err = addProposal(&c, rec, choice)
	if err != nil || a.Concept.ID != "sky" || a.Concept.PreferredLabels[0].ID != "sky-nb" {
		t.Fatalf("concept named after a label: %+v, %v", a.Concept, err)
	}
}

func TestNewID(t *testing.T) {
	a511 := strings.Repeat("a", 511)
	for _, tc := range []struct {
		text  string
		taken []string
		want  string
	}{
		{"Change Control Board", nil, "change-control-board"},
		{"check-in/check-out", nil, "check-in-check-out"},
		{"  «Rush» -- hour!? ", nil, "rush-hour"},
		{"Linje 31E", nil, "linje-31e"},
		{"Blåbærsyltetøy", nil, "blåbærsyltetøy"},
		{"ÆRØ Å", nil, "ærø-å"},
		{"Bla\u030Abær", nil, "blåbær"}, // NFC composes a + U+030A COMBINING RING ABOVE
		{"Straße", nil, "strasse"},      // full case folding
		{"azure", []string{"azure"}, "azure-2"},
		{"azure", []string{"azure", "azure-2", "azure-4"}, "azure-3"},
		{"azure", []string{"azure-2"}, "azure"},
		{"?!", nil, "concept"},
		{"_", []string{"concept"}, "concept-2"},
		{a511 + "a", nil, a511 + "a"},                                         // 512 bytes fit
		{a511 + "aa", nil, a511 + "a"},                                        // 513 bytes are cut to 512
		{a511 + "a", []string{a511 + "a"}, a511[1:] + "-2"},                   // 510 bytes and the suffix
		{"a" + strings.Repeat("å", 256), nil, "a" + strings.Repeat("å", 255)}, // byte 512 is inside an å
		{a511 + " b", nil, a511},                                              // the cut ends in "-"
	} {
		taken := map[string]bool{}
		for _, id := range tc.taken {
			taken[id] = true
		}
		if got := newID(tc.text, taken); got != tc.want {
			t.Errorf("newID(%q, %q) = %q, want %q", tc.text, tc.taken, got, tc.want)
		}
	}
}

func TestPartnerTargets(t *testing.T) {
	for _, tc := range []struct {
		name, concept, scheme, source, label, term, context string
	}{
		{name: "private scheme", scheme: "private", source: "index"},
		{name: "withheld source", scheme: "palette", source: "restricted"},
		{name: "marker", scheme: "palette", source: withheldID},
		{name: "missing evidence", scheme: "palette"},
		{name: "internal concept", concept: "green", source: "index"},
		{name: "removed preferred label", concept: "gray", source: "index"},
		{name: "removed scheme", concept: "gold", source: "index"},
		{name: "hidden context", concept: "blue", source: "index", context: "inside"},
		{name: "filtered label", concept: "blue", source: "index", term: "mix", label: "mix"},
		{name: "wrong label", concept: "blue", source: "index", term: "sky", label: "ink"},
		{name: "preferred only", concept: "blue", source: "index", term: "blue", label: "b"},
		{name: "case differs", concept: "blue", source: "index", term: "Sky", label: "sky"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := runatal.Suggestion{Edition: runatal.EditionPartner, Kind: runatal.SuggestionTerm,
				ConceptID: tc.concept, Term: "azure", Language: "nb", Meaning: "A shade"}
			if tc.term != "" {
				rec.Kind, rec.Term, rec.Example, rec.Meaning = runatal.SuggestionExample, tc.term, "Clear sky", ""
			}
			if tc.context != "" {
				rec.Contexts = []string{tc.context}
			}
			choice := Choice{SchemeID: tc.scheme, LabelID: tc.label}
			if tc.source != "" {
				choice.SourceIDs = SourceIDs{tc.source}
			}
			c := fixture()
			if _, err := addProposal(&c, rec, choice); !errors.Is(err, ErrStaleSuggestion) || !reflect.DeepEqual(c, fixture()) {
				t.Fatalf("ineligible target: %v", err)
			}
		})
	}
}

func TestExampleLabel(t *testing.T) {
	c := fixture()
	// An internal label of the same form. Its ID takes the first example ID, because
	// labels and examples share one namespace.
	c.Concepts[0].Labels = slices.Insert(c.Concepts[0].Labels, 0,
		Label{ID: "blue-sky-example", Form: "sky", Kind: "alternative", Internal: true})
	rec := runatal.Suggestion{Edition: runatal.EditionInternal, Kind: runatal.SuggestionExample,
		ConceptID: "blue", Term: "sky", Example: "Clear sky"}
	choice := Choice{LabelID: "sky", SourceIDs: SourceIDs{"index"}}
	if _, err := addProposal(&c, rec, choice); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("ambiguous label: %v", err)
	}
	rec.Edition = runatal.EditionPartner
	a, err := addProposal(&c, rec, choice)
	want := Example{ID: "blue-sky-example-2", Text: "Clear sky", Internal: true, SourceIDs: SourceIDs{"index"}}
	labels := c.Concepts[0].Labels
	if err != nil || !reflect.DeepEqual(a, Addition{ConceptID: "blue", LabelID: "sky", Example: &want}) || !a.present(&c) ||
		len(labels[0].Examples) != 0 || !reflect.DeepEqual(labels[1].Examples[2], want) ||
		len(project(c, true).Concepts[0].Labels[0].Examples) != 1 {
		t.Fatalf("wrong example or visibility: %+v, %v", a, err)
	}
}

// TestAbbreviation: an abbreviation joins the concept it abbreviates as an alternative label with abbreviationOf,
// which the partner edition keeps under the label's own evidence. It is refused for a new concept, for an example
// and outside the term-text limits (A.1), which Load applies to the published label too.
func TestAbbreviation(t *testing.T) {
	rec := runatal.Suggestion{Edition: runatal.EditionPartner, Kind: runatal.SuggestionTerm, ConceptID: "blue",
		Term: "BL", Meaning: "Short for blue", Language: "nb"}
	choice := Choice{SourceIDs: SourceIDs{"index"}, Disclose: true, AbbreviationOf: "blue"}
	c := fixture()
	a, err := addProposal(&c, rec, choice)
	want := Label{ID: "blue-bl", Form: "BL", Language: new("nb"), Kind: "alternative", AbbreviationOf: new("blue"),
		SourceIDs: SourceIDs{"index"}}
	visible := project(c, true).Concepts[0].Labels
	if err != nil || !reflect.DeepEqual(a, Addition{ConceptID: "blue", Label: &want}) || !a.present(&c) ||
		!reflect.DeepEqual(visible[len(visible)-1], want) {
		t.Fatalf("abbreviation: %+v, %v", a.Label, err)
	}
	if _, err := Render(c, 10, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}

	concept := rec
	concept.ConceptID = ""
	example := runatal.Suggestion{Edition: runatal.EditionPartner, Kind: runatal.SuggestionExample, ConceptID: "blue",
		Term: "sky", Example: "Clear sky", Language: "nb"}
	for _, tc := range []struct {
		name   string
		rec    runatal.Suggestion
		choice Choice
	}{
		{"new concept", concept, Choice{SchemeID: "palette", SourceIDs: SourceIDs{"index"}}},
		{"example", example, Choice{SourceIDs: SourceIDs{"index"}, LabelID: "sky"}},
	} {
		c := fixture()
		if _, err := addProposal(&c, tc.rec, tc.choice); err != nil {
			t.Fatalf("%s without abbreviationOf: %v", tc.name, err)
		}
		c = fixture()
		tc.choice.AbbreviationOf = "blue"
		if _, err := addProposal(&c, tc.rec, tc.choice); !errors.Is(err, ErrStaleSuggestion) || !reflect.DeepEqual(c, fixture()) {
			t.Errorf("%s with abbreviationOf: %v", tc.name, err)
		}
	}

	// At most 256 bytes, 128 runes and 16 tokens before and after normalisation.
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"256 bytes in 128 runes", strings.Repeat("ø", 128), true},
		{"129 runes", strings.Repeat("a", 129), false},
		{"258 bytes in 86 runes", strings.Repeat("€", 86), false},
		{"16 tokens", strings.TrimSpace(strings.Repeat("a ", 16)), true},
		{"17 tokens", strings.TrimSpace(strings.Repeat("a ", 17)), false},
		{"white space", "a\tb\x1fc", true},
		{"blank", " \t ", false},
		{"control character", "a\x07b", false},
		{"NUL", "a\x00b", false},
		{"invalid UTF-8", "a\xffb", false},
		{"128 runes after case folding", strings.Repeat("ß", 64), true}, // ß folds to ss
		{"130 runes after case folding", strings.Repeat("ß", 65), false},
		// The vector of "Stream-safe NFC": normalisation inserts U+034F, one rune over the limit with 95 × a.
		{"128 runes with a joiner", "x" + strings.Repeat("\u0301", 31) + " " + strings.Repeat("a", 94), true},
		{"129 runes with a joiner", "x" + strings.Repeat("\u0301", 31) + " " + strings.Repeat("a", 95), false},
	} {
		c := fixture()
		choice.AbbreviationOf = tc.text
		if _, err := addProposal(&c, rec, choice); (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrStaleSuggestion)) {
			t.Errorf("%s: %v, want accepted %v", tc.name, err, tc.ok)
		}
		c = fixture()
		c.Concepts[0].Labels[0].AbbreviationOf = new(tc.text)
		if _, err := Render(c, 10, time.Unix(100, 0)); (err == nil) != tc.ok {
			t.Errorf("%s: Render gives %v, want accepted %v", tc.name, err, tc.ok)
		}
	}
}

func TestApproval(t *testing.T) {
	ctx := t.Context()
	client := emulator(t)
	s := storeFor(t, client, runatal.EditionPartner, SuggestionLimits{2, 10, 3, 3, 1, 1})
	owner, curator := Owner{"issuer", "one", "studio"}, Owner{"issuer", "editor", "studio"}
	if _, err := Write(ctx, client, WriteOptions{}, func(_ context.Context, _ *firestore.Transaction, c *Catalog) error {
		*c = fixture()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := proposal(t, s.edition, "azure")
	if err := s.Save(ctx, owner, rec); err != nil {
		t.Fatal(err)
	}
	choice := Choice{SchemeID: "palette", SourceIDs: SourceIDs{"index"}}
	other := storeFor(t, client, runatal.EditionInternal, s.limits)
	if _, err := other.Resolve(ctx, rec.ID, choice); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("foreign point read: %v", err)
	}
	plan, err := s.Resolve(ctx, rec.ID, choice)
	if err != nil || plan.Revision != 1 || !reflect.DeepEqual(plan.Record, rec) ||
		plan.Addition.Concept.ID != "azure" || plan.Addition.Concept.PreferredLabels[0].ID != "azure-nb" {
		t.Fatalf("resolve: %+v, %v", plan, err)
	}
	if _, err := Write(ctx, client, WriteOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, plan); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("moved revision: %v", err)
	}
	plan, err = s.Resolve(ctx, rec.ID, choice)
	if err != nil {
		t.Fatal(err)
	}
	plan.Addition.Concept.Internal = false
	if err := s.Approve(ctx, curator, plan); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("changed disclosure: %v", err)
	}
	plan.Addition.Concept.Internal = true
	d := physical(t, s, rec.ID)
	if d.Status != pending {
		t.Fatal("refusal decided the suggestion")
	}
	if err := s.Reject(ctx, curator, rec); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, plan); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("approved a rejected proposal: %v", err)
	}
	ref := client.Collection("suggestions").Doc(rec.ID)
	// A pending import retains the old history and can have no open owners.
	d.Owners = nil
	expiry := d.ExpireAt
	d.ExpireAt = time.Now().Add(-time.Minute)
	if _, err := ref.Set(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, plan); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("approved an expired proposal: %v", err)
	}
	d.ExpireAt = expiry
	if _, err := ref.Set(ctx, d); err != nil {
		t.Fatal(err)
	}
	// Different proposals of one term resolved at the same revision share a prospective ID.
	second := Owner{"issuer", "two", "gallery"}
	rival := proposal(t, s.edition, "Azure")
	if err := s.Save(ctx, second, rival); err != nil {
		t.Fatal(err)
	}
	unpublished, err := s.Resolve(ctx, rival.ID, choice)
	if err != nil || unpublished.Revision != plan.Revision || unpublished.Addition.Concept.ID != plan.Addition.Concept.ID {
		t.Fatalf("expected two plans for the same concept ID: %v", err)
	}
	// Contexts distinguish the proposals but do not change a new concept.
	twinOwner := Owner{"issuer", "four", "museum"}
	twin := proposal(t, s.edition, rec.Term, "art")
	if err := s.Save(ctx, twinOwner, twin); err != nil {
		t.Fatal(err)
	}
	twinPlan, err := s.Resolve(ctx, twin.ID, choice)
	if err != nil || twin.ID == rec.ID || twinPlan.Revision != plan.Revision ||
		!reflect.DeepEqual(twinPlan.Addition, plan.Addition) {
		t.Fatalf("expected distinct proposals with identical additions: %v", err)
	}
	if err := s.Approve(ctx, curator, plan); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, twinPlan); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("pending twin: %v", err)
	}
	if row := physical(t, s, twin.ID); row.Status != pending || !slices.Equal(row.Owners, []identity{twinOwner.identity()}) {
		t.Fatal("pending twin lost its status or owner")
	}
	again, err := s.Resolve(ctx, twin.ID, choice)
	if err != nil || again.Addition.Concept.ID != "azure-2" || again.Addition.Concept.PreferredLabels[0].ID != "azure-2-nb" {
		t.Fatalf("twin after approval: %+v, %v", again.Addition, err)
	}
	if err := s.Approve(ctx, curator, plan); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if err := s.Save(ctx, owner, rec); err != nil {
		t.Fatalf("approved retry charged: %v", err)
	}
	d = physical(t, s, rec.ID)
	if d.Status != approved || len(d.Owners) != 0 || len(d.Events) != 2 ||
		d.Events[1].Actor != curator.identity() || d.ExpireAt.After(time.Now()) {
		t.Fatalf("bad approval: %+v", d)
	}
	meta, err := client.Doc("meta/catalog").Get(ctx)
	if err != nil || meta.Data()["revision"] != int64(3) {
		t.Fatalf("wrong revision: %v, %v", meta, err)
	}
	doc, err := client.Collection("concepts").Doc(DocumentKey(plan.Addition.Concept.ID)).Get(ctx)
	if err != nil || doc.Data()["internal"] != true {
		t.Fatalf("missing private concept: %v, %v", doc, err)
	}
	if _, err := ref.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, plan); err != nil {
		t.Fatalf("retry after TTL deletion: %v", err)
	}
	if err := s.Withdraw(ctx, second, rival); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Collection("suggestions").Doc(rival.ID).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, unpublished); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("same ID but different addition: %v", err)
	}
	after, err := client.GetAll(ctx, []*firestore.DocumentRef{meta.Ref, doc.Ref, ref})
	if err != nil {
		t.Fatal(err)
	}
	if !after[0].UpdateTime.Equal(meta.UpdateTime) || !after[1].UpdateTime.Equal(doc.UpdateTime) || after[2].Exists() {
		t.Fatal("retry changed metadata, concept or suggestion")
	}
	if err := s.Save(ctx, Owner{"issuer", "three", "workshop"}, proposal(t, s.edition, rec.Term)); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, curator, plan); err != nil {
		t.Fatalf("retry after identical resubmission: %v", err)
	}
	after, err = client.GetAll(ctx, []*firestore.DocumentRef{meta.Ref, ref})
	if err != nil || !after[0].UpdateTime.Equal(meta.UpdateTime) || after[1].Data()["status"] != pending {
		t.Fatalf("retry changed the revision or decided the resubmission: %v", err)
	}
}

// TestAbbreviationApproval: Approve rechecks the written-out form and publishes the abbreviation as a label of the
// concept it abbreviates, which a lookup in the partner edition shows as an abbreviation.
func TestAbbreviationApproval(t *testing.T) {
	ctx := t.Context()
	client := emulator(t)
	s := storeFor(t, client, runatal.EditionPartner, SuggestionLimits{2, 10, 3, 3, 1, 1})
	if _, err := Write(ctx, client, WriteOptions{}, func(_ context.Context, _ *firestore.Transaction, c *Catalog) error {
		*c = fixture()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := prepared(t, s.edition, runatal.SuggestionInput{Term: "BL", Meaning: "Short for blue", ConceptID: "blue"})
	if err := s.Save(ctx, Owner{"issuer", "one", "studio"}, rec); err != nil {
		t.Fatal(err)
	}
	plan, err := s.Resolve(ctx, rec.ID, Choice{SourceIDs: SourceIDs{"index"}, Disclose: true, AbbreviationOf: "blue"})
	// A prepared record's contexts are [] when none.
	want := Label{ID: "blue-bl", Form: "BL", Language: new("nb"), Kind: "alternative", AbbreviationOf: new("blue"),
		Contexts: []string{}, SourceIDs: SourceIDs{"index"}}
	if err != nil || !reflect.DeepEqual(plan.Addition, Addition{ConceptID: "blue", Label: &want}) {
		t.Fatalf("resolve: %+v, %v", plan.Addition.Label, err)
	}
	curator := Owner{"issuer", "editor", "studio"}
	changed := plan
	changed.Choice.AbbreviationOf = "bleu"
	if err := s.Approve(ctx, curator, changed); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("changed choice: %v", err)
	}
	label := want
	label.AbbreviationOf = new("bleu")
	changed = plan
	changed.Addition.Label = &label
	if err := s.Approve(ctx, curator, changed); !errors.Is(err, ErrStaleSuggestion) {
		t.Fatalf("changed addition: %v", err)
	}
	if err := s.Approve(ctx, curator, plan); err != nil {
		t.Fatal(err)
	}
	d, err := Store{Client: client, Edition: runatal.EditionPartner}.Fetch(ctx, refresh.Current{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Body.Close()
	e, err := runatal.Load(d.Body, d.Manifest, runatal.LoadOptions{View: runatal.PartnerView})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Lookup(runatal.Query{Term: "BL"})
	if err != nil || len(r.Candidates) != 1 {
		t.Fatalf("lookup: %+v, %v", r, err)
	}
	// By hand: blue's only partner preferred label is "blue", and the matched label comes first.
	got := r.Candidates[0]
	first := runatal.Label{Matched: true, Form: "BL", Language: "nb", Status: "admitted", Type: runatal.LabelAbbreviation,
		AbbreviationOf: "blue"}
	if got.ConceptID != "blue" || got.Text != "Blue (BL)" || !reflect.DeepEqual(got.Labels[0], first) {
		t.Fatalf("published abbreviation: %+v", got)
	}
}
