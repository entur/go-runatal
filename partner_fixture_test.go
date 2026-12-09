package runatal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

// partnerFixture returns the small hand-built partner payload that testdata/partner/ holds. Every fact has its own
// sources, all permitted, and most facts cite other sources than their concept, so an inherited set would show.
//
//	sources       netex (open/open), transmodel (open), entur-partner-docs (partner),
//	              entur-glossary (partner/open), entur-examples (partner), entur-usage (partner)
//	perspectives  passenger, developer (standardTerm, standard vocabulary, described), operator
//	contexts      mode-rail, mode-water (described)
//	schemes       pt (described), sales
//	standards     one per anchored class, Quay with a documentation link; JourneyPattern documented and anchored by
//	              no concept, so it is a documentation pointer
//	concepts      quay, stop-place, line, service-journey (standardTerm; SJ abbreviates ServiceJourney),
//	              tariff-zone (close anchor only)
//	relations     quay broader stop-place (a later concept); line related stop-place
//	weights       sj-rute observed 600; line-rute zero
func partnerFixture() obj {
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
		"edition":              "partner",
		"sequence":             3,
		"publishedAt":          "2026-11-30T12:00:00Z",
		"rulesVersion":         "prototype-v1",
		"normalizationVersion": "nfc-casefold-v1",
		"weightPolicyVersion":  "tiebreak-v1",
		"sources": arr{
			obj{"id": "netex", "title": "NeTEx (CEN/TS 16614)", "uri": "https://netex-cen.eu/", "audience": "open", "classification": "open"},
			obj{"id": "transmodel", "title": "Transmodel (EN 12896)", "uri": "https://transmodel-cen.eu/", "audience": "open"},
			obj{"id": "entur-partner-docs", "title": "Entur partnerdokumentasjon", "uri": "https://developer.entur.org/", "audience": "partner"},
			obj{"id": "entur-glossary", "title": "Entur ordliste", "audience": "partner", "classification": "open"},
			obj{"id": "entur-examples", "title": "Entur eksempler", "audience": "partner"},
			obj{"id": "entur-usage", "title": "Partnerbruk, aggregert", "audience": "partner"},
		},
		"perspectives": arr{
			obj{"id": "passenger", "addressWith": "preferredTerm"},
			obj{"id": "developer", "addressWith": "standardTerm", "standardVocabulary": true,
				"description": "Utviklere som bruker Enturs API-er.", "sourceIDs": src("entur-partner-docs")},
			obj{"id": "operator", "addressWith": "preferredTerm"},
		},
		"contexts": arr{
			obj{"id": "mode-rail"},
			obj{"id": "mode-water", "description": "Båt og ferje.", "sourceIDs": src("entur-glossary")},
		},
		"schemes": arr{
			obj{"id": "pt", "description": "Kollektivtransport.", "sourceIDs": src("transmodel")},
			obj{"id": "sales"},
		},
		"standards": arr{
			obj{"id": "std-quay", "iri": "https://netex-cen.eu/ontology#Quay", "standard": "NeTEx", "name": "Quay",
				"english": "quay", "definition": "A place where passengers board or alight.",
				"documentation": "https://example.org/netex/Quay", "sourceIDs": src("netex")},
			obj{"id": "std-stopplace", "iri": "https://netex-cen.eu/ontology#StopPlace", "standard": "NeTEx",
				"name": "StopPlace", "english": "stop place", "sourceIDs": src("netex")},
			obj{"id": "std-line", "iri": "https://netex-cen.eu/ontology#Line", "standard": "NeTEx", "name": "Line",
				"english": "line", "sourceIDs": src("netex")},
			obj{"id": "std-sj", "iri": "https://netex-cen.eu/ontology#ServiceJourney", "standard": "NeTEx",
				"name": "ServiceJourney", "english": "service journey", "sourceIDs": src("netex")},
			obj{"id": "std-tariffzone", "iri": "https://netex-cen.eu/ontology#TariffZone", "standard": "NeTEx",
				"name": "TariffZone", "english": "tariff zone", "sourceIDs": src("netex", "transmodel")},
			obj{"id": "std-journeypattern", "iri": "https://netex-cen.eu/ontology#JourneyPattern", "standard": "NeTEx",
				"name": "JourneyPattern", "documentation": "https://example.org/netex/JourneyPattern",
				"sourceIDs": src("entur-partner-docs", "netex")},
		},
		"concepts": arr{
			obj{
				"id": "quay", "scheme": "pt", "sourceIDs": src("netex", "entur-partner-docs"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{
					obj{"id": "quay-nb", "form": "plattform", "language": "nb", "sourceIDs": src("entur-glossary")},
					obj{"id": "quay-en", "form": "platform", "language": "en", "sourceIDs": src("entur-partner-docs")},
				},
				"labels": arr{
					obj{"id": "quay-spor", "form": "spor", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"passenger"}, "contexts": arr{"mode-rail"}, "sourceIDs": src("entur-partner-docs"),
						"examples": arr{obj{"id": "quay-spor-x1", "text": "toget går fra spor 3", "sourceIDs": src("entur-examples")}}},
					obj{"id": "quay-kai", "form": "kai", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"passenger"}, "contexts": arr{"mode-water"}, "sourceIDs": src("entur-partner-docs")},
					obj{"id": "quay-stopp", "form": "stopp", "language": "nb", "kind": "alternative", "sourceIDs": src("entur-glossary")},
				},
				"definitions": arr{obj{"language": "nb", "text": "Et avgrenset sted der passasjerer går på eller av.",
					"sourceIDs": src("transmodel")}},
				"scopeNotes": arr{obj{"language": "nb", "text": "Brukes om plattform, spor og kai.",
					"sourceIDs": src("entur-partner-docs")}},
				"anchors":   arr{obj{"standardID": "std-quay", "kind": "exact", "sourceIDs": src("entur-partner-docs")}},
				"relations": arr{obj{"kind": "broader", "targetID": "stop-place", "sourceIDs": src("transmodel")}},
			},
			obj{
				"id": "stop-place", "scheme": "pt", "sourceIDs": src("netex"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "sp-nb", "form": "stoppested", "language": "nb", "sourceIDs": src("entur-glossary")}},
				"labels": arr{
					obj{"id": "sp-holdeplass", "form": "holdeplass", "language": "nb", "kind": "alternative",
						"sourceIDs": src("entur-glossary"),
						"examples": arr{obj{"id": "sp-holdeplass-x1", "text": "bussen venter ved holdeplassen",
							"sourceIDs": src("entur-examples")}}},
					obj{"id": "sp-stopp", "form": "stopp", "language": "nb", "kind": "alternative",
						"perspectives": arr{"passenger"}, "sourceIDs": src("entur-partner-docs")},
				},
				"anchors": arr{obj{"standardID": "std-stopplace", "kind": "exact", "sourceIDs": src("entur-partner-docs")}},
			},
			obj{
				"id": "line", "scheme": "pt", "sourceIDs": src("transmodel"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "line-nb", "form": "linje", "language": "nb", "sourceIDs": src("entur-glossary")}},
				"labels": arr{obj{"id": "line-rute", "form": "rute", "language": "nb", "kind": "alternative",
					"perspectives": arr{"passenger"}, "sourceIDs": src("entur-partner-docs")}},
				"definitions": arr{obj{"language": "nb", "text": "En gruppe ruter som markedsføres under ett nummer.",
					"sourceIDs": src("transmodel")}},
				"anchors":   arr{obj{"standardID": "std-line", "kind": "exact", "sourceIDs": src("entur-partner-docs")}},
				"relations": arr{obj{"kind": "related", "targetID": "stop-place", "sourceIDs": src("transmodel")}},
			},
			obj{
				"id": "service-journey", "scheme": "pt", "sourceIDs": src("transmodel"), "renderingMode": "standardTerm",
				"preferredLabels": arr{obj{"id": "sj-nb", "form": "avgang", "language": "nb", "sourceIDs": src("entur-glossary")}},
				"labels": arr{
					obj{"id": "sj-rute", "form": "rute", "language": "nb", "kind": "alternative", "sourceIDs": src("entur-partner-docs")},
					obj{"id": "sj-tur", "form": "tur", "language": "nb", "kind": "alternative", "sourceIDs": src("entur-partner-docs")},
					obj{"id": "sj-abbr", "form": "SJ", "kind": "alternative", "abbreviationOf": "ServiceJourney",
						"perspectives": arr{"developer"}, "sourceIDs": src("entur-glossary")},
				},
				"anchors": arr{obj{"standardID": "std-sj", "kind": "exact", "sourceIDs": src("entur-partner-docs")}},
			},
			obj{
				"id": "tariff-zone", "scheme": "sales", "sourceIDs": src("entur-partner-docs"), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "zone-nb", "form": "sone", "language": "nb", "sourceIDs": src("entur-glossary")}},
				"labels": arr{
					obj{"id": "zone-takstsone", "form": "takstsone", "language": "nb", "kind": "alternative", "sourceIDs": src("entur-glossary")},
					obj{"id": "zone-tarifsone", "form": "tarifsone", "language": "nb", "kind": "hidden", "sourceIDs": src("entur-partner-docs")},
				},
				"scopeNotes": arr{obj{"text": "Gjelder billettpris, ikke geografi alene.", "sourceIDs": src("entur-partner-docs")}},
				"anchors":    arr{obj{"standardID": "std-tariffzone", "kind": "close", "sourceIDs": src("entur-partner-docs")}},
			},
		},
		"weights": arr{
			obj{"entryID": "sj-rute", "observed": 600, "asOf": "2026-11-29T00:00:00Z", "sourceIDs": src("entur-usage")},
			obj{"entryID": "line-rute", "asOf": "2026-11-29T00:00:00Z", "sourceIDs": src("entur-usage")},
		},
	}
}

// partnerManifestFor returns a partner manifest for payload bytes with the fixture's header.
func partnerManifestFor(body []byte) Manifest {
	sum := sha256.Sum256(body)
	return Manifest{
		SchemaMajor:          1,
		SchemaMinor:          2,
		RequiredCapabilities: []string{},
		Edition:              EditionPartner,
		Sequence:             3,
		Object:               "partner/v1/snapshots/3.json",
		Bytes:                int64(len(body)),
		SHA256:               hex.EncodeToString(sum[:]),
		PublishedAt:          time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
	}
}

func loadPartnerBytes(body []byte) (*Engine, error) {
	return Load(bytes.NewReader(body), partnerManifestFor(body), LoadOptions{View: PartnerView})
}

func mustLoadPartner(t testing.TB, p obj) *Engine {
	t.Helper()
	e, err := loadPartnerBytes(marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func loadWith(body []byte, m Manifest, v View) (*Engine, error) {
	return Load(bytes.NewReader(body), m, LoadOptions{View: v})
}
