package runatal

import (
	"slices"
	"testing"
)

// Provenance regressions: every emitted text and every scoring cue brings its own sources.

func addSource(p obj, id string) {
	p["sources"] = append(p["sources"].(arr), obj{"id": id, "title": id, "audience": "internal"})
}

func sourceIDs(c Candidate) []string {
	var out []string
	for _, s := range c.Sources {
		out = append(out, s.ID)
	}
	return out
}

func candidateFor(t *testing.T, e *Engine, q Query, concept string) Candidate {
	t.Helper()
	res, err := e.Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
		if c.ConceptID == concept {
			return c
		}
	}
	t.Fatalf("%+v: no candidate %q", q, concept)
	return Candidate{}
}

func requireSources(t *testing.T, c Candidate, want, absent []string) {
	t.Helper()
	got := sourceIDs(c)
	for _, id := range want {
		if !slices.Contains(got, id) {
			t.Errorf("%s %q: sources %v lack %q", c.ConceptID, c.Text, got, id)
		}
	}
	for _, id := range absent {
		if slices.Contains(got, id) {
			t.Errorf("%s %q: sources %v include %q, whose text is not emitted", c.ConceptID, c.Text, got, id)
		}
	}
}

// distinctProvenancePayload gives quay's matched label "stopp", its preferred label "plattform" and the Quay
// standard content distinct sources, and adds a standardTerm concept whose Bokmål translation has its own source.
func distinctProvenancePayload() obj {
	p := testPayload()
	for _, id := range []string{"label-origin", "preferred-origin", "standard-origin", "translation-origin"} {
		addSource(p, id)
	}
	quay := conceptAt(p, 0)
	quay["preferredLabels"].(arr)[0].(obj)["sourceIDs"] = arr{"preferred-origin"}
	quay["labels"].(arr)[1].(obj)["sourceIDs"] = arr{"label-origin"}
	p["standards"].(arr)[0].(obj)["sourceIDs"] = arr{"standard-origin"}
	p["standards"] = append(p["standards"].(arr), obj{"id": "std-dsj", "iri": "https://netex-cen.eu/ontology#DatedServiceJourney",
		"standard": "NeTEx", "name": "DatedServiceJourney", "sourceIDs": arr{"standard-origin"}})
	p["concepts"] = append(concepts(p), obj{
		"id": "dsj", "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "standardTerm",
		"preferredLabels": arr{obj{"id": "dsj-nb", "form": "datert avgang", "language": "nb", "sourceIDs": arr{"translation-origin"}}},
		"anchors":         arr{obj{"standardID": "std-dsj", "kind": "exact"}},
	})
	return p
}

func TestPreferredFallbackSources(t *testing.T) {
	e := mustLoad(t, distinctProvenancePayload())
	cases := []struct {
		q             Query
		concept, text string
		want, absent  []string
	}{
		// The Bokmål fallback is the head; the matched label is the gloss.
		{Query{Term: "stopp", Recipient: "passenger"}, "quay", "Plattform (stopp)",
			[]string{"src-a", "label-origin", "preferred-origin", "standard-origin"}, nil},
		// The standard name is the head; the fallback preferred label is the gloss.
		{Query{Term: "Quay", Sender: "developer"}, "quay", "Quay (plattform)",
			[]string{"src-a", "preferred-origin", "standard-origin"}, []string{"label-origin"}},
		// A context-specific preferred label replaces the fallback, so the fallback's source is not emitted.
		{Query{Term: "spor", Sender: "passenger", Contexts: []string{"mode-rail"}}, "quay", "Spor",
			[]string{"src-a", "standard-origin"}, []string{"preferred-origin", "label-origin"}},
		// The Bokmål translation after a standard-name head.
		{Query{Term: "DatedServiceJourney", Sender: "developer"}, "dsj", "DatedServiceJourney (datert avgang)",
			[]string{"src-a", "standard-origin", "translation-origin"}, nil},
	}
	for _, tc := range cases {
		c := candidateFor(t, e, tc.q, tc.concept)
		if c.Text != tc.text {
			t.Fatalf("%+v: text %q, want %q", tc.q, c.Text, tc.text)
		}
		requireSources(t, c, tc.want, tc.absent)
	}
}

func TestExampleCueSources(t *testing.T) {
	p := testPayload()
	for _, id := range []string{"ex-beta", "ex-alpha", "ex-alpha-later"} {
		addSource(p, id)
	}
	conceptAt(p, 0)["labels"].(arr)[1].(obj)["examples"] = arr{
		obj{"id": "x-beta", "text": "stopp beta", "sourceIDs": arr{"ex-beta"}},
		obj{"id": "x-alpha", "text": "stopp alpha", "sourceIDs": arr{"ex-alpha"}},
		obj{"id": "x-alpha-later", "text": "stopp alpha delta", "sourceIDs": arr{"ex-alpha-later"}},
	}
	e := mustLoad(t, p)
	// The first example with the best cue score (alpha: +1) supplies the evidence; equal later ones do not.
	c := candidateFor(t, e, Query{Term: "stopp", Phrase: "alpha"}, "quay")
	if c.RuleScore != 3 {
		t.Fatalf("rule score %d, want 2 + example cue 1", c.RuleScore)
	}
	requireSources(t, c, []string{"src-a", "ex-alpha"}, []string{"ex-beta", "ex-alpha-later"})
	// Without a cue, no example evidence.
	c = candidateFor(t, e, Query{Term: "stopp", Phrase: "omega"}, "quay")
	requireSources(t, c, []string{"src-a"}, []string{"ex-beta", "ex-alpha", "ex-alpha-later"})
}

func TestDomainCueSources(t *testing.T) {
	p := testPayload()
	addSource(p, "domain-origin")
	addSource(p, "domain-label-origin")
	addSource(p, "other-origin")
	p["schemes"] = append(p["schemes"].(arr), obj{"id": "other"})
	p["concepts"] = append(concepts(p),
		obj{"id": "cue", "scheme": "pt", "sourceIDs": arr{"domain-origin"}, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": "cue-nb", "form": "alpha", "language": "nb", "sourceIDs": arr{"domain-label-origin"}}}},
		obj{"id": "elsewhere", "scheme": "other", "sourceIDs": arr{"other-origin"}, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": "elsewhere-nb", "form": "gamma", "language": "nb"}}},
	)
	e := mustLoad(t, p)
	c := candidateFor(t, e, Query{Term: "stopp", Phrase: "alpha gamma"}, "quay")
	if c.RuleScore != 3 || !slices.ContainsFunc(c.Reasons, func(r Reason) bool { return r.Code == ReasonSameDomain }) {
		t.Fatalf("rule score %d, reasons %v; want 2 + same-domain 1", c.RuleScore, c.Reasons)
	}
	// The evidence is the cue entry's sources and its concept's; another scheme's vocabulary is not evidence.
	requireSources(t, c, []string{"src-a", "domain-origin", "domain-label-origin"}, []string{"other-origin"})
	c = candidateFor(t, e, Query{Term: "stopp", Phrase: "gamma"}, "quay")
	requireSources(t, c, []string{"src-a"}, []string{"domain-origin", "domain-label-origin", "other-origin"})
}
