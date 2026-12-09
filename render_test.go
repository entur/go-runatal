package runatal

import (
	"slices"
	"sync"
	"testing"
)

// TestRenderingContext covers doc/contract.adoc, "Engine and scoring": rendering uses the union of the caller's
// contexts and the winning label's contexts, not the caller's contexts alone. Expectations are derived from the
// internal fixture by hand.
func TestRenderingContext(t *testing.T) {
	e := mustInternal(t)
	cases := []struct {
		q    Query
		want string
	}{
		// The matched preferred label "buss for tog" carries mode-rail, so it is the passenger's and customer
		// service's preferred form; without that context the fallback would be erstatningsavgang. The head is the
		// term itself, so there is no gloss.
		{Query{Term: "buss for tog", Sender: "passenger"}, "Buss for tog"},
		{Query{Term: "buss for tog", Sender: "customer-service"}, "Buss for tog"},
		// quay: the preferred label is plattform; the passenger's preferred labels select spor for rail and kai for
		// water. The matched label brings its own context.
		{Query{Term: "spor", Sender: "passenger"}, "Spor"},
		{Query{Term: "kai", Sender: "passenger"}, "Kai"},
		{Query{Term: "plattform", Sender: "passenger", Contexts: []string{"mode-rail"}}, "Spor (plattform)"},
		{Query{Term: "plattform", Sender: "passenger", Contexts: []string{"mode-water"}}, "Kai (plattform)"},
		{Query{Term: "plattform", Sender: "passenger"}, "Plattform"},
		// The developer is addressed with the standard name; the official form plattform is the gloss.
		{Query{Term: "plattform", Sender: "developer"}, "Quay (plattform)"},
		// Recipient falls back to the sender, and can differ from it: spor is the passenger's word, not the
		// developer's, so it stays as the gloss after the standard name.
		{Query{Term: "spor", Sender: "passenger", Recipient: "developer"}, "Quay (spor)"},
	}
	for _, tc := range cases {
		res, err := e.Lookup(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Candidates) == 0 || res.Candidates[0].Text != tc.want {
			t.Errorf("%+v: %v, want %q", tc.q, texts(res.Candidates), tc.want)
		}
	}
	// The caller's contexts alone would render the fallback.
	ci := slices.IndexFunc(e.concepts, func(c concept) bool { return c.id == "replacement-journey" })
	if got, _ := e.official(&e.concepts[ci], e.perspectives["passenger"], nil); got != "erstatningsavgang" {
		t.Fatalf("official without the label's contexts = %q", got)
	}
}

func texts(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Text)
	}
	return out
}

// TestCandidateFields checks every descriptive field of one candidate. dated-service-journey renders in
// standardTerm mode and sales has no preferred label of its own, so the preferred label is the standard name and
// the Bokmål preferred label is the translation. Its sources are the concept's (netex, transmodel,
// example-internal-notes; the preferred label inherits them), the anchor association's (entur-developer), the
// standard content's (netex, transmodel), the definition's (transmodel) and the scope note's
// (example-internal-notes), sorted by ID.
func TestCandidateFields(t *testing.T) {
	e := mustInternal(t)
	res, err := e.Lookup(Query{Term: "datert avgang", Sender: "sales"})
	if err != nil {
		t.Fatal(err)
	}
	c := res.Candidates[0]
	if c.ConceptID != "dated-service-journey" || c.StandardName != "DatedServiceJourney" || c.PreferredLabel != "DatedServiceJourney" ||
		c.Text != "DatedServiceJourney (datert avgang)" || c.Definition != "En avgang på én bestemt driftsdag." ||
		c.Scope != "Brukes når en avgang må skilles fra samme avgang andre dager." || res.Snapshot.Sequence != internalSequence {
		t.Fatalf("candidate = %+v", c)
	}
	for i := 1; i < len(c.Sources); i++ {
		if c.Sources[i-1].ID >= c.Sources[i].ID {
			t.Fatal("sources not sorted by ID")
		}
	}
	if got, want := sourceIDs(c), []string{"entur-developer", "example-internal-notes", "netex", "transmodel"}; !slices.Equal(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
	// The internal-only source comes with its catalog record.
	i := slices.IndexFunc(c.Sources, func(s Source) bool { return s.ID == "example-internal-notes" })
	if s := c.Sources[i]; s.Audience != "internal" || s.Classification != "internal" || s.URI != "" {
		t.Fatalf("internal source = %+v", s)
	}
}

// TestResultsAreCopies checks that mutating a result, its standard references and its standard pointers included,
// does not change the engine, and that concurrent lookups agree (run with -race).
func TestResultsAreCopies(t *testing.T) {
	e := mustInternal(t)
	q := Query{Term: "billetten", Sender: "passenger", Phrase: "jeg finner ikke billetten"}
	first, err := e.Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	// ticket's "billett": preferred 3, sender 2, and an example cue of 1: of the example's words, finner is in the
	// phrase, billetten starts with the term and appen is not in the phrase.
	if c := first.Candidates[0]; c.ConceptID != "ticket" || c.RuleScore != 6 || len(c.Reasons) != 3 ||
		c.Reasons[2] != (Reason{Code: ReasonExampleCue, Points: 1}) {
		t.Fatalf("candidate = %+v", c)
	}
	first.Candidates[0].Reasons[0].Value = "x"
	first.Candidates[0].Sources[0].Title = "x"
	first.Candidates[0].Text = "x"
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			again, err := e.Lookup(q)
			if err != nil {
				t.Error(err)
				return
			}
			if again.Candidates[0].Reasons[0].Value == "x" || again.Candidates[0].Sources[0].Title == "x" || again.Candidates[0].Text == "x" {
				t.Error("a result shares memory with the engine")
			}
		})
	}
	wg.Wait()

	quay := Query{Term: "plattform"}
	pointer := Query{Term: "JourneyPattern"}
	for range 2 {
		r, err := e.Lookup(quay)
		if err != nil {
			t.Fatal(err)
		}
		if s := r.Candidates[0].Standard; s == nil || s.Name != "Quay" || s.Documentation != "https://example.org/netex/Quay" {
			t.Fatalf("standard = %+v", s)
		}
		r.Candidates[0].Standard.Documentation = "x"
		r, err = e.Lookup(pointer)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.StandardPointers) != 1 || r.StandardPointers[0].Standard.Name != "JourneyPattern" ||
			r.StandardPointers[0].Sources[0].Title != "NeTEx (CEN/TS 16614)" {
			t.Fatalf("pointers = %+v", r.StandardPointers)
		}
		r.StandardPointers[0].Standard.Name = "x"
		r.StandardPointers[0].Sources[0].Title = "x"
		r.StandardPointers[0].Sources = r.StandardPointers[0].Sources[:0]
		r.StandardPointers[0] = StandardPointer{}
	}
}

// TestStandardVocabularyIndependentOfAddressWith checks that standardVocabulary (default false) only adds the
// perspective to derived entries' sender list, and so the +2 sender points, while addressWith alone chooses the
// rendering head.
func TestStandardVocabularyIndependentOfAddressWith(t *testing.T) {
	p := testPayload()
	p["perspectives"] = append(p["perspectives"].(arr),
		obj{"id": "expert", "addressWith": "standardTerm"},                             // standardVocabulary omitted: false
		obj{"id": "clerk", "addressWith": "preferredTerm", "standardVocabulary": true}, // vocabulary without standard address
	)
	e := mustLoad(t, p)
	cases := []struct {
		sender  string
		score   int
		sender2 bool
		text    string
	}{
		{"developer", 4, true, "Quay (plattform)"},
		{"expert", 2, false, "Quay (plattform)"},
		{"clerk", 4, true, "Plattform (Quay)"},
		{"passenger", 2, false, "Plattform (Quay)"},
	}
	for _, tc := range cases {
		c := candidateFor(t, e, Query{Term: "Quay", Sender: tc.sender}, "quay")
		hasSender := slices.ContainsFunc(c.Reasons, func(r Reason) bool { return r.Code == ReasonSender })
		if c.RuleScore != tc.score || hasSender != tc.sender2 || c.Text != tc.text {
			t.Errorf("%s: score %d, sender reason %v, text %q; want %d, %v, %q", tc.sender, c.RuleScore, hasSender, c.Text,
				tc.score, tc.sender2, tc.text)
		}
	}
}
