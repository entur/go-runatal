package runatal

import (
	"fmt"
	"slices"
	"testing"
)

// weightPayload builds concepts a, b and c that all have the word "ord". labelA and labelB set their label
// fields; c's label is deprecated with a mismatching context so it scores lowest (alternative). weights are
// weight records.
func weightPayload(labelA, labelB obj, weights ...obj) obj {
	p := testPayload()
	mk := func(id string, l obj) obj {
		l["id"] = id + "-ord"
		l["form"] = "ord"
		l["kind"] = "alternative"
		return obj{
			"id": id, "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": id + "-nb", "form": id + "-navn", "language": "nb"}},
			"labels":          arr{l},
		}
	}
	p["concepts"] = arr{
		mk("a", labelA),
		mk("b", labelB),
		mk("c", obj{"status": "deprecated", "contexts": arr{"mode-bus"}}),
	}
	p["standards"] = arr{}
	w := arr{}
	for _, x := range weights {
		x["asOf"] = "2026-11-29T00:00:00Z"
		if x["observed"] != nil || x["editorial"] != nil {
			x["sourceIDs"] = arr{"src-b"}
		}
		w = append(w, x)
	}
	p["weights"] = w
	return p
}

func weight(entry string, observed, editorial int) obj {
	return obj{"entryID": entry, "observed": observed, "editorial": editorial}
}

type outcome struct {
	candidates, alternatives []string
	ambiguous                bool
}

func lookupOutcome(t *testing.T, e *Engine) (outcome, Result) {
	t.Helper()
	res, err := e.Lookup(Query{Term: "ord", Sender: "passenger", Contexts: []string{"mode-rail"}})
	if err != nil {
		t.Fatal(err)
	}
	return outcome{ids(res.Candidates), ids(res.Alternatives), res.Ambiguous}, res
}

func TestRankMillis(t *testing.T) {
	cases := []struct{ rule, o, e, want int }{
		{0, 0, 0, 0},
		{3, 0, 0, 3000},
		{3, 1000, 1000, 3490},
		{3, 999, 0, 3239},
		{3, 0, 3, 3000},
		{3, 5, 4, 3002},
		{-2, 1000, 0, -1760},
	}
	for _, tc := range cases {
		if got := rankMillis(tc.rule, tc.o, tc.e); got != tc.want {
			t.Errorf("rankMillis(%d, %d, %d) = %d, want %d", tc.rule, tc.o, tc.e, got, tc.want)
		}
	}
}

func TestWeightBoundaries(t *testing.T) {
	admitted := func() obj { return obj{} }
	sender := func() obj { return obj{"perspectives": arr{"passenger"}} } // 2 + 2
	senderPreferred := func() obj { return obj{"status": "preferred", "perspectives": arr{"passenger"}} }
	cases := []struct {
		name    string
		a, b    func() obj
		neutral outcome
		gap     int
	}{
		// a 2, b 2: gap 0, ambiguous, both shortlisted.
		{"gap 0", admitted, admitted, outcome{[]string{"a", "b"}, []string{"c"}, true}, 0},
		// a 5 (preferred 3 + sender 2), b 4 (admitted 2 + sender 2): gap 1, ambiguous.
		{"gap 1", senderPreferred, sender, outcome{[]string{"a", "b"}, []string{"c"}, true}, 1},
		// a 4, b 2: gap exactly 2, one shortlist item.
		{"gap 2", sender, admitted, outcome{[]string{"a"}, []string{"b", "c"}, false}, 2},
	}
	extremes := [][2]int{{0, 0}, {1, 0}, {0, 1}, {1000, 0}, {0, 1000}, {1000, 1000}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			neutral, res := lookupOutcome(t, mustLoad(t, weightPayload(tc.a(), tc.b())))
			if !equalOutcome(neutral, tc.neutral) {
				t.Fatalf("neutral = %+v, want %+v", neutral, tc.neutral)
			}
			if d := res.Candidates[0].RuleScore - res.Candidates[len(res.Candidates)-1].RuleScore; len(res.Candidates) > 1 && d != tc.gap {
				t.Fatalf("rule gap %d", d)
			}
			for _, wb := range extremes {
				for _, wa := range extremes {
					name := fmt.Sprintf("a=%v b=%v", wa, wb)
					p := weightPayload(tc.a(), tc.b(), weight("a-ord", wa[0], wa[1]), weight("b-ord", wb[0], wb[1]), weight("c-ord", 1000, 1000))
					got, res := lookupOutcome(t, mustLoad(t, p))
					// Shortlist membership and ambiguity never change.
					if got.ambiguous != neutral.ambiguous ||
						!slices.Equal(slices.Sorted(slices.Values(got.candidates)), slices.Sorted(slices.Values(neutral.candidates))) ||
						!slices.Equal(slices.Sorted(slices.Values(got.alternatives)), slices.Sorted(slices.Values(neutral.alternatives))) {
						t.Fatalf("%s: %+v, neutral %+v", name, got, neutral)
					}
					// A lower rule score never ranks first.
					for i := 1; i < len(res.Candidates); i++ {
						if res.Candidates[i].RuleScore > res.Candidates[0].RuleScore {
							t.Fatalf("%s: %s (rule %d) ahead of %s (rule %d)", name, res.Candidates[0].ConceptID,
								res.Candidates[0].RuleScore, res.Candidates[i].ConceptID, res.Candidates[i].RuleScore)
						}
					}
					// Candidates are ordered by rankMillis, then concept ID.
					for i := 1; i < len(res.Candidates); i++ {
						if res.Candidates[i].RankMillis > res.Candidates[i-1].RankMillis {
							t.Fatalf("%s: not ordered by rankMillis", name)
						}
					}
					// Exact ties reorder only by weight.
					if tc.gap == 0 {
						want := "a"
						if rankMillis(2, wb[0], wb[1]) > rankMillis(2, wa[0], wa[1]) {
							want = "b"
						}
						if got.candidates[0] != want {
							t.Fatalf("%s: first %s, want %s", name, got.candidates[0], want)
						}
					}
				}
			}
		})
	}
}

func equalOutcome(a, b outcome) bool {
	return a.ambiguous == b.ambiguous && slices.Equal(a.candidates, b.candidates) && slices.Equal(a.alternatives, b.alternatives)
}

func TestWeightsReported(t *testing.T) {
	p := weightPayload(obj{}, obj{}, weight("b-ord", 500, 1000))
	_, res := lookupOutcome(t, mustLoad(t, p))
	b := res.Candidates[0]
	if b.ConceptID != "b" || b.Observed != 500 || b.Editorial != 1000 || b.RankMillis != 2370 || b.RuleScore != 2 {
		t.Fatalf("b = %+v", b)
	}
	// The nonzero weight's own sources are among the candidate's dependencies.
	var srcs []string
	for _, s := range b.Sources {
		srcs = append(srcs, s.ID)
	}
	if !slices.Equal(srcs, []string{"src-a", "src-b"}) {
		t.Fatalf("sources = %v", srcs)
	}
}

// TestWeightOfRepresentativeOnly checks that only the representative entry's weight counts: a later duplicate
// label of the same concept with a higher weight is not added in.
func TestWeightOfRepresentativeOnly(t *testing.T) {
	p := weightPayload(obj{}, obj{}, weight("a-ord", 100, 0), weight("a-ord-2", 1000, 1000))
	a := conceptAt(p, 0)
	a["labels"] = append(a["labels"].(arr), obj{"id": "a-ord-2", "form": "ord", "kind": "alternative"})
	_, res := lookupOutcome(t, mustLoad(t, p))
	for _, c := range res.Candidates {
		if c.ConceptID == "a" && (c.Observed != 100 || c.Editorial != 0) {
			t.Fatalf("a = %+v", c)
		}
	}
}

func TestZeroWeightRecordWithoutSources(t *testing.T) {
	p := weightPayload(obj{}, obj{}, obj{"entryID": "a-ord"})
	if _, err := loadBytes(marshal(t, p)); err != nil {
		t.Fatal(err)
	}
}

func TestConfidence(t *testing.T) {
	e := mustInternal(t)
	cases := []struct {
		q     Query
		level ConfidenceLevel
		basis ConfidenceBasis
		gap   int
	}{
		{Query{Term: "ruta", Sender: "passenger", Phrase: "ruta mi er forsinket"}, ConfidenceLow, BasisAmbiguous, 0},
		{Query{Term: "spor", Sender: "passenger", Contexts: []string{"mode-rail"}}, ConfidenceMedium, BasisSoleReferent, 0},
		{Query{Term: "rute", Sender: "passenger", Phrase: "rute 31 er innstilt"}, ConfidenceHigh, BasisMarginWithCue, 2},
		{Query{Term: "tognummer", Sender: "planner", Contexts: []string{"mode-rail"}}, ConfidenceMedium, BasisMarginNoCue, 2},
	}
	for _, tc := range cases {
		res, err := e.Lookup(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		c := res.Candidates[0].Confidence
		if c.Level != tc.level || c.Basis != tc.basis || c.RuleMargin != tc.gap {
			t.Errorf("%q: confidence = %+v, want %s %s %d", tc.q.Term, c, tc.level, tc.basis, tc.gap)
		}
		for _, a := range res.Alternatives {
			if a.Confidence.Level != ConfidenceLow || a.Confidence.Basis != BasisAlternative || a.Confidence.RuleMargin >= 0 {
				t.Errorf("%q: alternative %s confidence %+v", tc.q.Term, a.ConceptID, a.Confidence)
			}
		}
	}
}
