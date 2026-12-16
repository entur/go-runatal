package catalog

import (
	"bytes"
	"encoding/json/jsontext"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/entur/go-runatal"
)

func fixture() Catalog {
	return Catalog{
		Sources: []Source{
			{Record: Record{"book/å", 2}, Title: "Guide", Audience: new("open")},
			{Record: Record{"restricted", 1}, Title: "Draft", Audience: new("open"), Classification: new("closed")},
			{Record: Record{"index", 0}, Title: "Index", Audience: new("partner"), Classification: new("open")},
			{Record: Record{"unknown", 3}, Title: "Notes", Classification: new("open")},
		},
		Perspectives: []Perspective{
			{Record: Record{"editor", 0}, AddressWith: "preferredTerm", Internal: true},
			{Record: Record{"reader", 1}, AddressWith: "standardTerm", Description: new("Glossary"), SourceIDs: SourceIDs{"unknown"}},
		},
		Contexts: []Ref{{Record: Record{"inside", 0}, Internal: true}, {Record: Record{"art", 1}, Description: new("Unsourced")}},
		Schemes:  []Ref{{Record: Record{"palette", 0}}, {Record: Record{"private", 1}, Internal: true}},
		Standards: []Standard{
			{Record: Record{"color", 0}, IRI: "urn:color", Standard: "Paint", SourceIDs: SourceIDs{"index"}},
			{Record: Record{"secret", 1}, IRI: "urn:secret", Standard: "Paint", SourceIDs: SourceIDs{"index"}, Internal: true},
		},
		Concepts: []Concept{
			{Record: Record{"blue", 0}, SchemeID: "palette", RenderingMode: "preferredTerm", SourceIDs: SourceIDs{"restricted", "book/å"},
				PreferredLabels: []PreferredLabel{{ID: "b", Form: "blue", Language: "en"}, {ID: "c", Form: "blå", Language: "nb", Internal: true}},
				Labels: []Label{
					{ID: "sky", Form: "sky", Kind: "alternative", Contexts: []string{"art"}, SourceIDs: SourceIDs{"restricted"},
						Examples: []Example{{ID: "e", Text: "Sky paint"}, {ID: "f", Text: "Night", Internal: true}}},
					{ID: "ink", Form: "ink", Kind: "hidden", Examples: []Example{{ID: "g", Text: "Ink sample", SourceIDs: SourceIDs{"index"}}}},
					{ID: "edit", Form: "edit", Kind: "alternative", Perspectives: []string{"reader", "editor"}},
					{ID: "mix", Form: "mix", Kind: "alternative", Contexts: []string{"inside"}},
					{ID: "local", Form: "local", Kind: "alternative", Internal: true},
				},
				Definitions: []Note{{Language: new("en"), Text: "A color"}},
				ScopeNotes:  []Note{{Text: "Private", Internal: true}},
				Anchors:     []Anchor{{StandardID: "color", Kind: "exact"}, {StandardID: "secret", Kind: "close"}},
				Relations: []Relation{
					{Kind: "related", TargetID: "red"},
					{Kind: "broader", TargetID: "red", SourceIDs: SourceIDs{"index", "unknown"}},
					{Kind: "related", TargetID: "gray", SourceIDs: SourceIDs{"index"}},
					{Kind: "related", TargetID: "gold", SourceIDs: SourceIDs{"index"}},
					{Kind: "related", TargetID: "green", SourceIDs: SourceIDs{"index"}},
				}},
			{Record: Record{"red", 1}, SchemeID: "palette", RenderingMode: "preferredTerm", SourceIDs: SourceIDs{"index"},
				PreferredLabels: []PreferredLabel{{ID: "r", Form: "red", Language: "en"}}},
			{Record: Record{"gray", 2}, SchemeID: "palette", RenderingMode: "preferredTerm", SourceIDs: SourceIDs{"index"},
				PreferredLabels: []PreferredLabel{{ID: "y", Form: "gray", Language: "en", Internal: true}}},
			{Record: Record{"gold", 3}, SchemeID: "private", RenderingMode: "preferredTerm", SourceIDs: SourceIDs{"index"},
				PreferredLabels: []PreferredLabel{{ID: "o", Form: "gold", Language: "en"}}},
			{Record: Record{"green", 4}, SchemeID: "palette", RenderingMode: "preferredTerm", SourceIDs: SourceIDs{"index"}, Internal: true,
				PreferredLabels: []PreferredLabel{{ID: "n", Form: "green", Language: "en"}}},
		},
	}
}

func TestRender(t *testing.T) {
	c := fixture()
	at := time.Date(2026, 1, 2, 4, 0, 0, 123456789, time.FixedZone("east", 3600))
	pair, err := Render(c, 12, at)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, fixture()) {
		t.Fatal("Render mutated the catalog")
	}
	slices.Reverse(c.Sources)
	again, err := Render(c, 12, at)
	if err != nil || !reflect.DeepEqual(pair, again) {
		t.Fatalf("render changed with input order: %v", err)
	}
	for view, p := range map[runatal.View]Publication{runatal.InternalView: pair.Internal, runatal.PartnerView: pair.Partner} {
		m, err := runatal.DecodeManifest(bytes.NewReader(p.Manifest))
		if err != nil {
			t.Fatal(err)
		}
		key, err := runatal.SnapshotKey(m.Edition, m.SHA256)
		if err != nil || m.Object != key || m.Sequence != 12 || !m.PublishedAt.Equal(at) {
			t.Fatalf("%s manifest = %+v, key = %q, err = %v", view, m, key, err)
		}
		if _, err := runatal.Load(bytes.NewReader(p.Payload), m, runatal.LoadOptions{View: view}); err != nil {
			t.Fatal(err)
		}
	}
	internal := string(pair.Internal.Payload)
	if strings.Contains(internal, `"internal":`) || strings.Contains(internal, `"position":`) ||
		!strings.Contains(internal, "Night") || !strings.Contains(internal, "green") || !strings.Contains(internal, "Unsourced") {
		t.Errorf("internal edition lost facts or exposed curation fields: %s", internal)
	}

	// Hand-derived in position order. The example under sky inherits its
	// label's restricted evidence, even though the concept has an open source.
	want := jsontext.Value(`{
		"schemaMajor":1,"schemaMinor":2,"requiredCapabilities":[],"edition":"partner","sequence":12,
		"publishedAt":"2026-01-02T03:00:00.123456789Z","rulesVersion":"prototype-v2",
		"normalizationVersion":"nfc-casefold-v1","weightPolicyVersion":"tiebreak-v1",
		"sources":[{"id":"index","title":"Index","audience":"partner","classification":"open"},
			{"id":"book/å","title":"Guide","audience":"open"},
			{"id":"withheld","title":"Kilden er intern og vises ikke","audience":"partner"}],
		"perspectives":[{"id":"reader","addressWith":"standardTerm","description":"Glossary","sourceIDs":["withheld"]}],
		"contexts":[{"id":"art"}],"schemes":[{"id":"palette"}],
		"standards":[{"id":"color","iri":"urn:color","standard":"Paint","sourceIDs":["index"]}],
		"concepts":[
			{"id":"blue","scheme":"palette","sourceIDs":["book/å"],"renderingMode":"preferredTerm",
			"preferredLabels":[{"id":"b","form":"blue","language":"en","sourceIDs":["book/å"]}],
			"labels":[{"id":"sky","form":"sky","kind":"alternative","contexts":["art"],
				"examples":[{"id":"e","text":"Sky paint","sourceIDs":["withheld"]}],"sourceIDs":["withheld"]},
				{"id":"ink","form":"ink","kind":"hidden",
				"examples":[{"id":"g","text":"Ink sample","sourceIDs":["index"]}],"sourceIDs":["book/å"]}],
			"definitions":[{"language":"en","text":"A color","sourceIDs":["book/å"]}],"scopeNotes":[],
			"anchors":[{"standardID":"color","kind":"exact","sourceIDs":["book/å"]}],
			"relations":[{"kind":"broader","targetID":"red","sourceIDs":["index"]}]},
			{"id":"red","scheme":"palette","sourceIDs":["index"],"renderingMode":"preferredTerm",
			"preferredLabels":[{"id":"r","form":"red","language":"en","sourceIDs":["index"]}]}
		]}`)
	if err := want.Indent(jsontext.WithIndent("  ")); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pair.Partner.Payload, append(want, '\n')) {
		t.Errorf("partner payload = %s\nwant %s", pair.Partner.Payload, want)
	}
}

func TestDocumentKey(t *testing.T) {
	for id, want := range map[string]string{
		"change-control-board":        "change-control-board",
		"https://example.invalid/a#b": "https:%2F%2Fexample.invalid%2Fa#b",
		"book/å":                      "book%2Få",
		"50/":                         "50%2F",
		"50%2F":                       "50%252F",
		".":                           "%2E",
		"..":                          "%2E.",
		"...":                         "...",
		"__name__":                    "%5F_name__",
		"___":                         "___",
	} {
		if got := DocumentKey(id); got != want {
			t.Errorf("DocumentKey(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	key := DocumentKey("book/å")
	for _, tc := range []struct {
		name, collection string
		fields           map[string]any
	}{
		{"bad key", "sources", map[string]any{"id": "another", "position": int64(1)}},
		{"unknown collection", "other", map[string]any{"id": "book/å", "position": int64(1)}},
		{"approval", "concepts", map[string]any{"id": "book/å", "position": int64(1), "approved": true}},
		{"nested field", "concepts", map[string]any{"id": "book/å", "position": int64(1), "labels": []any{map[string]any{"approvedBy": "x"}}}},
		{"negative", "sources", map[string]any{"id": "book/å", "position": int64(-1)}},
		{"missing position", "sources", map[string]any{"id": "book/å"}},
		{"null position", "sources", map[string]any{"id": "book/å", "position": nil}},
		{"empty evidence", "schemes", map[string]any{"id": "book/å", "position": int64(1), "sourceIDs": []any{}}},
		{"null evidence", "concepts", map[string]any{"id": "book/å", "position": int64(1), "labels": []any{map[string]any{"sourceIDs": nil}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decode([]Document{{tc.collection, key, tc.fields}}); err == nil {
				t.Fatalf("accepted %v", tc.fields)
			}
		})
	}
}
