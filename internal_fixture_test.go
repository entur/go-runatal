package runatal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// updateInternalFixture rewrites testdata/internal/ from internalFixture:
//
//	go test -run TestInternalFixtureFiles -update-internal-fixture
var updateInternalFixture = flag.Bool("update-internal-fixture", false, "rewrite testdata/internal from internalFixture")

const internalDir = "testdata/internal"

// Header of the internal fixture, repeated by its manifest.
const (
	internalSequence    = 5
	internalPublishedAt = "2026-11-30T09:00:00Z"
)

// internalFixture returns the small hand-built internal payload that testdata/internal/ holds. Its words are
// ordinary Norwegian and English public-transport words, and its sources are public standards, the public developer
// documentation, example.org pages or made-up internal sources without a URI. Some facts cite their own sources and
// some omit them and inherit from the containing record, as the internal edition allows. It is a schema 1.2 payload.
//
//	sources       netex (open/open), transmodel (open), entur-developer (open), example-glossary (partner/open),
//	              example-internal-notes, example-support-notes, example-usage, example-editorial (internal)
//	perspectives  passenger, customer-service, developer (standardTerm, standard vocabulary, described), planner,
//	              sales, finance, operator, entur-internal (described)
//	contexts      mode-rail, mode-bus, mode-water (described), mode-tram, mode-air, format-netex (described),
//	              format-siri, format-gtfs
//	schemes       pt (described), sales (described without sources)
//	standards     one per anchored class, Quay with a documentation link; JourneyPattern documented and anchored by
//	              no concept, so it is a documentation pointer
//	concepts      quay, stop-place, line, service-journey (standardTerm), dated-service-journey (standardTerm),
//	              replacement-journey (related anchor only), ticket (no anchor), tariff-zone (close anchor only),
//	              booking-area
//	relations     quay broader stop-place (unsourced: loads, not shown); line related service-journey (a later
//	              concept); service-journey related dated-service-journey and dated-service-journey broader
//	              service-journey (a cycle); replacement-journey broader and related service-journey (both kinds)
//	weights       sj-rute observed 600; line-rute editorial 200; quay-kai zero, without sources
//
// The words the tests rely on:
//
//	plattform, spor, kai   quay: the preferred label, and preferred labels for passengers in mode-rail and mode-water
//	NSR:Quay               quay: a hidden label of developers
//	rute (ruta)            line (customer-service, passenger; an example with a number) and service-journey
//	                       (passenger): a tie for passengers
//	tognummer              service-journey (operator, planner) and dated-service-journey (no perspective)
//	datert avgang          dated-service-journey: standardTerm rendering with a definition and a scope note
//	DSJ                    dated-service-journey: an abbreviation of DatedServiceJourney, of developer and
//	                       entur-internal
//	buss for tog           replacement-journey: preferred for passengers in mode-rail; the fallback is
//	                       erstatningsavgang
//	billett (billetten)    ticket: preferred for passengers, with an example that "jeg finner ikke billetten" cues
//	sone (soner)           tariff-zone, in the sales scheme with ticket
//	tariff zone            tariff-zone: the English name of its close anchor
//	bestillingsområde      booking-area
//	JourneyPattern         no concept: a documentation pointer
func internalFixture() obj {
	src := func(ids ...string) arr {
		out := arr{}
		for _, id := range ids {
			out = append(out, id)
		}
		return out
	}
	return obj{
		"schemaMajor":          1,
		"schemaMinor":          2,
		"requiredCapabilities": arr{},
		"edition":              "internal",
		"sequence":             internalSequence,
		"publishedAt":          internalPublishedAt,
		"rulesVersion":         "prototype-v1",
		"normalizationVersion": "nfc-casefold-v1",
		"weightPolicyVersion":  "tiebreak-v1",
		"sources": arr{
			obj{"id": "netex", "title": "NeTEx (CEN/TS 16614)", "uri": "https://netex-cen.eu/", "audience": "open", "classification": "open"},
			obj{"id": "transmodel", "title": "Transmodel (EN 12896)", "uri": "https://transmodel-cen.eu/", "audience": "open"},
			obj{"id": "entur-developer", "title": "Entur utviklerdokumentasjon", "uri": "https://developer.entur.org/", "audience": "open"},
			obj{"id": "example-glossary", "title": "Eksempelordliste for kollektivtrafikk", "uri": "https://example.org/ordliste",
				"audience": "partner", "classification": "open"},
			obj{"id": "example-internal-notes", "title": "Interne arbeidsnotater (eksempel)", "audience": "internal",
				"classification": "internal"},
			obj{"id": "example-support-notes", "title": "Ordbruk i kundeservice (eksempel)", "audience": "internal"},
			obj{"id": "example-usage", "title": "Observert ordbruk, aggregert (eksempel)", "audience": "internal"},
			obj{"id": "example-editorial", "title": "Redaksjonell vekting (eksempel)", "audience": "internal",
				"classification": "internal"},
		},
		"perspectives": arr{
			obj{"id": "passenger", "addressWith": "preferredTerm"},
			obj{"id": "customer-service", "addressWith": "preferredTerm"},
			obj{"id": "developer", "addressWith": "standardTerm", "standardVocabulary": true,
				"description": "Utviklere som bruker åpne data og API-er.", "sourceIDs": src("entur-developer")},
			obj{"id": "planner", "addressWith": "preferredTerm"},
			obj{"id": "sales", "addressWith": "preferredTerm"},
			obj{"id": "finance", "addressWith": "preferredTerm"},
			obj{"id": "operator", "addressWith": "preferredTerm"},
			obj{"id": "entur-internal", "addressWith": "preferredTerm", "description": "Ansatte som skriver til hverandre.",
				"sourceIDs": src("example-internal-notes")},
		},
		"contexts": arr{
			obj{"id": "mode-rail"},
			obj{"id": "mode-bus"},
			obj{"id": "mode-water", "description": "Båt og ferje.", "sourceIDs": src("example-glossary")},
			obj{"id": "mode-tram"},
			obj{"id": "mode-air"},
			obj{"id": "format-netex", "description": "Data i NeTEx-formatet.", "sourceIDs": src("netex")},
			obj{"id": "format-siri"},
			obj{"id": "format-gtfs"},
		},
		"schemes": arr{
			obj{"id": "pt", "description": "Kollektivtransport: steder, linjer og avganger.", "sourceIDs": src("transmodel")},
			obj{"id": "sales", "description": "Billetter, priser og soner."},
		},
		"standards": arr{
			obj{"id": "std-quay", "iri": "https://netex-cen.eu/ontology#Quay", "standard": "NeTEx", "name": "Quay",
				"english": "quay", "definition": "A place where passengers board or alight from vehicles.",
				"documentation": "https://example.org/netex/Quay", "sourceIDs": src("netex")},
			obj{"id": "std-stopplace", "iri": "https://netex-cen.eu/ontology#StopPlace", "standard": "NeTEx",
				"name": "StopPlace", "english": "stop place", "sourceIDs": src("netex")},
			obj{"id": "std-line", "iri": "https://netex-cen.eu/ontology#Line", "standard": "NeTEx", "name": "Line",
				"english": "line", "sourceIDs": src("netex")},
			obj{"id": "std-sj", "iri": "https://netex-cen.eu/ontology#ServiceJourney", "standard": "NeTEx",
				"name": "ServiceJourney", "english": "service journey", "sourceIDs": src("netex", "transmodel")},
			obj{"id": "std-dsj", "iri": "https://netex-cen.eu/ontology#DatedServiceJourney", "standard": "NeTEx",
				"name": "DatedServiceJourney", "english": "dated service journey", "sourceIDs": src("netex", "transmodel")},
			obj{"id": "std-tariffzone", "iri": "https://netex-cen.eu/ontology#TariffZone", "standard": "NeTEx",
				"name": "TariffZone", "english": "tariff zone", "sourceIDs": src("netex")},
			obj{"id": "std-journeypattern", "iri": "https://netex-cen.eu/ontology#JourneyPattern", "standard": "NeTEx",
				"name": "JourneyPattern", "documentation": "https://example.org/netex/JourneyPattern?view=class&lang=en",
				"sourceIDs": src("netex", "transmodel")},
		},
		"concepts": arr{
			obj{
				"id": "quay", "scheme": "pt", "sourceIDs": src("netex", "example-glossary"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{
					obj{"id": "quay-nb", "form": "plattform", "language": "nb"},
					obj{"id": "quay-en", "form": "platform", "language": "en", "sourceIDs": src("entur-developer")},
				},
				"labels": arr{
					obj{"id": "quay-kai", "form": "kai", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"passenger"}, "contexts": arr{"mode-water"}},
					obj{"id": "quay-spor", "form": "spor", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"customer-service", "passenger"}, "contexts": arr{"mode-rail"},
						"sourceIDs": src("example-glossary"),
						"examples":  arr{obj{"id": "quay-spor-x1", "text": "toget går fra spor 3"}}},
					obj{"id": "quay-nsr", "form": "NSR:Quay", "kind": "hidden", "perspectives": arr{"developer"},
						"sourceIDs": src("entur-developer")},
				},
				"definitions": arr{obj{"language": "nb", "text": "Et avgrenset sted der passasjerer går på eller av et kjøretøy.",
					"sourceIDs": src("transmodel")}},
				"scopeNotes": arr{obj{"language": "nb", "text": "Heter spor på jernbanen og kai der båten legger til."}},
				"anchors":    arr{obj{"standardID": "std-quay", "kind": "exact"}},
				"relations":  arr{obj{"kind": "broader", "targetID": "stop-place"}},
			},
			obj{
				"id": "stop-place", "scheme": "pt", "sourceIDs": src("netex"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "sp-nb", "form": "stoppested", "language": "nb"}},
				"labels": arr{obj{"id": "sp-holdeplass", "form": "holdeplass", "language": "nb", "kind": "alternative",
					"perspectives": arr{"passenger"}, "contexts": arr{"mode-bus", "mode-tram"}, "sourceIDs": src("example-glossary")}},
				"anchors": arr{obj{"standardID": "std-stopplace", "kind": "exact"}},
			},
			obj{
				"id": "line", "scheme": "pt", "sourceIDs": src("transmodel", "example-glossary"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "line-nb", "form": "linje", "language": "nb"}},
				"labels": arr{
					obj{"id": "line-rute", "form": "rute", "language": "nb", "kind": "alternative",
						"perspectives": arr{"customer-service", "passenger"}, "sourceIDs": src("example-glossary"),
						"examples": arr{obj{"id": "line-rute-x1", "text": "rute 31 går hver halvtime",
							"sourceIDs": src("example-support-notes")}}},
					obj{"id": "line-route", "form": "route", "language": "en", "kind": "alternative",
						"perspectives": arr{"developer"}, "contexts": arr{"format-gtfs"}, "sourceIDs": src("entur-developer")},
				},
				"definitions": arr{obj{"language": "nb", "text": "En gruppe ruter som markedsføres under samme navn eller nummer.",
					"sourceIDs": src("transmodel")}},
				"anchors":   arr{obj{"standardID": "std-line", "kind": "exact"}},
				"relations": arr{obj{"kind": "related", "targetID": "service-journey", "sourceIDs": src("example-glossary")}},
			},
			obj{
				"id": "service-journey", "scheme": "pt", "sourceIDs": src("transmodel"), "renderingMode": "standardTerm",
				"preferredLabels": arr{obj{"id": "sj-nb", "form": "avgang", "language": "nb", "sourceIDs": src("example-glossary")}},
				"labels": arr{
					obj{"id": "sj-rute", "form": "rute", "language": "nb", "kind": "alternative",
						"perspectives": arr{"passenger"}, "sourceIDs": src("example-support-notes")},
					obj{"id": "sj-tur", "form": "tur", "language": "nb", "kind": "alternative", "perspectives": arr{"operator", "planner"}},
					obj{"id": "sj-tognummer", "form": "tognummer", "language": "nb", "kind": "alternative",
						"perspectives": arr{"operator", "planner"}},
				},
				"anchors":   arr{obj{"standardID": "std-sj", "kind": "exact", "sourceIDs": src("entur-developer")}},
				"relations": arr{obj{"kind": "related", "targetID": "dated-service-journey", "sourceIDs": src("transmodel")}},
			},
			obj{
				"id": "dated-service-journey", "scheme": "pt", "sourceIDs": src("netex", "transmodel", "example-internal-notes"),
				"renderingMode":   "standardTerm",
				"preferredLabels": arr{obj{"id": "dsj-nb", "form": "datert avgang", "language": "nb"}},
				"labels": arr{
					obj{"id": "dsj-tognummer", "form": "tognummer", "language": "nb", "kind": "alternative",
						"sourceIDs": src("example-internal-notes")},
					obj{"id": "dsj-abbr", "form": "DSJ", "kind": "alternative", "abbreviationOf": "DatedServiceJourney",
						"perspectives": arr{"developer", "entur-internal"}},
				},
				"definitions": arr{obj{"language": "nb", "text": "En avgang på én bestemt driftsdag.", "sourceIDs": src("transmodel")}},
				"scopeNotes": arr{obj{"language": "nb", "text": "Brukes når en avgang må skilles fra samme avgang andre dager.",
					"sourceIDs": src("example-internal-notes")}},
				"anchors":   arr{obj{"standardID": "std-dsj", "kind": "exact", "sourceIDs": src("entur-developer")}},
				"relations": arr{obj{"kind": "broader", "targetID": "service-journey", "sourceIDs": src("transmodel")}},
			},
			obj{
				"id": "replacement-journey", "scheme": "pt", "sourceIDs": src("example-internal-notes"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "rj-nb", "form": "erstatningsavgang", "language": "nb"}},
				"labels": arr{
					obj{"id": "rj-bft", "form": "buss for tog", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"customer-service", "passenger"}, "contexts": arr{"mode-rail"},
						"sourceIDs": src("example-glossary")},
					obj{"id": "rj-tur", "form": "erstatningstur", "language": "nb", "kind": "alternative",
						"perspectives": arr{"operator", "planner"}},
				},
				"definitions": arr{obj{"language": "nb",
					"text": "En avgang som erstatter en innstilt avgang, ofte med et annet transportmiddel."}},
				"anchors": arr{obj{"standardID": "std-sj", "kind": "related"}},
				"relations": arr{
					obj{"kind": "broader", "targetID": "service-journey", "sourceIDs": src("example-internal-notes")},
					obj{"kind": "related", "targetID": "service-journey", "sourceIDs": src("transmodel")},
				},
			},
			obj{
				"id": "ticket", "scheme": "sales", "sourceIDs": src("example-glossary"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{
					obj{"id": "ticket-nb", "form": "reisebevis", "language": "nb"},
					obj{"id": "ticket-en", "form": "ticket", "language": "en", "sourceIDs": src("entur-developer")},
				},
				"labels": arr{obj{"id": "ticket-billett", "form": "billett", "language": "nb", "kind": "alternative",
					"status": "preferred", "perspectives": arr{"customer-service", "passenger", "sales"},
					"examples": arr{obj{"id": "ticket-billett-x1", "text": "jeg finner ikke billetten i appen",
						"sourceIDs": src("example-support-notes")}}}},
				"definitions": arr{obj{"language": "nb", "text": "Et bevis på at en reise er betalt."}},
			},
			obj{
				"id": "tariff-zone", "scheme": "sales", "sourceIDs": src("netex"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "zone-nb", "form": "sone", "language": "nb", "sourceIDs": src("example-glossary")}},
				"labels": arr{obj{"id": "zone-takstsone", "form": "takstsone", "language": "nb", "kind": "alternative",
					"perspectives": arr{"finance", "sales"}}},
				"scopeNotes": arr{obj{"text": "Bestemmer prisen, ikke bare hvor reisen går."}},
				"anchors":    arr{obj{"standardID": "std-tariffzone", "kind": "close"}},
			},
			obj{
				"id": "booking-area", "scheme": "pt", "sourceIDs": src("entur-developer"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "ba-nb", "form": "bestillingsområde", "language": "nb"}},
				"definitions":     arr{obj{"language": "nb", "text": "Et område der en tur må bestilles før den kjøres."}},
			},
		},
		"weights": arr{
			obj{"entryID": "sj-rute", "observed": 600, "asOf": "2026-11-29T00:00:00Z", "sourceIDs": src("example-usage")},
			obj{"entryID": "line-rute", "editorial": 200, "asOf": "2026-11-29T00:00:00Z", "sourceIDs": src("example-editorial")},
			obj{"entryID": "quay-kai", "asOf": "2026-11-29T00:00:00Z"},
		},
	}
}

// internalManifestFor returns the internal fixture's manifest for payload bytes. Like a publisher's, its object is
// the payload's content-addressed key.
func internalManifestFor(t testing.TB, body []byte) Manifest {
	t.Helper()
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	object, err := SnapshotKey(EditionInternal, digest)
	if err != nil {
		t.Fatal(err)
	}
	published, err := time.Parse(time.RFC3339, internalPublishedAt)
	if err != nil {
		t.Fatal(err)
	}
	return Manifest{
		SchemaMajor:          1,
		SchemaMinor:          2,
		RequiredCapabilities: []string{},
		Edition:              EditionInternal,
		Sequence:             internalSequence,
		Object:               object,
		Bytes:                int64(len(body)),
		SHA256:               digest,
		PublishedAt:          published,
	}
}

// internalFixtureFiles returns the committed form of the internal fixture: the indented payload and its manifest.
func internalFixtureFiles(t testing.TB) (manifest, payload []byte) {
	t.Helper()
	payload, err := json.Marshal(internalFixture(), json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	payload = append(payload, '\n')
	m := internalManifestFor(t, payload)
	manifest, err = json.Marshal(obj{
		"schemaMajor": m.SchemaMajor, "schemaMinor": m.SchemaMinor, "requiredCapabilities": arr{},
		"edition": string(m.Edition), "sequence": m.Sequence, "object": m.Object, "bytes": m.Bytes, "sha256": m.SHA256,
		"publishedAt": internalPublishedAt,
	}, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	return append(manifest, '\n'), payload
}

// TestInternalFixtureFiles checks that testdata/internal/ is exactly what internalFixture produces, so the committed
// fixture is never edited by hand, and that its manifest names the payload by its content-addressed key.
func TestInternalFixtureFiles(t *testing.T) {
	manifest, payload := internalFixtureFiles(t)
	files := map[string][]byte{"manifest.json": manifest, "snapshot.json": payload}
	for name, want := range files {
		path := filepath.Join(internalDir, name)
		if *updateInternalFixture {
			if err := os.MkdirAll(internalDir, 0o750); err != nil {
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
			t.Errorf("%s differs from internalFixture; regenerate with -update-internal-fixture", path)
		}
	}
	m, err := DecodeManifest(bytes.NewReader(manifest))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	if want := "internal/v1/snapshots/" + hex.EncodeToString(sum[:]) + ".json"; m.Object != want {
		t.Fatalf("manifest object %q, want %q", m.Object, want)
	}
}

// TestFixtureSourcesArePublic guards both committed fixtures for a public repository: a source URI points only at
// a public standard, the public developer documentation or example.org, and a source that is not open or for
// partners has no URI.
func TestFixtureSourcesArePublic(t *testing.T) {
	allowed := []string{"https://netex-cen.eu/", "https://transmodel-cen.eu/", "https://developer.entur.org/", "https://example.org/"}
	for name, p := range map[string]obj{"internal": internalFixture(), "partner": partnerFixture()} {
		for _, s := range p["sources"].(arr) {
			s := s.(obj)
			uri, hasURI := s["uri"].(string)
			public := s["audience"] == "open" || s["audience"] == "partner"
			switch {
			case hasURI && !public:
				t.Errorf("%s source %s has audience %v and a URI", name, s["id"], s["audience"])
			case hasURI && !hasAnyPrefix(uri, allowed):
				t.Errorf("%s source %s has the URI %s", name, s["id"], uri)
			}
		}
	}
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// internalEngine loads testdata/internal/ once per test binary, as a host would: DecodeManifest, then Load with
// InternalView.
var internalEngine = sync.OnceValues(func() (*Engine, error) {
	mb, err := os.ReadFile(filepath.Join(internalDir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	m, err := DecodeManifest(bytes.NewReader(mb))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(internalDir, "snapshot.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Load(f, m, LoadOptions{View: InternalView})
})

// mustInternal returns the engine of the committed internal fixture. Tests share it: it is immutable.
func mustInternal(t testing.TB) *Engine {
	t.Helper()
	e, err := internalEngine()
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// internalOracle is the reviewed expectation for a few lookups on the internal fixture that no other test checks in
// full: inherited and internal-only sources, both weight kinds, a close anchor's English name and an internal-only
// perspective. It was derived by hand from the prototype-v1 rules (doc/contract.adoc, "Engine and scoring") and
// internalFixture, not by running the engine; each row notes the derivation.
func internalOracle() []oracleRow {
	sole := Confidence{ConfidenceMedium, BasisSoleReferent, 0}
	ambiguous := Confidence{ConfidenceLow, BasisAmbiguous, 0}
	return []oracleRow{
		{
			// ruta lemmatises to rute. The passenger says both "rute" labels: admitted 2 + sender 2 each, a tie. The
			// phrase has no number and no word of the examples, and no other word of the vocabulary. The weights
			// only order the tie: service-journey observed 600 (+144), line editorial 200 (+50). Each weight's own
			// source joins its candidate's sources. service-journey has no preferred label for the passenger, so
			// it renders its standard name with the term as the gloss. line falls back to its Bokmål preferred
			// label, which inherits the concept's sources, as its anchor association does.
			name: "tie ordered by weights", q: Query{Term: "ruta", Sender: "passenger", Phrase: "ruta mi er forsinket"},
			matched: "rute", ambiguous: true,
			candidates: []oracleCandidate{
				{Concept: "service-journey", PreferredLabel: "ServiceJourney", Text: "ServiceJourney (rute)",
					StandardName: "ServiceJourney", RuleScore: 4, Observed: 600, RankMillis: 4144,
					Reasons: []Reason{status("admitted", 2), sender("passenger")}, Confidence: ambiguous,
					Sources: []string{"entur-developer", "example-support-notes", "example-usage", "netex", "transmodel"}},
				{Concept: "line", PreferredLabel: "linje", Text: "Linje (rute)", StandardName: "Line",
					Definition: "En gruppe ruter som markedsføres under samme navn eller nummer.", RuleScore: 4, RankMillis: 4050,
					Reasons: []Reason{status("admitted", 2), sender("passenger")}, Confidence: ambiguous,
					Sources: []string{"example-editorial", "example-glossary", "netex", "transmodel"}},
			},
		},
		{
			// The English name of tariff-zone's close anchor (standard 2; no sender). Rendered for the developer:
			// the standard name heads and the term is the gloss, so the translation "sone" is not shown, but "sone"
			// is the preferred label. The scope note has no language and inherits the concept's netex.
			name: "derived English name of a close anchor", q: Query{Term: "tariff zone", Recipient: "developer"},
			matched: "tariff zone",
			candidates: []oracleCandidate{
				{Concept: "tariff-zone", PreferredLabel: "sone", Text: "TariffZone (tariff zone)", StandardName: "TariffZone",
					Scope: "Bestemmer prisen, ikke bare hvor reisen går.", RuleScore: 2, RankMillis: 2000,
					Reasons: []Reason{status("standard", 2)}, Confidence: sole, Sources: []string{"example-glossary", "netex"}},
			},
		},
		{
			// An internal-only perspective says the abbreviation (admitted 2 + sender 2). entur-internal has no
			// preferred label here, so dated-service-journey renders its standard name with the term as the gloss.
			// The label inherits the concept's sources, the internal notes among them.
			name: "internal-only perspective", q: Query{Term: "DSJ", Sender: "entur-internal"}, matched: "dsj",
			candidates: []oracleCandidate{
				{Concept: "dated-service-journey", PreferredLabel: "DatedServiceJourney", Text: "DatedServiceJourney (DSJ)",
					StandardName: "DatedServiceJourney", Definition: "En avgang på én bestemt driftsdag.",
					Scope: "Brukes når en avgang må skilles fra samme avgang andre dager.", RuleScore: 4, RankMillis: 4000,
					Reasons: []Reason{status("admitted", 2), sender("entur-internal")}, Confidence: sole,
					Sources: []string{"entur-developer", "example-internal-notes", "netex", "transmodel"}},
			},
		},
	}
}

// TestInternalOracle runs the reviewed internal lookups against the committed fixture.
func TestInternalOracle(t *testing.T) {
	e := mustInternal(t)
	for _, row := range internalOracle() {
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
			if res.Snapshot.View != InternalView || res.Snapshot.Edition != EditionInternal || res.Snapshot.Sequence != internalSequence {
				t.Errorf("snapshot %+v", res.Snapshot)
			}
		})
	}
}
