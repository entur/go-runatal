package runatal

import (
	"reflect"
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
		r.StandardPointers[0].Sources[0].Title = "x"
		r.StandardPointers[0] = StandardPointer{}
	}

	// Label rows, their ID lists (the derived rows' shared one among them), relations and detail sources. "rute"
	// matches line and service-journey, whose rows include derived ones.
	rute := Query{Term: "rute"}
	want, err := e.Lookup(rute)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r, err := e.Lookup(rute)
		if err != nil {
			t.Fatal(err)
		}
		if string(marshal(t, r)) != string(marshal(t, want)) {
			t.Fatalf("a mutation of an earlier result changed this one:\n got %s\nwant %s", marshal(t, r), marshal(t, want))
		}
		for i := range r.Candidates {
			c := &r.Candidates[i]
			for j := range c.Labels {
				l := &c.Labels[j]
				l.Form = "x"
				for k := range l.Perspectives {
					l.Perspectives[k] = "x"
				}
				for k := range l.Contexts {
					l.Contexts[k] = "x"
				}
			}
			for j := range c.Related {
				c.Related[j].Term = "x"
			}
			for j := range c.DetailSources {
				c.DetailSources[j].Title = "x"
			}
		}
	}
	var rows []Label
	for _, c := range want.Candidates {
		rows = append(rows, c.Labels...)
	}
	if c := want.Candidates[0]; len(c.Related) == 0 || len(c.DetailSources) == 0 ||
		!slices.ContainsFunc(rows, func(l Label) bool { return l.Type == LabelStandardName && len(l.Perspectives) > 0 }) ||
		!slices.ContainsFunc(rows, func(l Label) bool { return len(l.Contexts) > 0 }) {
		t.Fatalf("result %+v: want a derived row with perspectives, a row with contexts, relations and detail sources", want)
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

// TestLabelRows checks the written forms of two meanings of the internal fixture, derived by hand from A.5 and
// internalFixture. dated-service-journey's entries are datert avgang (primary, nb), tognummer (admitted, nb), DSJ
// (admitted, abbreviationOf DatedServiceJourney) and the names derived from std-dsj: DatedServiceJourney and the
// English dated service journey, both said by the standard vocabulary perspective developer. The matched DSJ comes
// first. quay's hidden NSR:Quay is listed only when it is matched, and then only with its marker, form and status;
// quay's English name "quay" has the normalised form of its standard name, so no entry derives from it.
func TestLabelRows(t *testing.T) {
	e := mustInternal(t)
	dev := []string{"developer"}
	cases := []struct {
		q       Query
		concept string
		want    []Label
	}{
		{Query{Term: "DSJ", Sender: "entur-internal"}, "dated-service-journey", []Label{
			{Matched: true, Form: "DSJ", Status: "admitted", Type: LabelAbbreviation, AbbreviationOf: "DatedServiceJourney",
				Perspectives: []string{"developer", "entur-internal"}},
			{Form: "datert avgang", Language: "nb", Status: "primary"},
			{Form: "tognummer", Language: "nb", Status: "admitted"},
			{Form: "DatedServiceJourney", Status: "standard", Type: LabelStandardName, Perspectives: dev},
			{Form: "dated service journey", Language: "en", Status: "standard", Type: LabelTranslation, Perspectives: dev},
		}},
		{Query{Term: "NSR:Quay"}, "quay", []Label{
			{Matched: true, Form: "NSR:Quay", Status: "hidden"},
			{Form: "plattform", Language: "nb", Status: "primary"},
			{Form: "platform", Language: "en", Status: "primary"},
			{Form: "kai", Language: "nb", Status: "preferred", Perspectives: []string{"passenger"}, Contexts: []string{"mode-water"}},
			{Form: "spor", Language: "nb", Status: "preferred", Perspectives: []string{"passenger", "customer-service"},
				Contexts: []string{"mode-rail"}, Example: "toget går fra spor 3"},
			{Form: "Quay", Status: "standard", Type: LabelStandardName, Perspectives: dev},
		}},
	}
	for _, tc := range cases {
		c := candidateFor(t, e, tc.q, tc.concept)
		if !reflect.DeepEqual(c.Labels, tc.want) {
			t.Errorf("%s: labels\n got %+v\nwant %+v", tc.q.Term, c.Labels, tc.want)
		}
	}
}

// TestLabelRowSelection: the selected entry is the matched row, also when another entry of the concept has the
// same normalised form; the matched row shows the example that gave the cue, other rows their first example; a row
// shows the stored status, not the one a sender downgraded. quay gets STOPP (deprecated) with two examples beside
// its admitted stopp.
func TestLabelRowSelection(t *testing.T) {
	p := testPayload()
	quay := conceptAt(p, 0)
	quay["labels"] = append(quay["labels"].(arr), obj{"id": "quay-stopp-2", "form": "STOPP", "language": "nb",
		"kind": "alternative", "status": "deprecated", "examples": arr{
			obj{"id": "x-alpha", "text": "stopp alpha"}, obj{"id": "x-beta", "text": "stopp beta gamma"}}})
	e := mustLoad(t, p)
	spor := Label{Form: "spor", Language: "nb", Status: "preferred", Perspectives: []string{"passenger"},
		Contexts: []string{"mode-rail"}, Example: "toget går fra spor 3"}
	stopp := Label{Form: "stopp", Language: "nb", Status: "admitted"}
	upper := Label{Form: "STOPP", Language: "nb", Status: "deprecated", Example: "stopp alpha"}
	plattform := Label{Form: "plattform", Language: "nb", Status: "primary"}
	derived := Label{Form: "Quay", Status: "standard", Type: LabelStandardName, Perspectives: []string{"developer"}}
	matched := func(l Label) Label { l.Matched = true; return l }
	cue := matched(upper)
	cue.Example = "stopp beta gamma"
	cases := []struct {
		q    Query
		want []Label
	}{
		// beta overlaps the second example: deprecated 2 + cue 1 beats stopp's 2.
		{Query{Term: "stopp", Phrase: "beta"}, []Label{cue, plattform, spor, stopp, derived}},
		// A tie (2 and 2): the first entry wins; STOPP shows its first example.
		{Query{Term: "STOPP"}, []Label{matched(stopp), plattform, spor, upper, derived}},
		// No cue (the phrase has no number): the first example. The developer is not in spor's perspectives, so spor
		// scores as admitted, and its row keeps the stored preferred.
		{Query{Term: "spor", Sender: "developer"}, []Label{matched(spor), plattform, stopp, upper, derived}},
	}
	for _, tc := range cases {
		c := candidateFor(t, e, tc.q, "quay")
		if !reflect.DeepEqual(c.Labels, tc.want) {
			t.Errorf("%+v: labels\n got %+v\nwant %+v", tc.q, c.Labels, tc.want)
		}
	}
	if c := candidateFor(t, e, Query{Term: "spor", Sender: "developer"}, "quay"); c.Reasons[0] != status("admitted", 2) {
		t.Errorf("reasons %v: want spor scored as admitted", c.Reasons)
	}
}

// TestRelated: a meaning lists its concept's sourced relations, one hop, in array order, with the target's Bokmål
// preferred label, else its first. Derived by hand from internalFixture: line's relation names a later concept;
// service-journey and dated-service-journey name each other; replacement-journey has both kinds to one target;
// quay's relation has no sources, so it loads and is not shown.
func TestRelated(t *testing.T) {
	e := mustInternal(t)
	sj := func(kind string) Related { return Related{Kind: kind, ConceptID: "service-journey", Term: "avgang"} }
	cases := []struct {
		q       Query
		concept string
		want    []Related
	}{
		{Query{Term: "linje"}, "line", []Related{sj("related")}},
		{Query{Term: "avgang"}, "service-journey", []Related{{Kind: "related", ConceptID: "dated-service-journey", Term: "datert avgang"}}},
		{Query{Term: "datert avgang"}, "dated-service-journey", []Related{sj("broader")}},
		{Query{Term: "erstatningsavgang"}, "replacement-journey", []Related{sj("broader"), sj("related")}},
		{Query{Term: "plattform"}, "quay", []Related{}},
	}
	for _, tc := range cases {
		if c := candidateFor(t, e, tc.q, tc.concept); !slices.Equal(c.Related, tc.want) || c.Related == nil {
			t.Errorf("%s: related %+v, want %+v", tc.q.Term, c.Related, tc.want)
		}
	}
	// A target without a Bokmål preferred label is named by its first one.
	p := testPayload()
	p["concepts"] = append(concepts(p), obj{"id": "ferry", "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
		"preferredLabels": arr{obj{"id": "ferry-en", "form": "ferry", "language": "en"}, obj{"id": "ferry-nn", "form": "ferje", "language": "nn"}}})
	conceptAt(p, 0)["relations"] = arr{obj{"kind": "related", "targetID": "ferry", "sourceIDs": arr{"src-b"}}}
	if c := candidateFor(t, mustLoad(t, p), Query{Term: "plattform"}, "quay"); !slices.Equal(c.Related,
		[]Related{{Kind: "related", ConceptID: "ferry", Term: "ferry"}}) {
		t.Errorf("related %+v", c.Related)
	}
}

// TestHiddenFormNotShown covers doc/contract.adoc, "Rendering" and "Result": a hidden label keeps matching under both
// rules profiles, but prototype-v2 never shows the hidden entry as the gloss or as a label row. Expectations are
// derived by hand from the payload below. quay (testPayload) has the preferred label plattform, the standard name
// Quay and the labels spor (preferred for the passenger in mode-rail), stopp and the hidden misspelling plattfrom,
// which has a source of its own. halt is a standardTerm concept: its head is the standard name Halt, which is also
// its preferred form, and its preferred Bokmål label holdeplass is the translation.
func TestHiddenFormNotShown(t *testing.T) {
	payload := func(rules string, extra ...any) obj {
		p := withRules(testPayload(), rules)
		p["sources"] = append(p["sources"].(arr), obj{"id": "src-hidden", "title": "Source H", "audience": "internal", "classification": "internal"})
		quay := conceptAt(p, 0)
		quay["labels"] = append(quay["labels"].(arr), extra...)
		p["standards"] = append(p["standards"].(arr), obj{"id": "std-halt", "iri": "https://netex-cen.eu/ontology#Halt",
			"standard": "NeTEx", "name": "Halt", "english": "halt", "sourceIDs": arr{"src-a"}})
		halt := conceptWith("halt", "holdeplass", obj{"id": "halt-holdplass", "form": "holdplass", "language": "nb", "kind": "hidden"})
		halt["renderingMode"] = "standardTerm"
		halt["anchors"] = arr{obj{"standardID": "std-halt", "kind": "exact"}}
		p["concepts"] = append(concepts(p), halt)
		return p
	}
	misspelling := obj{"id": "quay-plattfrom", "form": "plattfrom", "language": "nb", "kind": "hidden", "sourceIDs": arr{"src-hidden"}}
	e1 := mustLoad(t, payload("prototype-v1", misspelling))
	e2 := mustLoad(t, payload("prototype-v2", misspelling))
	// Label rows of quay: v1 lists the hidden matched entry first, v2 lists no hidden entry, so it has no matched row.
	spor := Label{Form: "spor", Language: "nb", Status: "preferred", Perspectives: []string{"passenger"},
		Contexts: []string{"mode-rail"}, Example: "toget går fra spor 3"}
	v2Rows := []Label{
		{Form: "plattform", Language: "nb", Status: "primary"},
		spor,
		{Form: "stopp", Language: "nb", Status: "admitted"},
		{Form: "Quay", Status: "standard", Type: LabelStandardName, Perspectives: []string{"developer"}},
	}
	v1Rows := slices.Concat([]Label{{Matched: true, Form: "plattfrom", Language: "nb", Status: "hidden"}}, v2Rows)
	cases := []struct {
		q, sender, concept string
		v1, v2             string
		rows               bool // also check quay's label rows
	}{
		// Preferred-term branch: the head is plattform; v1 glosses the hidden form, v2 does not.
		{"plattfrom", "passenger", "quay", "Plattform (plattfrom)", "Plattform", true},
		// Standard-term branch: the head is Quay. v1 glosses the hidden form; v2 skips it, and the next choice is the
		// preferred form plattform, which is also the translation.
		{"plattfrom", "developer", "quay", "Quay (plattfrom)", "Quay (plattform)", false},
		// The preferred form is the head, so v2 has no gloss and the translation fills it.
		{"holdplass", "developer", "halt", "Halt (holdplass)", "Halt (holdeplass)", false},
	}
	find := func(res Result, concept string) Candidate {
		i := slices.IndexFunc(res.Candidates, func(c Candidate) bool { return c.ConceptID == concept })
		if i < 0 {
			t.Fatalf("no candidate %q in %+v", concept, res)
		}
		return res.Candidates[i]
	}
	for _, tc := range cases {
		q := Query{Term: tc.q, Sender: tc.sender}
		res1, err1 := e1.Lookup(q)
		res2, err2 := e2.Lookup(q)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		c1, c2 := find(res1, tc.concept), find(res2, tc.concept)
		if c1.Text != tc.v1 || c2.Text != tc.v2 {
			t.Errorf("%+v: text v1 %q, v2 %q; want %q, %q", q, c1.Text, c2.Text, tc.v1, tc.v2)
		}
		// The match is still reported: the matched form, the hidden status reason and the matched entry's own source.
		if res2.MatchedForm != tc.q || !slices.Contains(c2.Reasons, Reason{Code: ReasonStatus, Value: "hidden", Points: 2}) {
			t.Errorf("%+v: matched form %q, reasons %+v", q, res2.MatchedForm, c2.Reasons)
		}
		if tc.concept == "quay" && (!slices.Contains(sourceIDs(c1), "src-hidden") || !slices.Equal(sourceIDs(c1), sourceIDs(c2))) {
			t.Errorf("%+v: sources v1 %v, v2 %v; want the same, with src-hidden", q, sourceIDs(c1), sourceIDs(c2))
		}
		if tc.rows && (!reflect.DeepEqual(c1.Labels, v1Rows) || !reflect.DeepEqual(c2.Labels, v2Rows)) {
			t.Errorf("%+v: labels\n v1 %+v\n v2 %+v\nwant\n v1 %+v\n v2 %+v", q, c1.Labels, c2.Labels, v1Rows, v2Rows)
		}
	}

	// The hidden entry is not shown, not its spelling: a form published independently with the same spelling is. A
	// hidden plattform in mode-rail scores 2 + 2 (context match) against the preferred label's 3, so it wins; the
	// preferred label plattform is still the head and its row is still listed, but unmatched.
	same := obj{"id": "quay-plattform-hidden", "form": "plattform", "language": "nb", "kind": "hidden", "contexts": arr{"mode-rail"}}
	e := mustLoad(t, payload("prototype-v2", same))
	c := candidateFor(t, e, Query{Term: "plattform", Contexts: []string{"mode-rail"}}, "quay")
	if !slices.Contains(c.Reasons, Reason{Code: ReasonStatus, Value: "hidden", Points: 2}) || c.Text != "Plattform" ||
		!reflect.DeepEqual(c.Labels, v2Rows) {
		t.Errorf("same spelling: text %q, reasons %+v, labels %+v", c.Text, c.Reasons, c.Labels)
	}

	// A hidden label that a curator marked preferred for the passenger is still the preferred form, and a visible
	// given form is still the gloss when it is another word.
	skilt := obj{"id": "quay-skilt", "form": "stoppskilt", "language": "nb", "kind": "hidden", "status": "preferred",
		"perspectives": arr{"passenger"}}
	for _, rules := range []string{"prototype-v1", "prototype-v2"} {
		e := mustLoad(t, payload(rules, skilt))
		for term, want := range map[string]string{"plattform": "Stoppskilt (plattform)", "stoppskilt": "Stoppskilt"} {
			c := candidateFor(t, e, Query{Term: term, Sender: "passenger"}, "quay")
			if c.Text != want || c.PreferredLabel != "stoppskilt" {
				t.Errorf("%s %q: text %q, preferred label %q; want %q, stoppskilt", rules, term, c.Text, c.PreferredLabel, want)
			}
		}
	}
}
