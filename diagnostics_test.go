package runatal

import (
	"bytes"
	"strings"
	"testing"
)

// canary marks payload values that must never appear in an error.
const canary = "CANARYzq7"

// numericCanary is a canary for numeric fields, which the JSON packages quote in their errors.
const numericCanary = "987654321987654321987654321"

// diagnosticCase breaks one recognised field of a payload with a value that contains the canary. The error must
// match want, name path and not quote the value.
type diagnosticCase struct {
	name string
	edit func(p obj)
	want error
	path string
}

func diagnosticCases() []diagnosticCase {
	c := func(i int) func(p obj) obj { return func(p obj) obj { return conceptAt(p, i) } }
	label := func(i int) func(p obj) obj { return func(p obj) obj { return c(0)(p)["labels"].(arr)[i].(obj) } }
	set := func(path func(p obj) obj, k string, v any) func(p obj) { return func(p obj) { path(p)[k] = v } }
	root := func(p obj) obj { return p }
	source := func(i int) func(p obj) obj { return func(p obj) obj { return p["sources"].(arr)[i].(obj) } }
	standard := func(p obj) obj { return p["standards"].(arr)[0].(obj) }
	return []diagnosticCase{
		{"unsupported rules profile", set(root, "rulesVersion", canary), ErrUnsupportedVersion, "rulesVersion"},
		{"unsupported capability", set(root, "requiredCapabilities", arr{canary}), ErrUnsupportedVersion, "capabilities"},
		{"malformed publishedAt", set(root, "publishedAt", canary), ErrInvalidSnapshot, "publishedAt"},
		{"duplicate source ID", func(p obj) {
			source(0)(p)["id"] = canary
			source(1)(p)["id"] = canary
			c(0)(p)["sourceIDs"] = arr{canary}
		}, ErrInvalidSnapshot, "sources[1].id: duplicates sources[0]"},
		{"source title with a control character", set(source(0), "title", canary+"\x07"), ErrInvalidSnapshot, "sources[0].title"},
		{"source URI over 1 KiB", set(source(0), "uri", strings.Repeat(canary, 120)), ErrInvalidSnapshot, "sources[0].uri"},
		{"unknown addressWith", func(p obj) { p["perspectives"].(arr)[0].(obj)["addressWith"] = canary }, ErrInvalidSnapshot, "perspectives[0].addressWith: unknown value"},
		{"duplicate standard IRI", func(p obj) {
			standard(p)["iri"] = canary
			p["standards"] = append(p["standards"].(arr), obj{"id": "std-2", "iri": canary, "standard": "NeTEx", "sourceIDs": arr{"src-a"}})
		}, ErrInvalidSnapshot, "standards[1].iri: duplicates standards[0].iri"},
		{"standard name over 16 tokens", set(standard, "name", strings.Repeat(canary+" ", 17)), ErrInvalidSnapshot, "standards[0].name"},
		{"duplicate concept ID", func(p obj) {
			c(1)(p)["id"] = canary
			c(2)(p)["id"] = canary
		}, ErrInvalidSnapshot, "concepts[2].id: duplicates concepts[1]"},
		{"dangling scheme", set(c(0), "scheme", canary), ErrInvalidSnapshot, "concepts[0].scheme: names no known ID"},
		{"dangling concept source", set(c(0), "sourceIDs", arr{"src-a", canary}), ErrInvalidSnapshot, "concepts[0].sourceIDs[1]: names no known ID"},
		{"unknown rendering mode", set(c(0), "renderingMode", canary), ErrInvalidSnapshot, "concepts[0].renderingMode: unknown value"},
		{"duplicate label ID", func(p obj) {
			label(0)(p)["id"] = canary
			label(1)(p)["id"] = canary
		}, ErrInvalidSnapshot, "concepts[0].labels[1].id: duplicates"},
		{"label form over 128 runes", set(label(0), "form", strings.Repeat(canary, 15)), ErrInvalidSnapshot, "concepts[0].labels[0].form: too long"},
		{"unknown label kind", set(label(0), "kind", canary), ErrInvalidSnapshot, "concepts[0].labels[0].kind: unknown value"},
		{"unknown label status", set(label(0), "status", canary), ErrInvalidSnapshot, "concepts[0].labels[0].status: unknown value"},
		{"dangling label perspective", set(label(0), "perspectives", arr{canary}), ErrInvalidSnapshot, "concepts[0].labels[0].perspectives[0]: names no known ID"},
		{"dangling label source", set(label(1), "sourceIDs", arr{canary}), ErrInvalidSnapshot, "concepts[0].labels[1].sourceIDs[0]"},
		{"example with NUL", func(p obj) { label(0)(p)["examples"].(arr)[0].(obj)["text"] = canary + "\x00" }, ErrInvalidSnapshot, "concepts[0].labels[0].examples[0].text: contains NUL"},
		{"definition over 8 KiB", func(p obj) {
			c(0)(p)["definitions"].(arr)[0].(obj)["text"] = strings.Repeat(canary, 1000)
		}, ErrInvalidSnapshot, "concepts[0].definitions[0].text: too long"},
		{"dangling anchor standard", set(c(0), "anchors", arr{obj{"standardID": canary, "kind": "exact"}}), ErrInvalidSnapshot, "concepts[0].anchors[0].standardID: names no known ID"},
		{"unknown anchor kind", func(p obj) { c(0)(p)["anchors"].(arr)[0].(obj)["kind"] = canary }, ErrInvalidSnapshot, "concepts[0].anchors[0].kind: unknown value"},
		{"dangling relation", set(c(1), "relations", arr{obj{"kind": "related", "targetID": canary}}), ErrInvalidSnapshot, "concepts[1].relations[0].targetID: names no known ID"},
		{"unknown relation kind", set(c(1), "relations", arr{obj{"kind": canary, "targetID": "quay"}}), ErrInvalidSnapshot, "concepts[1].relations[0].kind: unknown value"},
		{"weight for an unknown entry", set(root, "weights", arr{obj{"entryID": canary, "asOf": "2026-11-30T00:00:00Z"}}), ErrInvalidSnapshot, "weights[0].entryID"},
		{"malformed weight asOf", set(root, "weights", arr{obj{"entryID": "quay-stopp", "asOf": canary}}), ErrInvalidSnapshot, "weights[0].asOf"},
	}
}

// TestLoadErrorsNamePathsNotValues: a payload error names the field path and a fixed reason; it never quotes the
// offending value, an ID or any other payload text.
func TestLoadErrorsNamePathsNotValues(t *testing.T) {
	for _, tc := range diagnosticCases() {
		t.Run(tc.name, func(t *testing.T) {
			p := testPayload()
			tc.edit(p)
			_, err := loadBytes(marshal(t, p))
			wantErr(t, err, tc.want)
			t.Log(err)
			if msg := err.Error(); !strings.Contains(msg, tc.path) || strings.Contains(msg, canary) {
				t.Fatalf("error %q: want path %q and no payload value", msg, tc.path)
			}
		})
	}
}

// TestJSONErrorsHoldNoPayloadValues: the JSON packages quote member names, numbers and characters in their errors;
// a load of either edition reports only an offset, a JSON kind or a recognised field.
func TestJSONErrorsHoldNoPayloadValues(t *testing.T) {
	body := string(marshal(t, partnerFixture()))
	cases := []struct{ name, doc string }{
		{"duplicate member", strings.Replace(body, `"sequence":3`, `"x":{"`+canary+`":1,"`+canary+`":2},"sequence":3`, 1)},
		{"unquoted value", strings.Replace(body, `"sequence":3`, `"x":`+canary+`,"sequence":3`, 1)},
		{"number out of range", strings.Replace(body, `"observed":600`, `"observed":`+numericCanary, 1)},
		{"fraction for an integer", strings.Replace(body, `"observed":600`, `"observed":`+numericCanary+`.5`, 1)},
		{"string for a number", strings.Replace(body, `"observed":600`, `"observed":"`+canary+`"`, 1)},
		{"object for sourceIDs", strings.Replace(body, `"sourceIDs":["entur-usage"]`, `"sourceIDs":{"`+canary+`":1}`, 1)},
		{"invalid UTF-8", strings.Replace(body, `"Entur ordliste"`, "\""+canary+"\xff\"", 1)},
		{"trailing data", body + ` {"` + canary + `":1}`},
		{"deep nesting", strings.Replace(body, `"sequence":3`, `"x":`+strings.Repeat(`["`+canary+`",`, 33)+`1`+strings.Repeat("]", 33)+`,"sequence":3`, 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := []byte(tc.doc)
			if bytes.Equal(doc, []byte(body)) {
				t.Fatal("the edit did not apply")
			}
			_, err := loadPartnerBytes(doc)
			wantErr(t, err, ErrInvalidSnapshot)
			if msg := err.Error(); strings.Contains(msg, canary) || strings.Contains(msg, numericCanary) {
				t.Fatalf("partner error quotes the payload: %s", msg)
			}
			idoc := bytes.Replace(doc, []byte(`"edition":"partner"`), []byte(`"edition":"internal"`), 1)
			m := partnerManifestFor(idoc)
			m.Edition = EditionInternal
			_, ierr := loadWith(idoc, m, InternalView)
			wantErr(t, ierr, ErrInvalidSnapshot)
			if msg := ierr.Error(); strings.Contains(msg, canary) || strings.Contains(msg, numericCanary) {
				t.Fatalf("internal error quotes the payload: %s", msg)
			}
			t.Log(err)
		})
	}
}
