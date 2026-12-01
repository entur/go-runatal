package runatal

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// updatePartnerFixture rewrites testdata/partner/ from partnerFixture:
//
//	go test -run TestPartnerFixtureFiles -update-partner-fixture
var updatePartnerFixture = flag.Bool("update-partner-fixture", false, "rewrite testdata/partner from partnerFixture")

const partnerDir = "testdata/partner"

// partnerFixtureFiles returns the committed form of the partner fixture: the indented payload and its manifest.
func partnerFixtureFiles(t testing.TB) (manifest, payload []byte) {
	t.Helper()
	payload, err := json.Marshal(partnerFixture(), json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	payload = append(payload, '\n')
	m := partnerManifestFor(payload)
	manifest, err = json.Marshal(obj{
		"schemaMajor": m.SchemaMajor, "schemaMinor": m.SchemaMinor, "requiredCapabilities": arr{},
		"edition": string(m.Edition), "sequence": m.Sequence, "object": m.Object, "bytes": m.Bytes, "sha256": m.SHA256,
		"publishedAt": "2026-11-30T12:00:00Z",
	}, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	return append(manifest, '\n'), payload
}

// TestPartnerFixtureFiles checks that testdata/partner/ is exactly what partnerFixture produces, so the committed
// fixture is never edited by hand.
func TestPartnerFixtureFiles(t *testing.T) {
	manifest, payload := partnerFixtureFiles(t)
	files := map[string][]byte{"manifest.json": manifest, "snapshot.json": payload}
	for name, want := range files {
		path := filepath.Join(partnerDir, name)
		if *updatePartnerFixture {
			if err := os.MkdirAll(partnerDir, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, want, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from partnerFixture; regenerate with -update-partner-fixture", path)
		}
	}
}

// committedPartnerEngine loads testdata/partner/ as a host would: DecodeManifest, then Load with PartnerView.
func committedPartnerEngine(t testing.TB) *Engine {
	t.Helper()
	mb, err := os.ReadFile(filepath.Join(partnerDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeManifest(bytes.NewReader(mb))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(partnerDir, "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	e, err := Load(f, m, LoadOptions{View: PartnerView})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// oracleCandidate is an expected candidate. Sources lists source IDs in result order (by ID).
type oracleCandidate struct {
	Concept, PreferredLabel, Text, StandardName, Definition, Scope string
	RuleScore, Observed, RankMillis                                int
	Reasons                                                        []Reason
	Confidence                                                     Confidence
	Sources                                                        []string
}

type oracleRow struct {
	name         string
	q            Query
	matched      string
	ambiguous    bool
	candidates   []oracleCandidate
	alternatives []oracleCandidate
}

// Texts of the fixture that the oracle repeats.
const (
	quayDefinition = "Et avgrenset sted der passasjerer går på eller av."
	quayScope      = "Brukes om plattform, spor og kai."
	lineDefinition = "En gruppe ruter som markedsføres under ett nummer."
	zoneScope      = "Gjelder billettpris, ikke geografi alene."
)

func status(v string, p int) Reason { return Reason{Code: ReasonStatus, Value: v, Points: p} }

func sender(v string) Reason { return Reason{Code: ReasonSender, Value: v, Points: 2} }

// partnerOracle is the reviewed expectation for a few lookups on the partner fixture. It was derived by hand from
// the prototype-v1 rules (doc/contract.adoc, "Engine and scoring" and "Views and the partner edition") and the
// fixture, not by running the engine; each row notes the derivation.
func partnerOracle() []oracleRow {
	sole := Confidence{ConfidenceMedium, BasisSoleReferent, 0}
	return []oracleRow{
		{
			// Two admitted "rute" labels (2 each): ambiguous. The weight on sj-rute (observed 600: +144) orders them
			// but changes neither membership nor ambiguity. service-journey renders in standardTerm mode: the
			// standard name heads, the term is the gloss, and the Bokmål "avgang" is not shown.
			name: "ambiguous with a weight tie-break", q: Query{Term: "rute"}, matched: "rute", ambiguous: true,
			candidates: []oracleCandidate{
				{Concept: "service-journey", PreferredLabel: "ServiceJourney", Text: "ServiceJourney (rute)",
					StandardName: "ServiceJourney", RuleScore: 2, Observed: 600, RankMillis: 2144,
					Reasons: []Reason{status("admitted", 2)}, Confidence: Confidence{ConfidenceLow, BasisAmbiguous, 0},
					Sources: []string{"entur-partner-docs", "entur-usage", "netex", "transmodel"}},
				{Concept: "line", PreferredLabel: "linje", Text: "Linje (rute)", StandardName: "Line",
					Definition: lineDefinition, RuleScore: 2, RankMillis: 2000,
					Reasons: []Reason{status("admitted", 2)}, Confidence: Confidence{ConfidenceLow, BasisAmbiguous, 0},
					Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// The passenger says line's "rute" (+2): a 2-point lead, so one candidate; the weight cannot overtake it.
			name: "sender resolves the ambiguity", q: Query{Term: "rute", Sender: "passenger"}, matched: "rute",
			candidates: []oracleCandidate{
				{Concept: "line", PreferredLabel: "linje", Text: "Linje (rute)", StandardName: "Line",
					Definition: lineDefinition, RuleScore: 4, RankMillis: 4000,
					Reasons:    []Reason{status("admitted", 2), sender("passenger")},
					Confidence: Confidence{ConfidenceMedium, BasisMarginNoCue, 2},
					Sources:    []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
			alternatives: []oracleCandidate{
				{Concept: "service-journey", PreferredLabel: "ServiceJourney", Text: "ServiceJourney (rute)",
					StandardName: "ServiceJourney", RuleScore: 2, Observed: 600, RankMillis: 2144,
					Reasons: []Reason{status("admitted", 2)}, Confidence: Confidence{ConfidenceLow, BasisAlternative, -2},
					Sources: []string{"entur-partner-docs", "entur-usage", "netex", "transmodel"}},
			},
		},
		{
			// preferred 3 + sender 2 + context 2. The example has a number but the phrase (the term) has none and no
			// overlapping word, so no cue and no example source. The rail-specific preferred label heads.
			name: "context-specific preferred label", q: Query{Term: "spor", Sender: "passenger", Contexts: []string{"mode-rail"}},
			matched: "spor",
			candidates: []oracleCandidate{
				{Concept: "quay", PreferredLabel: "spor", Text: "Spor", StandardName: "Quay", Definition: quayDefinition,
					Scope: quayScope, RuleScore: 7, RankMillis: 7000,
					Reasons: []Reason{status("preferred", 3), sender("passenger"),
						{Code: ReasonContextMatch, Points: 2}},
					Confidence: sole, Sources: []string{"entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// As above, with the example as the phrase: number shape 2 + two overlapping words (toget, går; spor
			// starts with the term) 2 = cue 4. The example's own source joins the sources.
			name: "example cue", q: Query{Term: "spor", Sender: "passenger", Contexts: []string{"mode-rail"},
				Phrase: "toget går fra spor 3"},
			matched: "spor",
			candidates: []oracleCandidate{
				{Concept: "quay", PreferredLabel: "spor", Text: "Spor", StandardName: "Quay", Definition: quayDefinition,
					Scope: quayScope, RuleScore: 11, RankMillis: 11000,
					Reasons: []Reason{status("preferred", 3), sender("passenger"),
						{Code: ReasonContextMatch, Points: 2}, {Code: ReasonExampleCue, Points: 4}},
					Confidence: sole, Sources: []string{"entur-examples", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// The derived standard name (standard 2) is said by the standard-vocabulary developer (+2). The
			// developer is addressed with the standard name; the Bokmål fallback "plattform" is the translation.
			name: "derived standard name", q: Query{Term: "Quay", Sender: "developer"}, matched: "quay",
			candidates: []oracleCandidate{
				{Concept: "quay", PreferredLabel: "plattform", Text: "Quay (plattform)", StandardName: "Quay",
					Definition: quayDefinition, Scope: quayScope, RuleScore: 4, RankMillis: 4000,
					Reasons: []Reason{status("standard", 2), sender("developer")}, Confidence: sole,
					Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// A close anchor's English name (standard 2). Rendered for the developer: the standard name heads and
			// the term is the gloss, so the translation "sone" is not shown.
			name: "derived English name of a close anchor", q: Query{Term: "tariff zone", Recipient: "developer"},
			matched: "tariff zone",
			candidates: []oracleCandidate{
				{Concept: "tariff-zone", PreferredLabel: "sone", Text: "TariffZone (tariff zone)",
					StandardName: "TariffZone", Scope: zoneScope, RuleScore: 2, RankMillis: 2000,
					Reasons: []Reason{status("standard", 2)}, Confidence: sole,
					Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// admitted 2 + example cue 2 (bussen, venter, ved overlap: capped at 2; holdeplassen starts with the
			// term). No phrase word is in another entry's vocabulary, so no same-domain cue.
			name: "example overlap", q: Query{Term: "holdeplass", Phrase: "bussen venter ved holdeplass"},
			matched: "holdeplass",
			candidates: []oracleCandidate{
				{Concept: "stop-place", PreferredLabel: "stoppested", Text: "Stoppested (holdeplass)",
					StandardName: "StopPlace", RuleScore: 4, RankMillis: 4000,
					Reasons:    []Reason{status("admitted", 2), {Code: ReasonExampleCue, Points: 2}},
					Confidence: sole, Sources: []string{"entur-examples", "entur-glossary", "entur-partner-docs", "netex"}},
			},
		},
		{
			// A hidden label scores 2 and is always shown as the gloss.
			name: "hidden label", q: Query{Term: "tarifsone"}, matched: "tarifsone",
			candidates: []oracleCandidate{
				{Concept: "tariff-zone", PreferredLabel: "sone", Text: "Sone (tarifsone)", StandardName: "TariffZone",
					Scope: zoneScope, RuleScore: 2, RankMillis: 2000, Reasons: []Reason{status("hidden", 2)},
					Confidence: sole, Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// The passenger says stop-place's "stopp" (2 + 2); quay's is 2. Quay's rail and water preferred labels
			// need those contexts, which neither the query nor the matched label has, so quay falls back to
			// "plattform".
			name: "shared word", q: Query{Term: "stopp", Sender: "passenger"}, matched: "stopp",
			candidates: []oracleCandidate{
				{Concept: "stop-place", PreferredLabel: "stoppested", Text: "Stoppested (stopp)", StandardName: "StopPlace",
					RuleScore: 4, RankMillis: 4000, Reasons: []Reason{status("admitted", 2), sender("passenger")},
					Confidence: Confidence{ConfidenceMedium, BasisMarginNoCue, 2},
					Sources:    []string{"entur-glossary", "entur-partner-docs", "netex"}},
			},
			alternatives: []oracleCandidate{
				{Concept: "quay", PreferredLabel: "plattform", Text: "Plattform (stopp)", StandardName: "Quay",
					Definition: quayDefinition, Scope: quayScope, RuleScore: 2, RankMillis: 2000,
					Reasons: []Reason{status("admitted", 2)}, Confidence: Confidence{ConfidenceLow, BasisAlternative, -2},
					Sources: []string{"entur-glossary", "entur-partner-docs", "netex", "transmodel"}},
			},
		},
		{
			// A word of the internal fixture only (service-journey and dated-service-journey there) is not in the
			// partner edition: a healthy empty result.
			name: "internal-only word", q: Query{Term: "tognummer"},
		},
	}
}

func toOracle(cs []Candidate) []oracleCandidate {
	out := []oracleCandidate{}
	for _, c := range cs {
		var src []string
		for _, s := range c.Sources {
			src = append(src, s.ID)
		}
		out = append(out, oracleCandidate{
			Concept: c.ConceptID, PreferredLabel: c.PreferredLabel, Text: c.Text, StandardName: c.StandardName,
			Definition: c.Definition, Scope: c.Scope, RuleScore: c.RuleScore, Observed: c.Observed,
			RankMillis: c.RankMillis, Reasons: c.Reasons, Confidence: c.Confidence, Sources: src,
		})
	}
	return out
}

// TestPartnerOracle runs the reviewed partner lookups against the committed fixture.
func TestPartnerOracle(t *testing.T) {
	e := committedPartnerEngine(t)
	for _, row := range partnerOracle() {
		t.Run(row.name, func(t *testing.T) {
			res, err := e.Lookup(row.q)
			if err != nil {
				t.Fatal(err)
			}
			if res.MatchedForm != row.matched || res.Ambiguous != row.ambiguous {
				t.Errorf("matched %q ambiguous %v, want %q %v", res.MatchedForm, res.Ambiguous, row.matched, row.ambiguous)
			}
			for _, part := range []struct {
				name      string
				got, want []oracleCandidate
			}{{"candidates", toOracle(res.Candidates), row.candidates}, {"alternatives", toOracle(res.Alternatives), row.alternatives}} {
				want := part.want
				if want == nil {
					want = []oracleCandidate{}
				}
				if !slices.EqualFunc(part.got, want, oracleEqual) {
					t.Errorf("%s\n got %+v\nwant %+v", part.name, part.got, want)
				}
			}
			if res.Snapshot.View != PartnerView || res.Snapshot.Edition != EditionPartner {
				t.Errorf("snapshot %+v", res.Snapshot)
			}
		})
	}
}

func oracleEqual(a, b oracleCandidate) bool {
	return a.Concept == b.Concept && a.PreferredLabel == b.PreferredLabel && a.Text == b.Text &&
		a.StandardName == b.StandardName && a.Definition == b.Definition && a.Scope == b.Scope &&
		a.RuleScore == b.RuleScore && a.Observed == b.Observed && a.RankMillis == b.RankMillis &&
		slices.Equal(a.Reasons, b.Reasons) && a.Confidence == b.Confidence && slices.Equal(a.Sources, b.Sources)
}
