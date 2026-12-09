package mcptool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/entur/go-mcpkit/mcpkittest/packagetest"
	"github.com/entur/go-mcpkit/mcpkittest/trust"
	"github.com/entur/go-mcpkit/output"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
)

// poisoned is a result whose every snapshot string carries the trust canaries.
func poisoned() runatal.Result {
	src := runatal.Source{ID: trust.Poison("source-id"), Title: trust.Poison("title"), URI: trust.Poison("uri"),
		Audience: trust.Poison("audience"), Classification: trust.InvalidUTF8()}
	c := runatal.Candidate{
		ConceptID: trust.Poison("concept"), PreferredLabel: trust.Poison("label"), Text: trust.Poison("text"),
		StandardName: trust.Poison("standard"), Definition: trust.Poison("definition"), Scope: trust.Poison("scope") + trust.InvalidUTF8(),
		Standard: &runatal.Standard{Scheme: trust.Poison("scheme"), Name: trust.Poison("name"), IRI: trust.Poison("iri"),
			Documentation: trust.Poison("documentation")},
		Reasons:    []runatal.Reason{{Code: runatal.ReasonCode(trust.Unsafe), Value: trust.Poison("value"), Points: 1}},
		Confidence: runatal.Confidence{Level: runatal.ConfidenceLevel(trust.JSONBreakout), Basis: runatal.ConfidenceBasis(trust.Unsafe)},
		Sources:    []runatal.Source{src, src},
		Labels: []runatal.Label{{Matched: true, Form: trust.Poison("form"), Language: trust.Poison("language"),
			Status: trust.Poison("status"), Type: runatal.LabelType(trust.Unsafe), AbbreviationOf: trust.Poison("abbreviation"),
			Perspectives: []string{trust.Poison("perspective")}, Contexts: []string{trust.Poison("context")},
			Example: trust.Poison("example")}},
		Related:       []runatal.Related{{Kind: trust.Poison("kind"), ConceptID: trust.Poison("related"), Term: trust.Poison("term")}},
		DetailSources: []runatal.Source{src},
	}
	return runatal.Result{
		NormalizedTerm: trust.Poison("term"), MatchedForm: trust.Poison("form"),
		Candidates: []runatal.Candidate{c}, Alternatives: []runatal.Candidate{c},
		StandardPointers: []runatal.StandardPointer{{Standard: *c.Standard, Sources: c.Sources}},
		Snapshot:         runatal.Metadata{Edition: runatal.EditionInternal, Sequence: 1},
	}
}

// TestProjectTrust runs the trust corpus through the projector: every string is neutralised and within its field
// budget, IDs and links that cannot be shown exactly are dropped rather than rewritten, readable instruction text
// survives as data where the field is large enough, and nothing forges a root field of the envelope.
func TestProjectTrust(t *testing.T) {
	out, err := project(poisoned())
	if err != nil {
		t.Fatal(err)
	}
	trust.AssertPayloadNeutralized(t, "payload", out)
	m := out.Candidates[0]
	for field, budget := range map[string]struct {
		v   string
		max int
	}{
		"normalized_term": {out.NormalizedTerm, termBytes}, "matched_form": {out.MatchedForm, termBytes},
		"text": {m.Text, termBytes}, "preferred_label": {*m.PreferredLabel, termBytes}, "standard_name": {m.StandardName, termBytes},
		"definition": {m.Definition, definitionBytes}, "scope": {m.Scope, scopeBytes},
		"confidence.level": {m.Confidence.Level, codeBytes}, "confidence.basis": {m.Confidence.Basis, codeBytes},
		"reason.code": {m.Reasons[0].Code, codeBytes}, "reason.value": {m.Reasons[0].Value, valueBytes},
		"source.title": {m.Sources[0].Title, titleBytes}, "source.audience": {m.Sources[0].Audience, codeBytes},
		"source.classification": {m.Sources[0].Classification, codeBytes},
		"standard.scheme":       {m.Standard.Scheme, termBytes}, "standard.name": {m.Standard.Name, termBytes},
		"pointer.standard.name": {out.StandardPointers[0].Standard.Name, termBytes},
		"pointer.source.title":  {out.StandardPointers[0].Sources[0].Title, titleBytes},
		"label.form":            {m.Labels[0].Form, rowTextBytes}, "label.language": {m.Labels[0].Language, languageBytes},
		"label.status": {m.Labels[0].Status, codeBytes}, "label.type": {m.Labels[0].Type, codeBytes},
		"label.abbreviation_of": {m.Labels[0].AbbreviationOf, rowTextBytes}, "label.example": {m.Labels[0].Example, rowTextBytes},
		"related.kind": {m.Related[0].Kind, codeBytes}, "related.term": {m.Related[0].Term, rowTextBytes},
		"detail_source.title": {m.DetailSources[0].Title, rowTextBytes},
	} {
		trust.AssertWithinJSONBudget(t, field, budget.v, budget.max+2) // the budget excludes the quotes
		if budget.v == "" {
			t.Errorf("%s is empty", field)
		}
	}
	for field, v := range map[string]string{"concept_id": m.ConceptID, "source.id": m.Sources[0].ID, "source.uri": m.Sources[0].URI,
		"standard.iri": m.Standard.IRI, "standard.documentation": m.Standard.Documentation,
		"pointer.standard.documentation": out.StandardPointers[0].Standard.Documentation,
		"related.concept_id":             m.Related[0].ConceptID, "detail_source.id": m.DetailSources[0].ID} {
		if v != "" {
			t.Errorf("%s = %q, want it dropped", field, v)
		}
	}
	if l := m.Labels[0]; l.Perspectives != nil || l.PerspectivesOmitted != 1 || l.Contexts != nil || l.ContextsOmitted != 1 {
		t.Errorf("label IDs %v (+%d), %v (+%d): want them dropped and counted", l.Perspectives, l.PerspectivesOmitted,
			l.Contexts, l.ContextsOmitted)
	}
	if !strings.Contains(m.Definition, trust.Readable) {
		t.Errorf("definition %q lost the readable canary", m.Definition)
	}
	env, err := output.Wrap(out, output.Policy{MaxEnvelopeBytes: maxEnvelopeBytes, MaxStringBytes: maxStringBytes})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	trust.AssertNoRootSiblings(t, wire, "")

	p, err := Package(fake{meta: meta(runatal.EditionInternal), results: map[string]runatal.Result{"poison": poisoned()}},
		runatal.InternalView, Options{})
	if err != nil {
		t.Fatal(err)
	}
	neutral := func(t testing.TB, res *mcp.CallToolResult) {
		wire, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		trust.AssertNoRootSiblings(t, wire, packagetest.EventID)
		var env struct {
			UntrustedData any `json:"untrusted_data"`
		}
		if err := json.Unmarshal(wire, &env); err != nil {
			t.Fatal(err)
		}
		trust.WalkStrings(env.UntrustedData, func(s string) { trust.AssertNeutralized(t, "untrusted_data", s) })
	}
	packagetest.Check(t, p, []packagetest.Case{
		{Tool: ToolName, Arguments: map[string]any{"terms": []string{"poison"}, "full": true}, Check: neutral},
		{Tool: ToolName, Arguments: map[string]any{"terms": []string{"poison", "poison"}}, Check: neutral},
	})
}

// huge is a result at the engine's bounds: 256 matched referents, every string at its contract maximum (or past its
// cap where the contract has none), made of characters that encoding/json escapes, and far more sources, reasons,
// label rows, IDs, relations and detail sources than the caps. IDs are exactly at their caps, so all are shown.
func huge() runatal.Result {
	note := strings.Repeat("&", 8_192)
	term := strings.Repeat("<", 128)
	src := runatal.Source{ID: strings.Repeat("s", 512), Title: strings.Repeat(`"`, 1_024), URI: strings.Repeat("u", 1_024),
		Audience: strings.Repeat("a", 1_024), Classification: strings.Repeat("c", 1_024)}
	ids := func(n int, c string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = strings.Repeat(c, 64)
		}
		return out
	}
	row := runatal.Label{Matched: true, Form: term, Language: strings.Repeat("l", 35), Status: strings.Repeat("s", 100),
		Type: runatal.LabelType(strings.Repeat("t", 100)), AbbreviationOf: term, Perspectives: ids(100, "p"), Contexts: ids(100, "x"),
		Example: strings.Repeat("&", 4_096)}
	c := runatal.Candidate{
		ConceptID: strings.Repeat("c", 512), PreferredLabel: term, Text: term + " (" + term + ")", StandardName: term,
		Standard: hugeStandard(), Definition: note, Scope: note,
		Reasons: make([]runatal.Reason, 20), Sources: make([]runatal.Source, 60),
		RuleScore: math.MinInt, Observed: math.MinInt, Editorial: math.MinInt, RankMillis: math.MinInt, Confidence: runatal.Confidence{Level: runatal.ConfidenceLevel(strings.Repeat("l", 64)), Basis: runatal.ConfidenceBasis(strings.Repeat("b", 64)), RuleMargin: math.MinInt},
		Labels: make([]runatal.Label, 64), Related: make([]runatal.Related, 40), DetailSources: make([]runatal.Source, 60),
	}
	for i := range c.Labels {
		c.Labels[i] = row
	}
	for i := range c.Related {
		c.Related[i] = runatal.Related{Kind: strings.Repeat("k", 100), ConceptID: strings.Repeat("r", 512), Term: term}
	}
	for i := range c.DetailSources {
		c.DetailSources[i] = src
	}
	for i := range c.Reasons {
		c.Reasons[i] = runatal.Reason{Code: runatal.ReasonSender, Value: strings.Repeat("p", 64), Points: 2}
	}
	for i := range c.Sources {
		c.Sources[i] = src
	}
	r := runatal.Result{NormalizedTerm: term, MatchedForm: term, Ambiguous: true,
		Snapshot: runatal.Metadata{Edition: runatal.EditionInternal, Sequence: 1 << 62}}
	for range 128 {
		r.Candidates = append(r.Candidates, c)
		r.Alternatives = append(r.Alternatives, c)
	}
	return r
}

// hugeStandard is a standard reference at its contract maximum: display text of characters that encoding/json
// escapes, a term-text name, a 1,024-byte IRI and a documentation link of 1,024 bytes JSON-encoded.
func hugeStandard() *runatal.Standard {
	return &runatal.Standard{Scheme: strings.Repeat(`"`, 1_024), Name: strings.Repeat("<", 128), IRI: strings.Repeat("u", 1_024),
		Documentation: "https://example.org/" + strings.Repeat("a", 1_004)}
}

// TestProjectPointerBudget: standard pointers at their bounds (8 pointers, every string at its maximum, far more
// sources than the cap) keep their order, show the documentation link exactly, count what they leave out, always
// show the first pointer and keep the envelope within 48 KiB.
func TestProjectPointerBudget(t *testing.T) {
	src := huge().Candidates[0].Sources
	r := runatal.Result{NormalizedTerm: strings.Repeat("<", 128), MatchedForm: strings.Repeat("<", 128),
		Candidates: []runatal.Candidate{}, Alternatives: []runatal.Candidate{},
		Snapshot: runatal.Metadata{Edition: runatal.EditionInternal, Sequence: 1 << 62}}
	for range 8 {
		r.StandardPointers = append(r.StandardPointers, runatal.StandardPointer{Standard: *hugeStandard(), Sources: src})
	}
	out, err := project(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.StandardPointers) == 0 || out.PointersOmitted == 0 || len(out.StandardPointers)+out.PointersOmitted != 8 {
		t.Fatalf("shown %d pointers, omitted %d, of 8", len(out.StandardPointers), out.PointersOmitted)
	}
	sp := out.StandardPointers[0]
	if sp.Standard.Documentation != hugeStandard().Documentation || sp.Standard.IRI != hugeStandard().IRI {
		t.Errorf("documentation %q, iri %q: want them exactly", sp.Standard.Documentation, sp.Standard.IRI)
	}
	if len(sp.Sources) != maxSources || sp.SourcesOmitted != len(src)-maxSources {
		t.Errorf("sources %d (+%d omitted)", len(sp.Sources), sp.SourcesOmitted)
	}
	data, err := json.Marshal(answer{Results: []result{out}})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(output.Envelope{SchemaVersion: output.SchemaVersion, EventID: strings.Repeat("e", 128), UntrustedData: data})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > payloadBytes || len(wire) > maxEnvelopeBytes {
		t.Errorf("payload %d bytes (budget %d), envelope %d bytes (budget %d)", len(data), payloadBytes, len(wire), maxEnvelopeBytes)
	}
	t.Logf("envelope %d bytes: %d pointers", len(wire), len(out.StandardPointers))
	// The tool shows at most 8 pointers, whatever its store returns.
	small := runatal.StandardPointer{Standard: runatal.Standard{Scheme: "NeTEx", Name: "Frame", IRI: "https://example.org/netex#Frame"}}
	nine, err := project(runatal.Result{StandardPointers: slices.Repeat([]runatal.StandardPointer{small}, 9)})
	if err != nil {
		t.Fatal(err)
	}
	if len(nine.StandardPointers) != 8 || nine.PointersOmitted != 1 {
		t.Errorf("shown %d pointers, omitted %d; want 8 and 1", len(nine.StandardPointers), nine.PointersOmitted)
	}
	// Without pointers, neither the list nor its counter is encoded.
	none, err := project(huge())
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(none); strings.Contains(string(raw), "standard_pointers") {
		t.Error("a result without pointers encodes standard_pointers")
	}
}

// TestProjectBudget proves the output budget on the largest result: the best candidate is always shown, every list
// stops at its cap or the payload budget and counts what it left out, and the envelope with the longest event_id
// fits in 48 KiB, below the 50,000 characters at which Claude Code moves a result to a file.
func TestProjectBudget(t *testing.T) {
	r := huge()
	out, err := project(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Candidates) == 0 {
		t.Fatal("the best candidate does not fit")
	}
	if len(out.Candidates)+out.CandidatesOmitted != len(r.Candidates) || len(out.Alternatives)+out.AlternativesOmitted != len(r.Alternatives) {
		t.Errorf("shown %d+%d, omitted %d+%d, of %d+%d", len(out.Candidates), len(out.Alternatives), out.CandidatesOmitted,
			out.AlternativesOmitted, len(r.Candidates), len(r.Alternatives))
	}
	m := out.Candidates[0]
	if len(m.Sources) != maxSources || m.SourcesOmitted != 60-maxSources || len(m.Reasons) != maxReasons || m.ReasonsOmitted != 20-maxReasons {
		t.Errorf("sources %d (+%d omitted), reasons %d (+%d omitted)", len(m.Sources), m.SourcesOmitted, len(m.Reasons), m.ReasonsOmitted)
	}
	if len(m.Labels) != maxLabels || m.LabelsOmitted != 64-maxLabels || len(m.Related) != maxRelated || m.RelatedOmitted != 40-maxRelated ||
		len(m.DetailSources) != maxDetail || m.DetailSourcesOmitted != 60-maxDetail {
		t.Errorf("labels %d (+%d), related %d (+%d), detail sources %d (+%d)", len(m.Labels), m.LabelsOmitted, len(m.Related),
			m.RelatedOmitted, len(m.DetailSources), m.DetailSourcesOmitted)
	}
	for _, l := range m.Labels {
		if len(l.Perspectives) != maxPerspectives || l.PerspectivesOmitted != 100-maxPerspectives || len(l.Contexts) != maxContexts ||
			l.ContextsOmitted != 100-maxContexts || l.Example == "" {
			t.Fatalf("label row %+v", l)
		}
	}
	if m.ConceptID == "" || m.Sources[0].ID == "" || m.Sources[0].URI == "" || m.Related[0].ConceptID == "" || m.DetailSources[0].ID == "" {
		t.Error("an ID or link at its contract maximum was dropped")
	}
	// An alternative shows only its matched row, without IDs or example, and no relations; the counters say so.
	a := projectAlternative(r.Alternatives[0])
	if len(a.Labels) != 1 || a.LabelsOmitted != 63 || len(a.Related) != 0 || a.RelatedOmitted != 40 {
		t.Errorf("alternative labels %d (+%d), related %d (+%d)", len(a.Labels), a.LabelsOmitted, len(a.Related), a.RelatedOmitted)
	}
	if l := a.Labels[0]; !l.Matched || l.Form == "" || l.AbbreviationOf == "" || l.Perspectives != nil || l.Contexts != nil ||
		l.Example != "" || l.PerspectivesOmitted != 100 || l.ContextsOmitted != 100 {
		t.Errorf("alternative row %+v", l)
	}
	// An alternative whose winner is a hidden entry under prototype-v2 has no matched row: its first row is another
	// form, which is not shown, and every row is counted as omitted. A candidate lists its rows as they are.
	unmatched := r.Alternatives[0]
	unmatched.Labels = slices.Clone(unmatched.Labels)
	unmatched.Labels[0].Matched = false
	if n := projectAlternative(unmatched); len(n.Labels) != 0 || n.LabelsOmitted != 64 {
		t.Errorf("alternative without a matched row: labels %+v (+%d), want none and 64 omitted", n.Labels, n.LabelsOmitted)
	}
	// Only the first 8 perspective and 4 context IDs are candidates for display. One of them that cannot be shown
	// exactly within 64 bytes is left out and counted, and a later ID does not take its place.
	inexact := strings.Repeat("p", 63) + "<"
	perspectives := []string{inexact, "a", "b", "c", "d", "e", "f", "g", "ninth"}
	contexts := []string{strings.Repeat("c", 65), "w", "x", "y", "fifth"}
	l := projectLabel(runatal.Label{Form: "spor", Perspectives: perspectives, Contexts: contexts}, true)
	if !slices.Equal(l.Perspectives, perspectives[1:8]) || l.PerspectivesOmitted != 2 || !slices.Equal(l.Contexts, contexts[1:4]) ||
		l.ContextsOmitted != 2 {
		t.Errorf("label IDs %v (+%d), %v (+%d)", l.Perspectives, l.PerspectivesOmitted, l.Contexts, l.ContextsOmitted)
	}
	data, err := json.Marshal(answer{Results: []result{out}})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(output.Envelope{SchemaVersion: output.SchemaVersion, EventID: strings.Repeat("e", 128), UntrustedData: data})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > payloadBytes || len(wire) > maxEnvelopeBytes || maxEnvelopeBytes >= 50_000 {
		t.Errorf("payload %d bytes (budget %d), envelope %d bytes (budget %d)", len(data), payloadBytes, len(wire), maxEnvelopeBytes)
	}
	// The fixture's best meaning at its caps fits with the payload root, its counters included, and a separating
	// comma, within the contract's conservative field-cap bound for one candidate (doc/contract.adoc, "Output
	// budget"), which with the wrapper is itself below the payload budget.
	const contractBound = 47_446
	single, err := encodedSize(m)
	if err != nil {
		t.Fatal(err)
	}
	empty := out
	empty.Candidates, empty.Alternatives = []meaning{}, []meaning{}
	root, err := encodedSize(empty)
	if err != nil {
		t.Fatal(err)
	}
	if root+single+1 > contractBound || wrapperBytes+contractBound > payloadBytes {
		t.Errorf("fixture at its caps: payload root %d + one meaning %d bytes exceeds the contract bound %d (wrapper %d, payload budget %d)",
			root, single, contractBound, wrapperBytes, payloadBytes)
	}
	t.Logf("envelope %d bytes: %d candidates, %d alternatives; fixture at its caps: root %d, one meaning %d bytes",
		len(wire), len(out.Candidates), len(out.Alternatives), root, single)

	p, err := Package(fake{meta: meta(runatal.EditionInternal), results: map[string]runatal.Result{"huge": r}}, runatal.InternalView, Options{})
	if err != nil {
		t.Fatal(err)
	}
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"terms": []string{"huge"}, "full": true}}})
}

// keys returns the sorted member names of a JSON object.
func keys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(m))
}

// TestProjectShort: a short row has exactly the fields of the contract's table, at its caps, and counts what it
// left out.
func TestProjectShort(t *testing.T) {
	r := huge()
	row := projectShort(r)
	if got, want := keys(t, row), []string{"alternatives", "alternatives_omitted", "ambiguous", "candidates", "candidates_omitted",
		"matched_form", "missing", "normalized_term", "snapshot"}; !slices.Equal(got, want) {
		t.Errorf("row fields = %v, want %v", got, want)
	}
	if len(row.Candidates) != 1 || row.CandidatesOmitted != 127 || len(row.Alternatives) != 0 || row.AlternativesOmitted != 128 ||
		row.StandardPointers != nil || row.PointersOmitted != 0 {
		t.Fatalf("row = %d candidates (+%d), %d alternatives (+%d)", len(row.Candidates), row.CandidatesOmitted, len(row.Alternatives),
			row.AlternativesOmitted)
	}
	m := row.Candidates[0]
	if got, want := keys(t, m), []string{"concept_id", "confidence", "definition", "sources", "sources_omitted", "text"}; !slices.Equal(got, want) {
		t.Errorf("candidate fields = %v, want %v", got, want)
	}
	if got, want := keys(t, m.Confidence), []string{"basis", "level", "rule_margin"}; !slices.Equal(got, want) {
		t.Errorf("confidence fields = %v, want %v", got, want)
	}
	if len(m.Sources) != 1 || m.SourcesOmitted != 59 {
		t.Fatalf("sources %d (+%d), want 1 (+59)", len(m.Sources), m.SourcesOmitted)
	}
	if got, want := keys(t, m.Sources[0]), []string{"id", "title", "uri"}; !slices.Equal(got, want) {
		t.Errorf("source fields = %v, want %v", got, want)
	}
	if m.ConceptID != strings.Repeat("c", 512) || m.Sources[0].ID != strings.Repeat("s", 512) || m.Sources[0].URI != strings.Repeat("u", 1_024) {
		t.Error("an ID or link at its contract maximum was dropped")
	}
	for field, c := range map[string]struct {
		v   string
		max int
	}{"normalized_term": {row.NormalizedTerm, 512}, "matched_form": {row.MatchedForm, 512}, "text": {m.Text, 256},
		"definition": {m.Definition, 384}, "source.title": {m.Sources[0].Title, 256}} {
		trust.AssertWithinJSONBudget(t, field, c.v, c.max+2)
		if c.v == "" {
			t.Errorf("%s is empty", field)
		}
	}
	// A pointer hit: the first pointer only, with its first source, and the rest counted.
	p := huge()
	p.Candidates, p.Alternatives = nil, nil
	p.StandardPointers = slices.Repeat([]runatal.StandardPointer{{Standard: *hugeStandard(), Sources: r.Candidates[0].Sources}}, 3)
	row = projectShort(p)
	if got, want := keys(t, row), []string{"alternatives", "ambiguous", "candidates", "matched_form", "missing", "normalized_term",
		"snapshot", "standard_pointers", "standard_pointers_omitted"}; !slices.Equal(got, want) {
		t.Errorf("pointer row fields = %v, want %v", got, want)
	}
	if row.Missing || len(row.Candidates) != 0 || len(row.StandardPointers) != 1 || row.PointersOmitted != 2 {
		t.Fatalf("pointer row = %+v", row)
	}
	sp := row.StandardPointers[0]
	if got, want := keys(t, sp.Standard), []string{"documentation", "name", "scheme"}; !slices.Equal(got, want) {
		t.Errorf("standard fields = %v, want %v", got, want)
	}
	if sp.Standard.Documentation != hugeStandard().Documentation || len(sp.Sources) != 1 || sp.SourcesOmitted != 59 {
		t.Errorf("pointer = %+v", sp)
	}
	trust.AssertWithinJSONBudget(t, "scheme", sp.Standard.Scheme, 64+2)
	trust.AssertWithinJSONBudget(t, "name", sp.Standard.Name, 256+2)
}

// TestShortBudget: ten short rows at their maximum, dictionary hits and pointer hits, all fit the payload and the
// envelope with the longest event_id, within the bounds the contract states.
func TestShortBudget(t *testing.T) {
	hit := huge()
	pointers := huge()
	pointers.Candidates, pointers.Alternatives = nil, nil
	pointers.StandardPointers = slices.Repeat([]runatal.StandardPointer{{Standard: *hugeStandard(), Sources: hit.Candidates[0].Sources}}, 8)
	for name, tc := range map[string]struct {
		r        runatal.Result
		rowBound int
	}{"hit": {hit, 4_690}, "pointer": {pointers, 4_766}} {
		row := projectShort(tc.r)
		if n, err := encodedSize(row); err != nil || n > tc.rowBound {
			t.Errorf("%s row is %d bytes (%v), want at most %d", name, n, err, tc.rowBound)
		}
		out := answer{}
		for range maxTerms {
			out.Results = append(out.Results, row)
		}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(output.Envelope{SchemaVersion: output.SchemaVersion, EventID: strings.Repeat("e", 128), UntrustedData: data})
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > payloadBytes || len(wire) > maxEnvelopeBytes {
			t.Errorf("%s: ten rows are %d bytes of payload (budget %d) and %d of envelope (budget %d)", name, len(data), payloadBytes,
				len(wire), maxEnvelopeBytes)
		}
		t.Logf("%s: ten rows, payload %d bytes, envelope %d bytes", name, len(data), len(wire))
	}
}

// TestProjectCounterBoundary: nine equally ranked large meanings whose first eight fill the payload to within a few
// bytes. The counters are charged before fitting, so the row shows a shorter prefix and counts the rest instead of
// growing past the budget when candidates_omitted is added; the call succeeds.
func TestProjectCounterBoundary(t *testing.T) {
	candidate := func(scope, idExtra int) runatal.Candidate {
		return runatal.Candidate{ConceptID: "c" + strings.Repeat("i", idExtra), Text: "t", Definition: strings.Repeat("a", 4_000),
			Scope: strings.Repeat("s", scope), Confidence: runatal.Confidence{Level: runatal.ConfidenceLow, Basis: runatal.BasisAmbiguous}}
	}
	result9 := func(scope, idExtra int) runatal.Result {
		r := runatal.Result{NormalizedTerm: "brink", MatchedForm: "brink", Ambiguous: true, Alternatives: []runatal.Candidate{},
			Snapshot: runatal.Metadata{Edition: runatal.EditionInternal, Sequence: 1}}
		for i := range 9 {
			r.Candidates = append(r.Candidates, candidate(scope, 0))
			if i == 0 {
				r.Candidates[0] = candidate(scope, idExtra)
			}
		}
		return r
	}
	// The size the first eight would take with the wrapper, the empty row and a separating comma each, before any
	// counter: what fitting without a reservation compares with the budget.
	eight := func(scope, idExtra int) int {
		r := result9(scope, idExtra)
		empty, err := encodedSize(result{NormalizedTerm: "brink", MatchedForm: "brink", Ambiguous: true, Candidates: []meaning{},
			Alternatives: []meaning{}, Snapshot: projectSnapshot(r.Snapshot)})
		if err != nil {
			t.Fatal(err)
		}
		total := wrapperBytes + empty
		for _, c := range r.Candidates[:8] {
			n, err := encodedSize(projectCandidate(c))
			if err != nil {
				t.Fatal(err)
			}
			total += n + 1
		}
		return total
	}
	// With nonempty ASCII scopes each added byte costs one byte per candidate: measure once, share the room out over
	// the eight scopes and give the remainder to the first ID.
	room := payloadBytes - eight(1, 0)
	scope, idExtra := 1+room/8, room%8
	if room < 0 || scope > scopeBytes {
		t.Fatalf("cannot tune the fixture to the boundary: scope %d, room %d", scope, room)
	}
	// A counter is at least 23 bytes (`,"candidates_omitted":1`): within that of the budget, the eighth meaning fits
	// only while its counter is not charged.
	if n := eight(scope, idExtra); n > payloadBytes || n < payloadBytes-10 {
		t.Fatalf("fixture: the first eight take %d bytes, want within 10 of the budget %d", n, payloadBytes)
	}
	s := &script{edition: runatal.EditionInternal, results: map[string]runatal.Result{"brink": result9(scope, idExtra)}}
	got, _, err := batch(t, s, input{Terms: []string{"brink"}, Full: true})
	if err != nil || len(got.Results) != 1 {
		t.Fatalf("call: %v, %+v", err, got.Results)
	}
	out := got.Results[0]
	if len(out.Candidates) == 0 || len(out.Candidates) >= 8 || out.CandidatesOmitted != 9-len(out.Candidates) {
		t.Errorf("%d candidates shown, %d omitted, want a shorter prefix and the rest counted", len(out.Candidates), out.CandidatesOmitted)
	}
	if n, err := encodedSize(got); err != nil || n > payloadBytes {
		t.Errorf("payload is %d bytes (%v), budget %d", n, err, payloadBytes)
	}
}

// profileEngine loads a small synthetic internal payload under rules: «stopp» names two meanings with equal rule
// scores, «rute» one meaning used in rail contexts, and «tog» a train, so that «togrute» is a compound of known parts.
func profileEngine(t *testing.T, rules string) *runatal.Engine {
	t.Helper()
	payload := `{"schemaMajor": 1, "schemaMinor": 0, "requiredCapabilities": [], "edition": "internal", "sequence": 1,
  "publishedAt": "2026-12-01T00:00:00Z", "rulesVersion": "` + rules + `", "normalizationVersion": "nfc-casefold-v1",
  "weightPolicyVersion": "tiebreak-v1", "sources": [{"id": "src-a", "title": "Source A"}],
  "contexts": [{"id": "mode-rail"}, {"id": "mode-bus"}], "schemes": [{"id": "pt"}],
  "concepts": [
    {"id": "train", "scheme": "pt", "sourceIDs": ["src-a"], "renderingMode": "preferredTerm",
     "preferredLabels": [{"id": "train-nb", "form": "tog", "language": "nb"}]},
    {"id": "line", "scheme": "pt", "sourceIDs": ["src-a"], "renderingMode": "preferredTerm",
     "preferredLabels": [{"id": "line-nb", "form": "linje", "language": "nb"}],
     "labels": [{"id": "line-rute", "form": "rute", "kind": "alternative", "contexts": ["mode-rail"]},
                {"id": "line-linej", "form": "linej", "kind": "hidden"}]},
    {"id": "stop-a", "scheme": "pt", "sourceIDs": ["src-a"], "renderingMode": "preferredTerm",
     "preferredLabels": [{"id": "stop-a-nb", "form": "stoppested", "language": "nb"}],
     "labels": [{"id": "stop-a-stopp", "form": "stopp", "kind": "alternative"}]},
    {"id": "stop-b", "scheme": "pt", "sourceIDs": ["src-a"], "renderingMode": "preferredTerm",
     "preferredLabels": [{"id": "stop-b-nb", "form": "holdeplass", "language": "nb"}],
     "labels": [{"id": "stop-b-stopp", "form": "stopp", "kind": "alternative"}]}]}`
	sum := sha256.Sum256([]byte(payload))
	m := runatal.Manifest{SchemaMajor: 1, RequiredCapabilities: []string{}, Edition: runatal.EditionInternal, Sequence: 1,
		Object: "internal/v1/snapshots/1.json", Bytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		PublishedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	e, err := runatal.Load(strings.NewReader(payload), m, runatal.LoadOptions{View: runatal.InternalView})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestShortRowProfiles: the short row carries a sole referent's confidence as the profile sets it («rute» with a bus
// context: admitted 2 - 2 = 0, medium under prototype-v1, low under prototype-v2), and a rule tie («stopp»: 2 and 2)
// as one candidate with one omitted rival, ambiguous and low at margin 0 under both.
func TestShortRowProfiles(t *testing.T) {
	for rules, level := range map[string]string{"prototype-v1": "medium", "prototype-v2": "low"} {
		e := profileEngine(t, rules)
		res, err := e.Lookup(runatal.Query{Term: "rute", Contexts: []string{"mode-bus"}})
		if err != nil {
			t.Fatal(err)
		}
		row := projectShort(res)
		if len(row.Candidates) != 1 || row.Candidates[0].Confidence != (confidence{Level: level, Basis: "sole-referent"}) {
			t.Errorf("%s rute: %+v", rules, row.Candidates)
		}
		if res, err = e.Lookup(runatal.Query{Term: "stopp"}); err != nil {
			t.Fatal(err)
		}
		row = projectShort(res)
		if !row.Ambiguous || len(row.Candidates) != 1 || row.CandidatesOmitted != 1 || row.Candidates[0].ConceptID != "stop-a" ||
			row.Candidates[0].Confidence != (confidence{Level: "low", Basis: "ambiguous"}) {
			t.Errorf("%s stopp: %+v", rules, row)
		}
	}
}

// TestHiddenFormRows: under prototype-v2 the short and the full row of a term that matches only a hidden label («linej»,
// a misspelling of linje) show no hidden form in text or labels and no matched row; under prototype-v1 both do.
func TestHiddenFormRows(t *testing.T) {
	for rules, hidden := range map[string]bool{"prototype-v1": true, "prototype-v2": false} {
		res, err := profileEngine(t, rules).Lookup(runatal.Query{Term: "linej"})
		if err != nil {
			t.Fatal(err)
		}
		full, err := project(res)
		if err != nil || len(full.Candidates) != 1 {
			t.Fatalf("%s: %v, %+v", rules, err, full)
		}
		short := projectShort(res)
		wantText := map[bool]string{true: "Linje (linej)", false: "Linje"}[hidden]
		if short.Candidates[0].Text != wantText || full.Candidates[0].Text != wantText {
			t.Errorf("%s: text short %q, full %q; want %q", rules, short.Candidates[0].Text, full.Candidates[0].Text, wantText)
		}
		var forms []string
		for _, l := range full.Candidates[0].Labels {
			forms = append(forms, l.Form)
			if l.Matched != (l.Form == "linej") {
				t.Errorf("%s: row %+v", rules, l)
			}
		}
		if got := slices.Contains(forms, "linej"); got != hidden || !slices.Contains(forms, "linje") {
			t.Errorf("%s: forms %v, hidden listed %v, want %v", rules, forms, got, hidden)
		}
	}
}

// TestCompoundRows: under prototype-v2 the short and the full row of «togrute» carry the head rute as matched_form,
// basis compound-head with level low, the head's ordinary text and its source; under prototype-v1 the term is missing.
// The head's only meaning is line (admitted 2, no rival), so the margin is 0.
func TestCompoundRows(t *testing.T) {
	res, err := profileEngine(t, "prototype-v2").Lookup(runatal.Query{Term: "togrute"})
	if err != nil {
		t.Fatal(err)
	}
	full, err := project(res)
	if err != nil {
		t.Fatal(err)
	}
	want := confidence{Level: "low", Basis: "compound-head"}
	for name, row := range map[string]result{"short": projectShort(res), "full": full} {
		if row.Missing || row.NormalizedTerm != "togrute" || row.MatchedForm != "rute" || len(row.Candidates) != 1 {
			t.Fatalf("%s: %+v", name, row)
		}
		c := row.Candidates[0]
		if c.ConceptID != "line" || c.Text != "Linje (rute)" || c.Confidence != want || len(c.Sources) != 1 || c.Sources[0].ID != "src-a" {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if res, err = profileEngine(t, "prototype-v1").Lookup(runatal.Query{Term: "togrute"}); err != nil || !res.Missing {
		t.Errorf("prototype-v1: %v, %+v", err, res)
	}
}
