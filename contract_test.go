package runatal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

const validManifest = `{
  "schemaMajor": 1, "schemaMinor": 0, "requiredCapabilities": [], "edition": "internal", "sequence": 3,
  "object": "internal/v1/snapshots/abc.json", "bytes": 10,
  "sha256": "0000000000000000000000000000000000000000000000000000000000000000",
  "publishedAt": "2026-11-30T10:00:00Z"
}`

func TestDecodeManifest(t *testing.T) {
	m, err := DecodeManifest(strings.NewReader(validManifest))
	if err != nil {
		t.Fatal(err)
	}
	if m.Edition != EditionInternal || m.Sequence != 3 || m.Bytes != 10 || m.Object != "internal/v1/snapshots/abc.json" ||
		m.RequiredCapabilities == nil || m.PublishedAt.Hour() != 10 {
		t.Fatalf("manifest = %+v", m)
	}
	// Unknown optional members are tolerated.
	if _, err := DecodeManifest(strings.NewReader(strings.Replace(validManifest, `"sequence"`, `"future": {"x": [1]}, "sequence"`, 1))); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeManifestRejects(t *testing.T) {
	repl := func(old, new string) string { return strings.Replace(validManifest, old, new, 1) }
	cases := []struct {
		name string
		doc  string
		want error
	}{
		{"empty", "", ErrInvalidSnapshot},
		{"truncated", validManifest[:len(validManifest)/2], ErrInvalidSnapshot},
		{"trailing value", validManifest + " {}", ErrInvalidSnapshot},
		{"trailing garbage", validManifest + " x", ErrInvalidSnapshot},
		{"duplicate member", repl(`"sequence": 3`, `"sequence": 3, "sequence": 4`), ErrInvalidSnapshot},
		{"duplicate nested member", repl(`"sequence"`, `"x": {"a": 1, "a": 2}, "sequence"`), ErrInvalidSnapshot},
		{"case-variant member is not the field", repl(`"sequence": 3`, `"Sequence": 3`), ErrInvalidSnapshot},
		{"unknown major", repl(`"schemaMajor": 1`, `"schemaMajor": 2`), ErrUnsupportedVersion},
		{"missing major", repl(`"schemaMajor": 1,`, ``), ErrUnsupportedVersion},
		{"unknown capability", repl(`"requiredCapabilities": []`, `"requiredCapabilities": ["partner-provenance-v2"]`), ErrUnsupportedVersion},
		{"missing capabilities", repl(`"requiredCapabilities": [],`, ``), ErrInvalidSnapshot},
		{"unknown edition", repl(`"internal"`, `"public"`), ErrInvalidSnapshot},
		{"zero sequence", repl(`"sequence": 3`, `"sequence": 0`), ErrInvalidSnapshot},
		{"fractional sequence", repl(`"sequence": 3`, `"sequence": 3.5`), ErrInvalidSnapshot},
		{"string sequence", repl(`"sequence": 3`, `"sequence": "3"`), ErrInvalidSnapshot},
		{"payload too large", repl(`"bytes": 10`, `"bytes": 16777217`), ErrInvalidSnapshot},
		{"zero bytes", repl(`"bytes": 10`, `"bytes": 0`), ErrInvalidSnapshot},
		{"uppercase digest", repl(`"0000000000000000000000000000000000000000000000000000000000000000"`, `"000000000000000000000000000000000000000000000000000000000000000A"`), ErrInvalidSnapshot},
		{"short digest", repl(`"0000000000000000000000000000000000000000000000000000000000000000"`, `"00"`), ErrInvalidSnapshot},
		{"URL object", repl(`"internal/v1/snapshots/abc.json"`, `"https://example.org/x.json"`), ErrInvalidSnapshot},
		{"absolute object", repl(`"internal/v1/snapshots/abc.json"`, `"/x.json"`), ErrInvalidSnapshot},
		{"dot-dot object", repl(`"internal/v1/snapshots/abc.json"`, `"internal/../x.json"`), ErrInvalidSnapshot},
		{"non-UTC time", repl(`"2026-11-30T10:00:00Z"`, `"2026-11-30T10:00:00+01:00"`), ErrInvalidSnapshot},
		{"date-only time", repl(`"2026-11-30T10:00:00Z"`, `"2026-11-30"`), ErrInvalidSnapshot},
		{"invalid UTF-8", repl(`abc.json"`, "ab\xffc.json\""), ErrInvalidSnapshot},
		{"lone surrogate escape", repl(`abc.json"`, `ab\ud800c.json"`), ErrInvalidSnapshot},
		{"not an object", `[1]`, ErrInvalidSnapshot},
		{"deep nesting", repl(`"sequence"`, `"x": `+strings.Repeat("[", 40)+strings.Repeat("]", 40)+`, "sequence"`), ErrInvalidSnapshot},
		{"over 16 KiB", repl(`"sequence"`, `"pad": "`+strings.Repeat("x", 16<<10)+`", "sequence"`), ErrInvalidSnapshot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeManifest(strings.NewReader(tc.doc))
			wantErr(t, err, tc.want)
		})
	}
}

func TestManifestReadError(t *testing.T) {
	boom := errors.New("boom")
	_, err := DecodeManifest(iotest.ErrReader(boom))
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadValid(t *testing.T) {
	e := mustLoad(t, testPayload())
	md := e.Metadata()
	if md.Edition != EditionInternal || md.Sequence != 7 || md.Concepts != 3 || md.Sources != 2 || md.View != InternalView ||
		md.RulesVersion != "prototype-v1" || md.LookupEntries == 0 {
		t.Fatalf("metadata = %+v", md)
	}
}

// TestLoadRulesProfiles: a prototype-v2 payload loads and is reported (TestLoadValid and TestLoadRejects cover
// prototype-v1); under it an unknown normalisation or weight profile is refused, and so is a near spelling of it.
func TestLoadRulesProfiles(t *testing.T) {
	if got := mustLoad(t, withRules(testPayload(), "prototype-v2")).Metadata().RulesVersion; got != "prototype-v2" {
		t.Errorf("RulesVersion = %q", got)
	}
	for field, value := range map[string]string{"normalizationVersion": "nfkc", "weightPolicyVersion": "additive"} {
		p := withRules(testPayload(), "prototype-v2")
		p[field] = value
		_, err := loadBytes(marshal(t, p))
		wantErr(t, err, ErrUnsupportedVersion)
	}
	for _, rules := range []string{"Prototype-v2", "prototype-v2 ", ""} {
		_, err := loadBytes(marshal(t, withRules(testPayload(), rules)))
		wantErr(t, err, ErrUnsupportedVersion)
	}
}

func TestLoadEmptySnapshot(t *testing.T) {
	p := testPayload()
	for _, k := range []string{"sources", "perspectives", "contexts", "schemes", "standards", "concepts"} {
		delete(p, k)
	}
	e := mustLoad(t, p)
	res, err := e.Lookup(Query{Term: "stopp"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Ambiguous || len(res.Candidates) != 0 || len(res.Alternatives) != 0 || res.Candidates == nil || res.Alternatives == nil {
		t.Fatalf("result = %+v", res)
	}
	if _, err := e.Lookup(Query{Term: "stopp", Sender: "passenger"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown sender on an empty snapshot: %v", err)
	}
}

func TestLoadIntegrity(t *testing.T) {
	body := marshal(t, testPayload())
	m := manifestFor(body)
	load := func(r io.Reader, m Manifest) error {
		_, err := Load(r, m, LoadOptions{View: InternalView})
		return err
	}
	t.Run("wrong hash", func(t *testing.T) {
		bad := m
		bad.SHA256 = strings.Repeat("0", 64)
		wantErr(t, load(bytes.NewReader(body), bad), ErrInvalidSnapshot)
	})
	t.Run("flipped byte", func(t *testing.T) {
		mod := bytes.Clone(body)
		mod[len(mod)/2] ^= 1
		wantErr(t, load(bytes.NewReader(mod), m), ErrInvalidSnapshot)
	})
	t.Run("short payload", func(t *testing.T) {
		wantErr(t, load(bytes.NewReader(body[:len(body)-1]), m), ErrInvalidSnapshot)
	})
	t.Run("long payload", func(t *testing.T) {
		wantErr(t, load(bytes.NewReader(append(bytes.Clone(body), ' ')), m), ErrInvalidSnapshot)
	})
	t.Run("bounded read", func(t *testing.T) {
		r := &countingReader{r: io.MultiReader(bytes.NewReader(body), endless{})}
		wantErr(t, load(r, m), ErrInvalidSnapshot)
		if r.n > int64(len(body))+1 {
			t.Fatalf("read %d bytes for a %d-byte payload", r.n, len(body))
		}
	})
	t.Run("truncated JSON with matching digest", func(t *testing.T) {
		cut := body[:len(body)-3]
		wantErr(t, load(bytes.NewReader(cut), manifestFor(cut)), ErrInvalidSnapshot)
	})
	t.Run("hand-built invalid manifest", func(t *testing.T) {
		bad := m
		bad.Object = "../x"
		wantErr(t, load(bytes.NewReader(body), bad), ErrInvalidSnapshot)
	})
	t.Run("read error", func(t *testing.T) {
		boom := errors.New("boom")
		if err := load(iotest.ErrReader(boom), m); !errors.Is(err, boom) {
			t.Fatalf("error = %v", err)
		}
	})
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// TestLoadRejects covers the contract failures that reject a whole snapshot.
func TestLoadRejects(t *testing.T) {
	type edit func(p obj)
	set := func(path func(p obj) obj, k string, v any) edit { return func(p obj) { path(p)[k] = v } }
	root := func(p obj) obj { return p }
	c0 := func(p obj) obj { return conceptAt(p, 0) }
	label0 := func(p obj) obj { return c0(p)["labels"].(arr)[0].(obj) }
	labels := func(n int, f func(i int) obj) arr {
		out := arr{}
		for i := range n {
			out = append(out, f(i))
		}
		return out
	}
	cases := []struct {
		name string
		edit edit
		want error
	}{
		{"unknown major", set(root, "schemaMajor", 2), ErrUnsupportedVersion},
		{"unknown capability", set(root, "requiredCapabilities", arr{"x"}), ErrUnsupportedVersion},
		{"unknown rules profile", set(root, "rulesVersion", "prototype-v3"), ErrUnsupportedVersion},
		{"unknown normalization profile", set(root, "normalizationVersion", "nfkc"), ErrUnsupportedVersion},
		{"unknown weight policy", set(root, "weightPolicyVersion", "additive"), ErrUnsupportedVersion},
		{"header mismatch: sequence", set(root, "sequence", 8), ErrInvalidSnapshot},
		{"header mismatch: edition", set(root, "edition", "partner"), ErrInvalidSnapshot},
		{"header mismatch: minor", set(root, "schemaMinor", 1), ErrInvalidSnapshot},
		{"header mismatch: publishedAt", set(root, "publishedAt", "2026-11-30T10:00:01Z"), ErrInvalidSnapshot},
		{"missing capabilities", func(p obj) { delete(p, "requiredCapabilities") }, ErrInvalidSnapshot},
		{"duplicate concept ID", func(p obj) { conceptAt(p, 1)["id"] = "quay" }, ErrInvalidSnapshot},
		{"duplicate source ID", func(p obj) { p["sources"].(arr)[1].(obj)["id"] = "src-a" }, ErrInvalidSnapshot},
		{"duplicate label ID", set(label0, "id", "quay-stopp"), ErrInvalidSnapshot},
		{"label ID equals example ID", set(label0, "id", "quay-spor-x1"), ErrInvalidSnapshot},
		{"duplicate perspective", func(p obj) { p["perspectives"].(arr)[1].(obj)["id"] = "passenger" }, ErrInvalidSnapshot},
		{"dangling scheme", set(c0, "scheme", "nope"), ErrInvalidSnapshot},
		{"dangling source", set(c0, "sourceIDs", arr{"nope"}), ErrInvalidSnapshot},
		{"dangling standard", set(c0, "anchors", arr{obj{"standardID": "nope", "kind": "exact"}}), ErrInvalidSnapshot},
		{"dangling relation", set(func(p obj) obj { return conceptAt(p, 1) }, "relations", arr{obj{"kind": "related", "targetID": "nope"}}), ErrInvalidSnapshot},
		{"dangling perspective", set(label0, "perspectives", arr{"nope"}), ErrInvalidSnapshot},
		{"dangling context", set(label0, "contexts", arr{"nope"}), ErrInvalidSnapshot},
		{"missing concept sourceIDs", func(p obj) { delete(c0(p), "sourceIDs") }, ErrInvalidSnapshot},
		{"explicit empty concept sourceIDs", set(c0, "sourceIDs", arr{}), ErrInvalidSnapshot},
		{"explicit empty label sourceIDs", set(label0, "sourceIDs", arr{}), ErrInvalidSnapshot},
		{"explicit null label sourceIDs", set(label0, "sourceIDs", nil), ErrInvalidSnapshot},
		{"explicit empty example sourceIDs", func(p obj) { label0(p)["examples"].(arr)[0].(obj)["sourceIDs"] = arr{} }, ErrInvalidSnapshot},
		{"explicit empty anchor sourceIDs", func(p obj) { c0(p)["anchors"].(arr)[0].(obj)["sourceIDs"] = arr{} }, ErrInvalidSnapshot},
		{"standard without sourceIDs", func(p obj) { delete(p["standards"].(arr)[0].(obj), "sourceIDs") }, ErrInvalidSnapshot},
		{"nonzero weight without sourceIDs", set(root, "weights", arr{obj{"entryID": "quay-stopp", "observed": 1, "asOf": "2026-11-30T00:00:00Z"}}), ErrInvalidSnapshot},
		{"weight out of range", set(root, "weights", arr{obj{"entryID": "quay-stopp", "observed": 1001, "asOf": "2026-11-30T00:00:00Z", "sourceIDs": arr{"src-a"}}}), ErrInvalidSnapshot},
		{"negative weight", set(root, "weights", arr{obj{"entryID": "quay-stopp", "editorial": -1, "asOf": "2026-11-30T00:00:00Z", "sourceIDs": arr{"src-a"}}}), ErrInvalidSnapshot},
		{"weight for unknown entry", set(root, "weights", arr{obj{"entryID": "nope", "asOf": "2026-11-30T00:00:00Z"}}), ErrInvalidSnapshot},
		{"two weights for one entry", set(root, "weights", arr{
			obj{"entryID": "quay-stopp", "asOf": "2026-11-30T00:00:00Z"}, obj{"entryID": "quay-stopp", "asOf": "2026-11-30T00:00:00Z"},
		}), ErrInvalidSnapshot},
		{"weight without asOf", set(root, "weights", arr{obj{"entryID": "quay-stopp"}}), ErrInvalidSnapshot},
		{"no preferred label", set(c0, "preferredLabels", arr{}), ErrInvalidSnapshot},
		{"two preferred labels in one language", set(c0, "preferredLabels", arr{
			obj{"id": "a", "form": "a", "language": "nb"}, obj{"id": "b", "form": "b", "language": "nb"},
		}), ErrInvalidSnapshot},
		{"unknown label kind", set(label0, "kind", "xlpref"), ErrInvalidSnapshot},
		{"unknown label status", set(label0, "status", "official"), ErrInvalidSnapshot},
		{"unknown rendering mode", set(c0, "renderingMode", "OfficialTerm"), ErrInvalidSnapshot},
		{"unknown addressWith", func(p obj) { p["perspectives"].(arr)[0].(obj)["addressWith"] = "OfficialTerm" }, ErrInvalidSnapshot},
		{"unknown anchor kind", func(p obj) { c0(p)["anchors"].(arr)[0].(obj)["kind"] = "similar" }, ErrInvalidSnapshot},
		{"blank label", set(label0, "form", " \t "), ErrInvalidSnapshot},
		{"label with NUL", set(label0, "form", "sp\x00or"), ErrInvalidSnapshot},
		{"label with control", set(label0, "form", "sp\x07or"), ErrInvalidSnapshot},
		{"label over 128 runes", set(label0, "form", strings.Repeat("å", 129)), ErrInvalidSnapshot},
		{"label over 16 tokens", set(label0, "form", strings.TrimSpace(strings.Repeat("a ", 17))), ErrInvalidSnapshot},
		{"example over 256 tokens", func(p obj) {
			label0(p)["examples"].(arr)[0].(obj)["text"] = strings.TrimSpace(strings.Repeat("a ", 257))
		}, ErrInvalidSnapshot},
		{"definition over 8 KiB", func(p obj) { c0(p)["definitions"].(arr)[0].(obj)["text"] = strings.Repeat("x", 8193) }, ErrInvalidSnapshot},
		{"definition without language", func(p obj) { delete(c0(p)["definitions"].(arr)[0].(obj), "language") }, ErrInvalidSnapshot},
		{"65 labels", set(c0, "labels", labels(64, func(i int) obj {
			return obj{"id": fmt.Sprint("l", i), "form": fmt.Sprint("w", i), "kind": "alternative"}
		})), ErrInvalidSnapshot},
		{"17 anchors", func(p obj) {
			var stds, anchors arr
			for i := range 17 {
				id := fmt.Sprint("s", i)
				stds = append(stds, obj{"id": id, "iri": "https://x/" + id, "standard": "NeTEx", "sourceIDs": arr{"src-a"}})
				anchors = append(anchors, obj{"standardID": id, "kind": "related"})
			}
			p["standards"] = stds
			c0(p)["anchors"] = anchors
		}, ErrInvalidSnapshot},
		{"17 examples", set(label0, "examples", labels(17, func(i int) obj {
			return obj{"id": fmt.Sprint("x", i), "text": "eksempel"}
		})), ErrInvalidSnapshot},
		{"duplicate anchor", func(p obj) {
			c0(p)["anchors"] = arr{obj{"standardID": "std-quay", "kind": "exact"}, obj{"standardID": "std-quay", "kind": "close"}}
		}, ErrInvalidSnapshot},
		{"duplicate standard IRI", func(p obj) {
			p["standards"] = append(p["standards"].(arr), obj{"id": "std-2", "iri": "https://netex-cen.eu/ontology#Quay", "standard": "NeTEx", "sourceIDs": arr{"src-a"}})
		}, ErrInvalidSnapshot},
		{"perspective ID over 64 bytes", func(p obj) { p["perspectives"].(arr)[0].(obj)["id"] = strings.Repeat("p", 65) }, ErrInvalidSnapshot},
		{"self relation", set(func(p obj) obj { return conceptAt(p, 1) }, "relations", arr{obj{"kind": "related", "targetID": "stop-place"}}), ErrInvalidSnapshot},
		{"wrong type", set(c0, "labels", "spor"), ErrInvalidSnapshot},
		{"blank perspective description", func(p obj) { p["perspectives"].(arr)[0].(obj)["description"] = " \t" }, ErrInvalidSnapshot},
		{"context description over 8 KiB", func(p obj) { p["contexts"].(arr)[0].(obj)["description"] = strings.Repeat("x", 8193) }, ErrInvalidSnapshot},
		{"explicit empty context sourceIDs", func(p obj) { p["contexts"].(arr)[0].(obj)["sourceIDs"] = arr{} }, ErrInvalidSnapshot},
		{"dangling scheme source", func(p obj) { p["schemes"].(arr)[0].(obj)["sourceIDs"] = arr{"nope"} }, ErrInvalidSnapshot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := testPayload()
			tc.edit(p)
			_, err := loadBytes(marshal(t, p))
			wantErr(t, err, tc.want)
		})
	}
}

func TestLoadRawJSONRejects(t *testing.T) {
	body := string(marshal(t, testPayload()))
	cases := map[string]string{
		"duplicate member":        strings.Replace(body, `"sequence":7`, `"sequence":7,"sequence":7`, 1),
		"duplicate nested member": strings.Replace(body, `"form":"spor"`, `"form":"spor","form":"spor"`, 1),
		"trailing data":           body + "{}",
		"deep nesting":            strings.Replace(body, `"sequence":7`, `"x":`+strings.Repeat("[", 33)+strings.Repeat("]", 33)+`,"sequence":7`, 1),
		"invalid UTF-8":           strings.Replace(body, `"spor"`, "\"sp\xc3\"", 1),
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := loadBytes([]byte(doc))
			wantErr(t, err, ErrInvalidSnapshot)
		})
	}
	t.Run("nesting 32 accepted", func(t *testing.T) {
		// The payload root is depth 1; 31 more levels in an unknown member stay within 32.
		doc := strings.Replace(body, `"sequence":7`, `"x":`+strings.Repeat("[", 31)+strings.Repeat("]", 31)+`,"sequence":7`, 1)
		if _, err := loadBytes([]byte(doc)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("unknown optional members tolerated", func(t *testing.T) {
		doc := strings.Replace(body, `"form":"spor"`, `"form":"spor","futureField":{"a":[1,2]}`, 1)
		if _, err := loadBytes([]byte(doc)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestLoadFanoutLimit(t *testing.T) {
	build := func(n int) obj {
		p := testPayload()
		var cs arr
		for i := range n {
			cs = append(cs, obj{
				"id": fmt.Sprint("c", i), "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": fmt.Sprint("p", i), "form": "samme", "language": "nb"}},
			})
		}
		p["concepts"] = cs
		return p
	}
	if _, err := loadBytes(marshal(t, build(256))); err != nil {
		t.Fatalf("256 entries for one form: %v", err)
	}
	_, err := loadBytes(marshal(t, build(257)))
	wantErr(t, err, ErrInvalidSnapshot)
}

func TestLoadCountLimits(t *testing.T) {
	t.Run("sources", func(t *testing.T) {
		p := testPayload()
		var s arr
		for i := range maxSources + 1 {
			s = append(s, obj{"id": fmt.Sprint("s", i), "title": "t"})
		}
		p["sources"] = s
		p["concepts"] = arr{}
		p["standards"] = arr{}
		_, err := loadBytes(marshal(t, p))
		wantErr(t, err, ErrInvalidSnapshot)
	})
	t.Run("concepts", func(t *testing.T) {
		p := testPayload()
		var cs arr
		for i := range maxConcepts + 1 {
			cs = append(cs, obj{"id": fmt.Sprint("c", i)})
		}
		p["concepts"] = cs
		_, err := loadBytes(marshal(t, p))
		wantErr(t, err, ErrInvalidSnapshot)
	})
}

func TestLoadLookupEntryLimit(t *testing.T) {
	build := func(nConcepts int) obj {
		p := testPayload()
		cs := make(arr, 0, nConcepts)
		for i := range nConcepts {
			ls := make(arr, 0, 63)
			for j := range 63 {
				ls = append(ls, obj{"id": fmt.Sprintf("l%d-%d", i, j), "form": fmt.Sprintf("w%d-%d", i, j), "kind": "alternative"})
			}
			cs = append(cs, obj{
				"id": fmt.Sprint("c", i), "scheme": "pt", "sourceIDs": arr{"src-a"}, "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": fmt.Sprint("p", i), "form": fmt.Sprint("p", i), "language": "nb"}},
				"labels":          ls,
			})
		}
		p["concepts"] = cs
		return p
	}
	e, err := loadBytes(marshal(t, build(1562))) // 99,968 entries
	if err != nil {
		t.Fatal(err)
	}
	if n := e.Metadata().LookupEntries; n != 1562*64 {
		t.Fatalf("%d entries", n)
	}
	_, err = loadBytes(marshal(t, build(1563))) // 100,032 entries
	wantErr(t, err, ErrInvalidSnapshot)
}

// TestObjectKeyUnicode: object keys are valid UTF-8, may hold non-ASCII letters and never contain U+FFFD (a sign of
// a mis-encoded publication). Hand-built manifests get the same checks as decoded ones.
func TestObjectKeyUnicode(t *testing.T) {
	repl := func(key string) string {
		return strings.Replace(validManifest, "internal/v1/snapshots/abc.json", key, 1)
	}
	if m, err := DecodeManifest(strings.NewReader(repl("snapshots/ærø.json"))); err != nil || m.Object != "snapshots/ærø.json" {
		t.Fatalf("non-ASCII key: %v", err)
	}
	_, err := DecodeManifest(strings.NewReader(repl("snapshots/�.json")))
	wantErr(t, err, ErrInvalidSnapshot)
	if !strings.Contains(err.Error(), "U+FFFD") {
		t.Fatalf("literal U+FFFD: %v", err)
	}

	body := marshal(t, testPayload())
	cases := []struct{ name, key, want string }{
		{"literal U+FFFD", "snapshots/�.json", "U+FFFD"},
		{"malformed UTF-8", "snapshots/\xff.json", "invalid UTF-8"},
		{"truncated sequence", "snapshots/\xc3.json", "invalid UTF-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := manifestFor(body)
			m.Object = tc.key
			_, err := Load(bytes.NewReader(body), m, LoadOptions{View: InternalView})
			wantErr(t, err, ErrInvalidSnapshot)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v does not name %q", err, tc.want)
			}
		})
	}
	m := manifestFor(body)
	m.Object = "snapshots/ærø.json"
	if _, err := Load(bytes.NewReader(body), m, LoadOptions{View: InternalView}); err != nil {
		t.Fatalf("non-ASCII key on a hand-built manifest: %v", err)
	}
}

// TestLoadDescriptions: perspectives, contexts and schemes can carry a description with its own sourceIDs. Lookups
// do not use either.
func TestLoadDescriptions(t *testing.T) {
	q := Query{Term: "stopp", Sender: "passenger", Contexts: []string{"mode-rail"}}
	want, err := mustLoad(t, testPayload()).Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	p := testPayload()
	p["perspectives"].(arr)[0].(obj)["description"] = "Passasjeren som reiser."
	p["perspectives"].(arr)[0].(obj)["sourceIDs"] = arr{"src-a"}
	p["perspectives"].(arr)[1].(obj)["sourceIDs"] = arr{"src-b"} // sources without a description are checked too
	p["contexts"].(arr)[0].(obj)["description"] = "Jernbane."
	p["schemes"].(arr)[0].(obj)["description"] = "Kollektivtransport."
	p["schemes"].(arr)[0].(obj)["sourceIDs"] = arr{"src-b", "src-a"}
	got, err := mustLoad(t, p).Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	got.Snapshot, want.Snapshot = Metadata{}, Metadata{} // the payload bytes differ
	if string(marshal(t, got)) != string(marshal(t, want)) {
		t.Fatalf("descriptions changed the result:\n got %s\nwant %s", marshal(t, got), marshal(t, want))
	}
}

// TestLoadDocumentation covers standards[].documentation (Appendix A.3): at schema 1.1 a valid link is accepted and
// kept exactly as written, an invalid one rejects the snapshot at its field path without quoting it, and more than
// 8 documented bundles that no concept anchors strongly may not share a normalised name. A 1.0 payload treats the
// member as unknown.
func TestLoadDocumentation(t *testing.T) {
	host := "https://" + canary + ".example/"
	for _, link := range []string{
		host + "netex/JourneyPattern?a=1&b=%2F#Frame",
		host + "netex/Quay?index=%5B0%5D",
		"HTTPS://" + canary + ".example:8443/",
		host + strings.Repeat("a", 1_024-len(host)),            // 1,024 bytes
		host + strings.Repeat("&", (1_024-len(host))/6) + "aa", // 1,024 bytes JSON-encoded, as & is &
	} {
		p := testPayload()
		std := documented("jp", "NeTEx", "JourneyPattern")
		std["documentation"] = link
		addStandards(p, std)
		res, err := mustLoadMinor1(t, p).Lookup(Query{Term: "JourneyPattern"})
		if err != nil || len(res.StandardPointers) != 1 || res.StandardPointers[0].Standard.Documentation != link {
			t.Errorf("%q: %v, %+v", link, err, res.StandardPointers)
		}
	}
	for name, link := range map[string]any{
		"not a string":            7,
		"empty":                   "",
		"http":                    "http://" + canary + ".example/",
		"no scheme":               "//" + canary + ".example/",
		"relative":                canary + "/x",
		"opaque":                  "https:" + canary,
		"no host":                 "https:///" + canary,
		"port without host":       "https://:443/" + canary,
		"userinfo":                "https://" + canary + "@example.org/",
		"non-ASCII":               host + "ø",
		"space":                   host + "a b",
		"tab":                     host + "a\tb",
		"control":                 host + "\x7f",
		"backslash":               host + `a\b`,
		"bad percent escape":      host + "%zz",
		"angle brackets":          host + "netex/<Quay>",
		"quotes":                  host + `netex/Quay?profile="rail"`,
		"second fragment":         host + "netex/Quay#frame#duplicate",
		"stray bracket":           "https://example.org]/netex/Quay",
		"IPv6 literal":            "https://[2001:db8::1]/x",
		"short percent escape":    host + "%4",
		"over 1,024 bytes":        host + strings.Repeat("a", 1_025-len(host)),
		"over 1,024 JSON-encoded": host + strings.Repeat("&", (1_024-len(host))/6+1),
	} {
		t.Run(name, func(t *testing.T) {
			p := testPayload()
			std := documented("jp", "NeTEx", "JourneyPattern")
			std["documentation"] = link
			addStandards(p, std)
			_, err := loadMinor1(t, p)
			wantErr(t, err, ErrInvalidSnapshot)
			if msg := err.Error(); !strings.Contains(msg, "standards[1].documentation: ") || strings.Contains(msg, canary) {
				t.Fatalf("error %q: want the field path and no payload value", msg)
			}
		})
	}
	p := testPayload()
	for i := range 9 {
		addStandards(p, documented(fmt.Sprint("jp", i), "NeTEx", "JourneyPattern"))
	}
	_, err := loadMinor1(t, p)
	wantErr(t, err, ErrInvalidSnapshot)
	if !strings.Contains(err.Error(), "standards[9].name: ") {
		t.Fatalf("error %q: want the ninth bundle's name", err)
	}
	p["standards"] = p["standards"].(arr)[:9]
	mustLoadMinor1(t, p)

	// Schema 1.0: the member is unknown, so a number loads and a link gives no pointer.
	for _, link := range []any{7, "https://example.org/doc/jp"} {
		p := testPayload()
		std := documented("jp", "NeTEx", "JourneyPattern")
		std["documentation"] = link
		addStandards(p, std)
		res, err := mustLoad(t, p).Lookup(Query{Term: "JourneyPattern"})
		if err != nil || !res.Missing || res.StandardPointers != nil {
			t.Errorf("1.0 with %v: %v, %+v", link, err, res)
		}
	}
}

// TestLoadAbbreviationOf covers labels[].abbreviationOf (Appendix A.3): a 1.0 or 1.1 payload treats the member as
// unknown, whatever its kind; at schema 1.2 a term-text string makes the label an abbreviation, null is unset, and
// a value that is not term text rejects the snapshot at its field path without quoting it.
func TestLoadAbbreviationOf(t *testing.T) {
	stopp := func(p obj) obj { return conceptAt(p, 0)["labels"].(arr)[1].(obj) }
	row := func(t *testing.T, e *Engine) Label {
		t.Helper()
		return candidateFor(t, e, Query{Term: "stopp"}, "quay").Labels[0]
	}
	for minor := range 2 {
		p := testPayload()
		stopp(p)["abbreviationOf"] = obj{}
		e, err := loadMinor(t, p, minor)
		if err != nil {
			t.Fatalf("1.%d: %v", minor, err)
		}
		if l := row(t, e); l.Type != "" || l.AbbreviationOf != "" {
			t.Errorf("1.%d: row %+v", minor, l)
		}
	}
	for value, want := range map[any]Label{
		"stoppested": {Matched: true, Form: "stopp", Language: "nb", Status: "admitted", Type: LabelAbbreviation, AbbreviationOf: "stoppested"},
		nil:          {Matched: true, Form: "stopp", Language: "nb", Status: "admitted"},
	} {
		p := testPayload()
		stopp(p)["abbreviationOf"] = value
		e, err := loadMinor(t, p, 2)
		if err != nil {
			t.Fatalf("%v: %v", value, err)
		}
		if l := row(t, e); !reflect.DeepEqual(l, want) {
			t.Errorf("%v: row %+v, want %+v", value, l, want)
		}
	}
	for name, value := range map[string]any{
		"over 128 runes":  strings.Repeat(canary, 15),
		"over 16 tokens":  strings.TrimSpace(strings.Repeat(canary+" ", 17)),
		"blank":           " ",
		"control":         canary + "\x07",
		"not a string":    obj{canary: canary},
		"a number":        7,
		"an empty string": "",
	} {
		t.Run(name, func(t *testing.T) {
			p := testPayload()
			stopp(p)["abbreviationOf"] = value
			_, err := loadMinor(t, p, 2)
			wantErr(t, err, ErrInvalidSnapshot)
			if msg := err.Error(); !strings.Contains(msg, "concepts[0].labels[1].abbreviationOf: ") || strings.Contains(msg, canary) {
				t.Fatalf("error %q: want the field path and no payload value", msg)
			}
		})
	}
}
