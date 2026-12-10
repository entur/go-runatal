package runatal

import (
	"fmt"
	"maps"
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

// scoreOf returns the rule score and the status reason of concept id among the result's meanings.
func scoreOf(t *testing.T, res Result, id string) (int, string) {
	t.Helper()
	for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
		if c.ConceptID == id {
			return c.RuleScore, c.Reasons[0].Value
		}
	}
	t.Fatalf("%s not in the result", id)
	return 0, ""
}

// billettPayload: «billett» is the ticket's own preferred label, and an admitted label that passengers use for the
// ticket check, the ticket machine and the ticket receipt.
func billettPayload(rules string) obj {
	p := withRules(testPayload(), rules)
	p["standards"] = arr{}
	tagged := func(id string) obj { return labelOf(id, "billett", obj{"perspectives": arr{"passenger"}}) }
	p["concepts"] = arr{
		conceptWith("ticket", "billett"),
		conceptWith("ticket-check", "billettkontroll", tagged("tc-billett")),
		conceptWith("ticket-machine", "billettautomat", tagged("tm-billett")),
		conceptWith("ticket-receipt", "kvittering", tagged("tr-billett")),
	}
	return p
}

// TestSenderPoints: under prototype-v2 a primary entry gets the sender points when the query names a sender and another
// concept has an entry tagged for it; other entries, as under prototype-v1, when the sender is in their perspectives.
func TestSenderPoints(t *testing.T) {
	// Passenger: v1 ticket 3, the tagged three 2 + 2 = 4; v2 ticket 3 + 2 = 5. All within one point of the top.
	for rules, want := range map[string]struct {
		order  []string
		margin int
	}{
		"prototype-v1": {[]string{"ticket-check", "ticket-machine", "ticket-receipt", "ticket"}, 0},
		"prototype-v2": {[]string{"ticket", "ticket-check", "ticket-machine", "ticket-receipt"}, 1},
	} {
		e := mustLoad(t, billettPayload(rules))
		res, err := e.Lookup(Query{Term: "billett", Sender: "passenger"})
		if err != nil {
			t.Fatal(err)
		}
		lead := res.Candidates[0]
		if !res.Ambiguous || !slices.Equal(ids(res.Candidates), want.order) || len(res.Alternatives) != 0 ||
			lead.Confidence != (Confidence{ConfidenceLow, BasisAmbiguous, want.margin}) {
			t.Errorf("%s: ambiguous %v, candidates %v, alternatives %v, lead confidence %+v", rules, res.Ambiguous,
				ids(res.Candidates), ids(res.Alternatives), lead.Confidence)
		}
		for _, id := range want.order[1:3] {
			if score, _ := scoreOf(t, res, id); score != 4 {
				t.Errorf("%s: %s scores %d, want 4", rules, id, score)
			}
		}
		// The matched label row keeps the stored status and perspectives: primary, none.
		for _, c := range res.Candidates {
			if c.ConceptID == "ticket" && (c.Labels[0].Status != "primary" || c.Labels[0].Perspectives != nil) {
				t.Errorf("%s: ticket label row %+v", rules, c.Labels[0])
			}
		}
		// The bonus needs a named sender: none, or only a recipient, leaves the ticket at 3 and the tagged ones at 2.
		for _, q := range []Query{{Term: "billett"}, {Term: "billett", Recipient: "passenger"}} {
			res, err := e.Lookup(q)
			if err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]int{"ticket": 3, "ticket-check": 2} {
				if score, _ := scoreOf(t, res, id); score != want {
					t.Errorf("%s %+v: %s scores %d, want %d", rules, q, id, score, want)
				}
			}
		}
		// A sender outside the perspectives: no entry is tagged for it, so the ticket stays at 3 under both; the tagged
		// ones score 2.
		res, err = e.Lookup(Query{Term: "billett", Sender: "developer"})
		if err != nil {
			t.Fatal(err)
		}
		if score, _ := scoreOf(t, res, "ticket"); score != 3 {
			t.Errorf("%s developer: ticket scores %d, want 3", rules, score)
		}
		if score, _ := scoreOf(t, res, "ticket-check"); score != 2 {
			t.Errorf("%s developer: ticket-check scores %d, want 2", rules, score)
		}
	}
	// A derived standard entry follows standardVocabulary under both: quay's derived «Quay» is standard 2, plus 2 for
	// the developer (standardVocabulary) and nothing for the passenger.
	for _, rules := range []string{"prototype-v1", "prototype-v2"} {
		e := mustLoad(t, withRules(testPayload(), rules))
		for sender, want := range map[string]int{"developer": 4, "passenger": 2} {
			res, err := e.Lookup(Query{Term: "Quay", Sender: sender})
			if err != nil {
				t.Fatal(err)
			}
			if score, status := scoreOf(t, res, "quay"); score != want || status != "standard" {
				t.Errorf("%s %s: quay scores %d (%s), want %d", rules, sender, score, status, want)
			}
		}
	}
}

// TestPrimarySenderPoints: under prototype-v2 a primary entry gets the sender points only when an entry of another
// concept is tagged for the sender. Under prototype-v1 it never does. Words are synthetic; no weights and no cues.
func TestPrimarySenderPoints(t *testing.T) {
	passenger := func(id string) obj { return labelOf(id, "billett", obj{"perspectives": arr{"passenger"}}) }
	developer := func(id string) obj { return labelOf(id, "billett", obj{"perspectives": arr{"developer"}}) }
	plain := func(id string) obj { return labelOf(id, "billett", obj{}) }
	build := func(rules string, cs ...any) obj {
		p := withRules(testPayload(), rules)
		p["standards"] = arr{}
		p["concepts"] = cs
		return p
	}
	type result struct {
		scores    map[string]int
		ambiguous bool
		level     ConfidenceLevel
		basis     ConfidenceBasis
	}
	cases := []struct {
		name     string
		concepts []any
		v1, v2   result
	}{
		// Own concept primary 3 and three tagged rivals 2+2: the own concept leads with the bonus under v2.
		{"three tagged rivals", []any{
			conceptWith("t", "billett"),
			conceptWith("r1", "x-r1", passenger("r1-b")),
			conceptWith("r2", "x-r2", passenger("r2-b")),
			conceptWith("r3", "x-r3", passenger("r3-b")),
		},
			result{map[string]int{"t": 3, "r1": 4, "r2": 4, "r3": 4}, true, ConfidenceLow, BasisAmbiguous},
			result{map[string]int{"t": 5, "r1": 4, "r2": 4, "r3": 4}, true, ConfidenceLow, BasisAmbiguous}},
		// Four untagged admitted rivals: nothing is tagged, so no bonus: 3 against 2, ambiguous, under both.
		{"untagged rivals", []any{
			conceptWith("t", "billett"),
			conceptWith("r1", "x-r1", plain("r1-b")),
			conceptWith("r2", "x-r2", plain("r2-b")),
			conceptWith("r3", "x-r3", plain("r3-b")),
			conceptWith("r4", "x-r4", plain("r4-b")),
		},
			result{map[string]int{"t": 3, "r1": 2, "r2": 2, "r3": 2, "r4": 2}, true, ConfidenceLow, BasisAmbiguous},
			result{map[string]int{"t": 3, "r1": 2, "r2": 2, "r3": 2, "r4": 2}, true, ConfidenceLow, BasisAmbiguous}},
		// A sole referent has no other concept: 3, sole-referent, medium.
		{"sole referent", []any{conceptWith("t", "billett")},
			result{map[string]int{"t": 3}, false, ConfidenceMedium, BasisSoleReferent},
			result{map[string]int{"t": 3}, false, ConfidenceMedium, BasisSoleReferent}},
		// Two concepts primary for the form and a third tagged: under v2 both primaries get the bonus.
		{"two primaries", []any{
			conceptWith("t1", "billett"),
			conceptWith("t2", "billett"),
			conceptWith("r1", "x-r1", passenger("r1-b")),
		},
			result{map[string]int{"t1": 3, "t2": 3, "r1": 4}, true, ConfidenceLow, BasisAmbiguous},
			result{map[string]int{"t1": 5, "t2": 5, "r1": 4}, true, ConfidenceLow, BasisAmbiguous}},
		// The only tagged entry is the primary concept's own: no bonus on its primary entry; the tagged entry (4) is the
		// concept's best entry. The untagged rival stays at 2.
		{"own tagged entry", []any{
			conceptWith("t", "billett", passenger("t-b")),
			conceptWith("r1", "x-r1", plain("r1-b")),
		},
			result{map[string]int{"t": 4, "r1": 2}, false, ConfidenceMedium, BasisMarginNoCue},
			result{map[string]int{"t": 4, "r1": 2}, false, ConfidenceMedium, BasisMarginNoCue}},
		// A rival tagged for another sender than the query's: no bonus.
		{"other sender", []any{
			conceptWith("t", "billett"),
			conceptWith("r1", "x-r1", developer("r1-b")),
		},
			result{map[string]int{"t": 3, "r1": 2}, true, ConfidenceLow, BasisAmbiguous},
			result{map[string]int{"t": 3, "r1": 2}, true, ConfidenceLow, BasisAmbiguous}},
	}
	for _, tc := range cases {
		for rules, want := range map[string]result{"prototype-v1": tc.v1, "prototype-v2": tc.v2} {
			res, err := mustLoad(t, build(rules, tc.concepts...)).Lookup(Query{Term: "billett", Sender: "passenger"})
			if err != nil {
				t.Fatal(err)
			}
			for id, score := range want.scores {
				if got, _ := scoreOf(t, res, id); got != score {
					t.Errorf("%s %s: %s scores %d, want %d", tc.name, rules, id, got, score)
				}
			}
			c := res.Candidates[0].Confidence
			if res.Ambiguous != want.ambiguous || c.Level != want.level || c.Basis != want.basis {
				t.Errorf("%s %s: ambiguous %v, confidence %+v, want ambiguous %v %s %s", tc.name, rules, res.Ambiguous, c,
					want.ambiguous, want.level, want.basis)
			}
		}
	}
}

// TestStatusPoints: the base score of each effective status, a deprecated entry behind two admitted ones, and a
// perspective-scoped preferred label.
func TestStatusPoints(t *testing.T) {
	statuses := func(rules string) obj {
		p := withRules(testPayload(), rules)
		p["standards"] = arr{documented("std-ord", "NeTEx", "ord")}
		standard := conceptWith("st", "standardord")
		standard["anchors"] = arr{obj{"standardID": "std-ord", "kind": "exact"}}
		p["concepts"] = arr{
			conceptWith("pf", "ord"),
			conceptWith("pd", "x-pd", labelOf("pd-ord", "ord", obj{"status": "preferred"})),
			conceptWith("ad", "x-ad", labelOf("ad-ord", "ord", obj{})),
			standard,
			conceptWith("hd", "x-hd", obj{"id": "hd-ord", "form": "ord", "kind": "hidden"}),
			conceptWith("dp", "x-dp", labelOf("dp-ord", "ord", obj{"status": "deprecated"})),
		}
		return p
	}
	for rules, deprecated := range map[string]int{"prototype-v1": 2, "prototype-v2": 1} {
		res, err := mustLoadMinor1(t, statuses(rules)).Lookup(Query{Term: "ord"})
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]struct {
			score  int
			status string
		}{"pf": {3, "primary"}, "pd": {3, "preferred"}, "ad": {2, "admitted"}, "st": {2, "standard"}, "hd": {2, "hidden"},
			"dp": {deprecated, "deprecated"}} {
			if score, status := scoreOf(t, res, id); score != want.score || status != want.status {
				t.Errorf("%s: %s scores %d (%s), want %d (%s)", rules, id, score, status, want.score, want.status)
			}
		}

		// Two admitted and one deprecated, status points alone (weightPayload's c, no query context): 2, 2 and
		// 2 (v1) or 1 (v2), all shortlisted; c's margin is 0 or -1.
		res, err = mustLoad(t, withRules(weightPayload(obj{}, obj{}), rules)).Lookup(Query{Term: "ord"})
		if err != nil {
			t.Fatal(err)
		}
		c := res.Candidates[len(res.Candidates)-1]
		if !res.Ambiguous || !slices.Equal(ids(res.Candidates), []string{"a", "b", "c"}) || c.RuleScore != deprecated ||
			c.Confidence.RuleMargin != deprecated-2 {
			t.Errorf("%s: candidates %v, c %d margin %d", rules, ids(res.Candidates), c.RuleScore, c.Confidence.RuleMargin)
		}
		// A deprecated-only hit still recommends the meaning's preferred label.
		p := withRules(weightPayload(obj{}, obj{}), rules)
		p["concepts"] = concepts(p)[2:]
		res, err = mustLoad(t, p).Lookup(Query{Term: "ord"})
		if err != nil || len(res.Candidates) != 1 || res.Candidates[0].PreferredLabel != "c-navn" || res.Candidates[0].RuleScore != deprecated {
			t.Errorf("%s: deprecated-only hit %v, %+v", rules, err, res.Candidates)
		}
	}

	// A preferred label scoped to the passenger (a) against an admitted rival (b): the passenger gets 3 + 2 = 5 under
	// both; another sender gets admitted 2; with no sender (only a recipient) v1 scores preferred 3, v2 admitted 2.
	// An unscoped preferred label scores 3 in all three cases.
	scoped := obj{"status": "preferred", "perspectives": arr{"passenger"}}
	queries := map[string]Query{
		"passenger": {Term: "ord", Sender: "passenger"},
		"developer": {Term: "ord", Sender: "developer"},
		"absent":    {Term: "ord", Recipient: "passenger"},
	}
	for rules, want := range map[string]map[string]struct {
		score  int
		status string
	}{
		"prototype-v1": {"passenger": {5, "preferred"}, "developer": {2, "admitted"}, "absent": {3, "preferred"}},
		"prototype-v2": {"passenger": {5, "preferred"}, "developer": {2, "admitted"}, "absent": {2, "admitted"}},
	} {
		e := mustLoad(t, withRules(weightPayload(maps.Clone(scoped), obj{}), rules))
		unscoped := mustLoad(t, withRules(weightPayload(obj{"status": "preferred"}, obj{}), rules))
		for name, q := range queries {
			res, err := e.Lookup(q)
			if err != nil {
				t.Fatal(err)
			}
			if score, status := scoreOf(t, res, "a"); score != want[name].score || status != want[name].status {
				t.Errorf("%s %s: scoped preferred scores %d (%s), want %+v", rules, name, score, status, want[name])
			}
			for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
				if c.ConceptID == "a" && c.Labels[0].Status != "preferred" {
					t.Errorf("%s %s: label row status %q, want the stored preferred", rules, name, c.Labels[0].Status)
				}
			}
			res, err = unscoped.Lookup(q)
			if err != nil {
				t.Fatal(err)
			}
			if score, status := scoreOf(t, res, "a"); score != 3 || status != "preferred" {
				t.Errorf("%s %s: unscoped preferred scores %d (%s), want 3", rules, name, score, status)
			}
		}
	}
}

// TestSoleReferentConfidence: the only referent is low under prototype-v2 when its surviving entry has a
// context-mismatch reason, whatever the score, and medium otherwise; always sole-referent with margin 0.
func TestSoleReferentConfidence(t *testing.T) {
	payload := func(rules string, untagged bool) obj {
		p := withRules(testPayload(), rules)
		p["standards"] = arr{}
		labels := arr{labelOf("o-ord", "ord", obj{"contexts": arr{"mode-rail"},
			"examples": arr{obj{"id": "o-ord-x1", "text": "ord 7 stor port"}}})}
		if untagged {
			labels = append(labels, labelOf("o-ord-2", "ord", obj{}))
		}
		p["concepts"] = arr{conceptWith("o", "ordet", labels...)}
		return p
	}
	const phrase = "ord 42 stor port" // number shape 2 + stor and port 2 = example cue 4
	cases := []struct {
		name     string
		untagged bool
		q        Query
		score    int
		v1, v2   ConfidenceLevel
	}{
		{"mismatch at 0", false, Query{Term: "ord", Contexts: []string{"mode-bus"}}, 0, ConfidenceMedium, ConfidenceLow},
		{"mismatch at 4", false, Query{Term: "ord", Phrase: phrase, Contexts: []string{"mode-bus"}}, 4, ConfidenceMedium, ConfidenceLow},
		{"no context", false, Query{Term: "ord"}, 2, ConfidenceMedium, ConfidenceMedium},
		{"match and cue at 8", false, Query{Term: "ord", Phrase: phrase, Contexts: []string{"mode-rail"}}, 8, ConfidenceMedium, ConfidenceMedium},
		// The mismatching entry (0) loses to the untagged one (2), so its mismatch does not count.
		{"mismatch on a discarded entry", true, Query{Term: "ord", Contexts: []string{"mode-bus"}}, 2, ConfidenceMedium, ConfidenceMedium},
	}
	for _, rules := range []string{"prototype-v1", "prototype-v2"} {
		for _, tc := range cases {
			res, err := mustLoad(t, payload(rules, tc.untagged)).Lookup(tc.q)
			if err != nil {
				t.Fatal(err)
			}
			level := tc.v1
			if rules == "prototype-v2" {
				level = tc.v2
			}
			c := res.Candidates[0]
			if len(res.Candidates) != 1 || res.Ambiguous || c.RuleScore != tc.score || c.Confidence != (Confidence{level, BasisSoleReferent, 0}) {
				t.Errorf("%s %s: score %d, confidence %+v; want %d, %s", rules, tc.name, c.RuleScore, c.Confidence, tc.score, level)
			}
		}
	}
}

// TestRuleTie: at an integer gap of 0 prototype-v2 gives the shortlist prototype-v1 gives (TestWeightBoundaries),
// ambiguous and low with margin 0; weights order the tied meanings, and concept ID orders them when rankMillis ties
// too.
func TestRuleTie(t *testing.T) {
	for _, tc := range []struct {
		weights []obj
		order   []string
	}{
		{nil, []string{"a", "b"}},
		{[]obj{weight("b-ord", 0, 1000)}, []string{"b", "a"}},
	} {
		_, res := lookupOutcome(t, mustLoad(t, withRules(weightPayload(obj{}, obj{}, tc.weights...), "prototype-v2")))
		if !res.Ambiguous || !slices.Equal(ids(res.Candidates), tc.order) || !slices.Equal(ids(res.Alternatives), []string{"c"}) ||
			res.Candidates[0].Confidence != (Confidence{ConfidenceLow, BasisAmbiguous, 0}) {
			t.Errorf("%v: ambiguous %v, candidates %v, alternatives %v, %+v", tc.weights, res.Ambiguous,
				ids(res.Candidates), ids(res.Alternatives), res.Candidates[0].Confidence)
		}
	}
}

// TestCompoundHeadRanking: the head of togrute is rute, an admitted label of linje (mode-bus) and of tur (mode-rail),
// ranked with the original query; every meaning is low with basis compound-head and its ordinary margin. Without a
// context both score 2: ambiguous, margins 0. With mode-bus linje scores 2 + 2 = 4 and tur 2 - 2 = 0: margins +4 and -4.
func TestCompoundHeadRanking(t *testing.T) {
	p := withRules(testPayload(), "prototype-v2")
	p["concepts"] = append(concepts(p), conceptWith("tog", "tog"),
		conceptWith("linje", "linje", labelOf("linje-rute", "rute", obj{"contexts": arr{"mode-bus"}})),
		conceptWith("tur", "tur", labelOf("tur-rute", "rute", obj{"contexts": arr{"mode-rail"}})))
	e := mustLoad(t, p)
	type meaning struct {
		id, text string
		score    int
		margin   int
	}
	for _, tc := range []struct {
		contexts                 []string
		ambiguous                bool
		candidates, alternatives []meaning
	}{
		{nil, true, []meaning{{"linje", "Linje (rute)", 2, 0}, {"tur", "Tur (rute)", 2, 0}}, nil},
		{[]string{"mode-bus"}, false, []meaning{{"linje", "Linje (rute)", 4, 4}}, []meaning{{"tur", "Tur (rute)", 0, -4}}},
	} {
		res, err := e.Lookup(Query{Term: "togrute", Contexts: tc.contexts})
		if err != nil {
			t.Fatal(err)
		}
		if res.Missing || res.NormalizedTerm != "togrute" || res.MatchedForm != "rute" || res.Ambiguous != tc.ambiguous {
			t.Errorf("%v: %+v", tc.contexts, res)
		}
		check := func(list string, got []Candidate, want []meaning) {
			if len(got) != len(want) {
				t.Fatalf("%v %s: %v, want %v", tc.contexts, list, ids(got), want)
			}
			for i, w := range want {
				c := got[i]
				if c.ConceptID != w.id || c.Text != w.text || c.RuleScore != w.score ||
					c.Confidence != (Confidence{ConfidenceLow, BasisCompoundHead, w.margin}) || !slices.Equal(sourceIDs(c), []string{"src-a"}) {
					t.Errorf("%v %s %d: %s %q score %d %+v sources %v; want %+v", tc.contexts, list, i, c.ConceptID, c.Text,
						c.RuleScore, c.Confidence, sourceIDs(c), w)
				}
			}
		}
		check("candidates", res.Candidates, tc.candidates)
		check("alternatives", res.Alternatives, tc.alternatives)
	}
}
