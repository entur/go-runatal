package runatal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"testing"
	"time"
)

// obj and arr keep hand-written test payloads short.
type (
	obj = map[string]any
	arr = []any
)

// testPayload returns a small valid internal payload: two concepts that share the word "stopp" and a third that
// shares the first one's exact anchor.
func testPayload() obj {
	return obj{
		"schemaMajor":          1,
		"schemaMinor":          0,
		"requiredCapabilities": arr{},
		"edition":              "internal",
		"sequence":             7,
		"publishedAt":          "2026-11-30T10:00:00Z",
		"rulesVersion":         "prototype-v1",
		"normalizationVersion": "nfc-casefold-v1",
		"weightPolicyVersion":  "tiebreak-v1",
		"sources": arr{
			obj{"id": "src-a", "title": "Source A", "uri": "https://example.org/a", "audience": "partner"},
			obj{"id": "src-b", "title": "Source B", "audience": "internal", "classification": "internal"},
		},
		"perspectives": arr{
			obj{"id": "passenger", "addressWith": "preferredTerm"},
			obj{"id": "developer", "addressWith": "standardTerm", "standardVocabulary": true},
		},
		"contexts": arr{obj{"id": "mode-rail"}, obj{"id": "mode-bus"}},
		"schemes":  arr{obj{"id": "pt"}},
		"standards": arr{
			obj{"id": "std-quay", "iri": "https://netex-cen.eu/ontology#Quay", "standard": "NeTEx", "name": "Quay",
				"english": "quay", "sourceIDs": arr{"src-a"}},
		},
		"concepts": arr{
			obj{
				"id": "quay", "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "quay-nb", "form": "plattform", "language": "nb"}},
				"labels": arr{
					obj{"id": "quay-spor", "form": "spor", "language": "nb", "kind": "alternative", "status": "preferred",
						"perspectives": arr{"passenger"}, "contexts": arr{"mode-rail"},
						"examples": arr{obj{"id": "quay-spor-x1", "text": "toget går fra spor 3"}}},
					obj{"id": "quay-stopp", "form": "stopp", "language": "nb", "kind": "alternative"},
				},
				"definitions": arr{obj{"language": "nb", "text": "Et sted der passasjerer går om bord.", "sourceIDs": arr{"src-b"}}},
				"anchors":     arr{obj{"standardID": "std-quay", "kind": "exact"}},
			},
			obj{
				"id": "stop-place", "scheme": "pt", "sourceIDs": arr{"src-b"}, "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "sp-nb", "form": "stoppested", "language": "nb"}},
				"labels": arr{
					obj{"id": "sp-stopp", "form": "stopp", "language": "nb", "kind": "alternative", "perspectives": arr{"passenger"}},
				},
				"relations": arr{obj{"kind": "related", "targetID": "quay"}},
			},
			obj{
				"id": "quay-copy", "scheme": "pt", "sourceIDs": arr{"src-b"}, "renderingMode": "standardTerm",
				"preferredLabels": arr{obj{"id": "qc-nb", "form": "kaiplass", "language": "nb"}},
				"anchors":         arr{obj{"standardID": "std-quay", "kind": "exact"}},
			},
		},
	}
}

func marshal(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// manifestFor returns a manifest matching payload bytes and the header of p.
func manifestFor(body []byte) Manifest {
	sum := sha256.Sum256(body)
	return Manifest{
		SchemaMajor:          1,
		RequiredCapabilities: []string{},
		Edition:              EditionInternal,
		Sequence:             7,
		Object:               "internal/v1/snapshots/x.json",
		Bytes:                int64(len(body)),
		SHA256:               hex.EncodeToString(sum[:]),
		PublishedAt:          time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC),
	}
}

func loadBytes(body []byte) (*Engine, error) {
	return Load(bytes.NewReader(body), manifestFor(body), LoadOptions{View: InternalView})
}

func mustLoad(t testing.TB, p obj) *Engine {
	t.Helper()
	e, err := loadBytes(marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

// concepts returns the concept list of a test payload for in-place edits.
func concepts(p obj) arr { return p["concepts"].(arr) }

func conceptAt(p obj, i int) obj { return concepts(p)[i].(obj) }

func ids(cs []Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.ConceptID)
	}
	return out
}

// loadMinor1 loads p as a schema 1.1 internal payload.
func loadMinor1(t testing.TB, p obj) (*Engine, error) {
	t.Helper()
	return loadMinor(t, p, 1)
}

// loadMinor loads p as a schema 1.minor internal payload.
func loadMinor(t testing.TB, p obj, minor int) (*Engine, error) {
	t.Helper()
	p["schemaMinor"] = minor
	body := marshal(t, p)
	m := manifestFor(body)
	m.SchemaMinor = minor
	return Load(bytes.NewReader(body), m, LoadOptions{View: InternalView})
}

func mustLoadMinor1(t testing.TB, p obj) *Engine {
	t.Helper()
	e, err := loadMinor1(t, p)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// documented returns a standard bundle with a name and a documentation link, sourced by src-b.
func documented(id, scheme, name string) obj {
	return obj{"id": id, "iri": "https://example.org/" + scheme + "#" + id, "standard": scheme, "name": name,
		"documentation": "https://example.org/doc/" + id, "sourceIDs": arr{"src-b"}}
}

func addStandards(p obj, s ...any) { p["standards"] = append(p["standards"].(arr), s...) }

// withRules sets the payload's rules profile, so that the same entries can be loaded under both profiles.
func withRules(p obj, rules string) obj {
	p["rulesVersion"] = rules
	return p
}

// conceptWith returns a concept in scheme pt sourced by src-a, with one Bokmål preferred label and the given labels.
func conceptWith(id, pref string, labels ...any) obj {
	return obj{"id": id, "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
		"preferredLabels": arr{obj{"id": id + "-nb", "form": pref, "language": "nb"}}, "labels": labels}
}

// labelOf returns an alternative label of form with the given extra fields.
func labelOf(id, form string, fields obj) obj {
	l := obj{"id": id, "form": form, "language": "nb", "kind": "alternative"}
	for k, v := range fields {
		l[k] = v
	}
	return l
}
