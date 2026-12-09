package mcptool

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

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
		"text": {m.Text, termBytes}, "preferred_label": {m.PreferredLabel, termBytes}, "standard_name": {m.StandardName, termBytes},
		"definition": {m.Definition, definitionBytes}, "scope": {m.Scope, scopeBytes},
		"confidence.level": {m.Confidence.Level, codeBytes}, "confidence.basis": {m.Confidence.Basis, codeBytes},
		"reason.code": {m.Reasons[0].Code, codeBytes}, "reason.value": {m.Reasons[0].Value, valueBytes},
		"source.title": {m.Sources[0].Title, titleBytes}, "source.audience": {m.Sources[0].Audience, codeBytes},
		"source.classification": {m.Sources[0].Classification, codeBytes},
		"standard.scheme":       {m.Standard.Scheme, termBytes}, "standard.name": {m.Standard.Name, termBytes},
		"pointer.standard.name": {out.StandardPointers[0].Standard.Name, termBytes},
		"pointer.source.title":  {out.StandardPointers[0].Sources[0].Title, titleBytes},
	} {
		trust.AssertWithinJSONBudget(t, field, budget.v, budget.max+2) // the budget excludes the quotes
		if budget.v == "" {
			t.Errorf("%s is empty", field)
		}
	}
	for field, v := range map[string]string{"concept_id": m.ConceptID, "source.id": m.Sources[0].ID, "source.uri": m.Sources[0].URI,
		"standard.iri": m.Standard.IRI, "standard.documentation": m.Standard.Documentation,
		"pointer.standard.documentation": out.StandardPointers[0].Standard.Documentation} {
		if v != "" {
			t.Errorf("%s = %q, want it dropped", field, v)
		}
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
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"term": "poison"},
		Check: func(t testing.TB, res *mcp.CallToolResult) {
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
		}}})
}

// huge is a result at the engine's bounds: 256 matched referents, every string at its contract maximum, made of
// characters that encoding/json escapes, and far more sources and reasons than the caps.
func huge() runatal.Result {
	note := strings.Repeat("&", 8_192)
	term := strings.Repeat("<", 128)
	src := runatal.Source{ID: strings.Repeat("s", 512), Title: strings.Repeat(`"`, 1_024), URI: strings.Repeat("u", 1_024),
		Audience: strings.Repeat("a", 1_024), Classification: strings.Repeat("c", 1_024)}
	c := runatal.Candidate{
		ConceptID: strings.Repeat("c", 512), PreferredLabel: term, Text: term + " (" + term + ")", StandardName: term,
		Standard: hugeStandard(), Definition: note, Scope: note,
		Reasons: make([]runatal.Reason, 20), Sources: make([]runatal.Source, 60),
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
	data, err := json.Marshal(out)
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
	nine := runatal.Result{NormalizedTerm: "frame", MatchedForm: "frame", Candidates: []runatal.Candidate{},
		Alternatives: []runatal.Candidate{}, StandardPointers: slices.Repeat([]runatal.StandardPointer{small}, 9)}
	p, err := Package(fake{meta: meta(runatal.EditionInternal), results: map[string]runatal.Result{"frame": nine}}, runatal.InternalView, Options{})
	if err != nil {
		t.Fatal(err)
	}
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"term": "frame"},
		Check: func(t testing.TB, res *mcp.CallToolResult) {
			if _, got := payloadOf[result](t, res); len(got.StandardPointers) != 8 || got.PointersOmitted != 1 {
				t.Errorf("shown %d pointers, omitted %d; want 8 and 1", len(got.StandardPointers), got.PointersOmitted)
			}
		}}})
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
	if m.ConceptID == "" || m.Sources[0].ID == "" || m.Sources[0].URI == "" {
		t.Error("an ID or link at its contract maximum was dropped")
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(output.Envelope{SchemaVersion: output.SchemaVersion, EventID: strings.Repeat("e", 128), UntrustedData: data})
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) > maxEnvelopeBytes || maxEnvelopeBytes >= 50_000 {
		t.Errorf("envelope is %d bytes, budget %d", len(wire), maxEnvelopeBytes)
	}
	single, err := encodedSize(m)
	if err != nil {
		t.Fatal(err)
	}
	if single > payloadBytes/2 {
		t.Errorf("one meaning at its caps is %d bytes; keep it well below the payload budget %d", single, payloadBytes)
	}
	t.Logf("envelope %d bytes: %d candidates, %d alternatives; one meaning at its caps is %d bytes",
		len(wire), len(out.Candidates), len(out.Alternatives), single)

	p, err := Package(fake{meta: meta(runatal.EditionInternal), results: map[string]runatal.Result{"huge": r}}, runatal.InternalView, Options{})
	if err != nil {
		t.Fatal(err)
	}
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"term": "huge"}}})
}
