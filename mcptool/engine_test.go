package mcptool

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/entur/go-mcpkit/mcpkittest/packagetest"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
)

// loadFixture loads a snapshot fixture from the module's testdata, as internalFixture or partnerFixture wrote it.
func loadFixture(t *testing.T, manifest, payload string, v runatal.View) *runatal.Engine {
	t.Helper()
	mf, err := os.Open(manifest)
	if err != nil {
		t.Fatal(err)
	}
	defer mf.Close()
	m, err := runatal.DecodeManifest(mf)
	if err != nil {
		t.Fatal(err)
	}
	pf, err := os.Open(payload)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	e, err := runatal.Load(pf, m, runatal.LoadOptions{View: v})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestEngine serves the tool from real engines over the internal and the partner fixture: a match rendered for
// the recipient, a standard pointer with its link shown exactly and no miss recorded, a miss handed to OnMiss, and
// an unknown perspective refused with the invalid-input text.
func TestEngine(t *testing.T) {
	for _, tc := range []struct {
		view              runatal.View
		manifest, payload string
		args              map[string]any
		documentation     string // of the fixture's JourneyPattern bundle
	}{
		{runatal.InternalView, "../testdata/internal/manifest.json", "../testdata/internal/snapshot.json",
			map[string]any{"term": "rute", "sender": "customer-service", "phrase": "rute 31 er innstilt"},
			"https://example.org/netex/JourneyPattern?view=class&lang=en"},
		{runatal.PartnerView, "../testdata/partner/manifest.json", "../testdata/partner/snapshot.json",
			map[string]any{"term": "spor", "sender": "passenger", "recipient": "developer", "contexts": []string{"mode-rail"}},
			"https://example.org/netex/JourneyPattern"},
	} {
		t.Run(tc.view.String(), func(t *testing.T) {
			e := loadFixture(t, tc.manifest, tc.payload, tc.view)
			want, err := e.Lookup(runatal.Query{Term: tc.args["term"].(string), Sender: tc.args["sender"].(string)})
			if err != nil || len(want.Candidates) == 0 {
				t.Fatalf("fixture lookup: %v, %d candidates", err, len(want.Candidates))
			}
			misses := 0
			p, err := Package(e, tc.view, Options{OnMiss: func(_ context.Context, m runatal.Miss) {
				misses++
				if m.NormalizedTerm != "xyzzy" || m.Edition != e.Metadata().Edition || m.Sequence != e.Metadata().Sequence {
					t.Errorf("miss = %+v", m)
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			packagetest.Check(t, p, []packagetest.Case{
				{Tool: ToolName, Arguments: tc.args, Check: func(t testing.TB, res *mcp.CallToolResult) {
					_, got := payloadOf[result](t, res)
					if got.Missing || len(got.Candidates) == 0 || got.Candidates[0].Text == "" || len(got.Candidates[0].Sources) == 0 ||
						len(got.Candidates[0].Labels) == 0 || !got.Candidates[0].Labels[0].Matched {
						t.Errorf("payload = %+v, want a rendered candidate with sources and its matched form first", got)
					}
					if got.Snapshot.Edition != string(e.Metadata().Edition) || got.Snapshot.Sequence != e.Metadata().Sequence {
						t.Errorf("snapshot = %+v", got.Snapshot)
					}
				}},
				{Tool: ToolName, Arguments: map[string]any{"term": "JourneyPattern"}, Check: func(t testing.TB, res *mcp.CallToolResult) {
					_, got := payloadOf[result](t, res)
					if got.Missing || len(got.Candidates) != 0 || len(got.StandardPointers) != 1 ||
						got.StandardPointers[0].Standard.Documentation != tc.documentation || got.StandardPointers[0].Standard.Name != "JourneyPattern" {
						t.Errorf("payload = %+v, want one standard pointer", got)
					}
				}},
				{Tool: ToolName, Arguments: map[string]any{"term": "Xyzzy "}, Check: func(t testing.TB, res *mcp.CallToolResult) {
					if _, got := payloadOf[result](t, res); !got.Missing || got.NormalizedTerm != "xyzzy" {
						t.Errorf("payload = %+v, want a miss for xyzzy", got)
					}
				}},
				{Tool: ToolName, Arguments: map[string]any{"term": "rute", "sender": "nobody"}, WantError: true,
					Check: failsWith(invalidInputText)},
				{Tool: ToolName, Arguments: map[string]any{"term": strings.Repeat("ord ", 17)}, WantError: true,
					Check: failsWith(invalidInputText)},
			})
			if misses != 2 {
				t.Errorf("OnMiss ran %d times, want once per endpoint", misses)
			}
		})
	}
}

// oracleMeaning is the part of a projected meaning TestEnginePartnerOracle compares: source IDs stand for the sources.
type oracleMeaning struct {
	ConceptID, Text, PreferredLabel, StandardName string
	RuleScore, RankMillis                         int
	Reasons                                       []reason
	Confidence                                    confidence
	Sources                                       []string
}

// TestEnginePartnerOracle serves the tool from the partner fixture and compares the leading candidate with the
// hand-reviewed partner oracle (partner_oracle_test.go), never with the engine's own output. The cases are the
// oracle's "example cue" and "derived English name of a close anchor"; between them they need term, phrase, sender,
// recipient and contexts to reach the engine. sole is the oracle's confidence for a sole referent.
func TestEnginePartnerOracle(t *testing.T) {
	sole := confidence{Level: "medium", Basis: "sole-referent", RuleMargin: 0}
	e := loadFixture(t, "../testdata/partner/manifest.json", "../testdata/partner/snapshot.json", runatal.PartnerView)
	p, err := Package(e, runatal.PartnerView, Options{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want oracleMeaning) func(testing.TB, *mcp.CallToolResult) {
		return func(t testing.TB, res *mcp.CallToolResult) {
			t.Helper()
			_, got := payloadOf[result](t, res)
			if got.Missing || len(got.Candidates) != 1 {
				t.Fatalf("payload = %+v, want one candidate", got)
			}
			c := got.Candidates[0]
			g := oracleMeaning{ConceptID: c.ConceptID, Text: c.Text, PreferredLabel: c.PreferredLabel, StandardName: c.StandardName,
				RuleScore: c.RuleScore, RankMillis: c.RankMillis, Reasons: c.Reasons, Confidence: c.Confidence}
			for _, s := range c.Sources {
				g.Sources = append(g.Sources, s.ID)
			}
			if !equalJSON(t, g, want) {
				t.Errorf("candidate = %+v, want %+v", g, want)
			}
		}
	}
	packagetest.Check(t, p, []packagetest.Case{
		// Oracle "example cue": preferred 3 + sender 2 + context 2 + example cue 4.
		{Tool: ToolName, Arguments: map[string]any{"term": "spor", "sender": "passenger", "contexts": []string{"mode-rail"},
			"phrase": "toget går fra spor 3"},
			Check: check(oracleMeaning{ConceptID: "quay", Text: "Spor", PreferredLabel: "spor", StandardName: "Quay",
				RuleScore: 11, RankMillis: 11000,
				Reasons: []reason{{Code: "status", Value: "preferred", Points: 3}, {Code: "sender", Value: "passenger", Points: 2},
					{Code: "context-match", Points: 2}, {Code: "example-cue", Points: 4}},
				Confidence: sole, Sources: []string{"entur-examples", "entur-partner-docs", "netex", "transmodel"}})},
		// Oracle "derived English name of a close anchor": standard 2, rendered for the developer.
		{Tool: ToolName, Arguments: map[string]any{"term": "tariff zone", "recipient": "developer"},
			Check: check(oracleMeaning{ConceptID: "tariff-zone", Text: "TariffZone (tariff zone)", PreferredLabel: "sone",
				StandardName: "TariffZone", RuleScore: 2, RankMillis: 2000,
				Reasons:    []reason{{Code: "status", Value: "standard", Points: 2}},
				Confidence: sole, Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}})},
	})
}
