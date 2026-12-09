package runatal

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// internalSource is a catalog record that is not permitted for partners. Its ID, title and URI carry the canary.
func internalSource() obj {
	return obj{"id": "internal-" + canary, "title": canary + " intern ordbok", "uri": "https://" + canary + ".example/",
		"audience": "internal", "classification": "internal"}
}

// sourceVariant sets the sourceIDs of one fact. name says how; the permitted variant keeps the fixture valid.
type sourceVariant struct {
	name string
	set  func(p, fact obj)
	// suffix is what the error path adds after the fact's sourceIDs path.
	suffix string
}

func sourceVariants() []sourceVariant {
	return []sourceVariant{
		{"omitted", func(_, f obj) { delete(f, "sourceIDs") }, ""},
		{"explicitly empty", func(_, f obj) { f["sourceIDs"] = arr{} }, ""},
		{"null", func(_, f obj) { f["sourceIDs"] = nil }, ""},
		{"one unpermitted among permitted", func(p, f obj) {
			p["sources"] = append(p["sources"].(arr), internalSource())
			f["sourceIDs"] = arr{"entur-glossary", "internal-" + canary, "netex"}
		}, "[1]"},
		{"one unknown among permitted", func(_, f obj) { f["sourceIDs"] = arr{"entur-glossary", "unknown-" + canary} }, "[1]"},
	}
}

// partnerFact adds one new fact of a kind to the fixture, with canaries in its text and IDs, and returns it (the
// record that holds its sourceIDs) and the path of its sourceIDs. With permitted sources the fixture stays valid.
type partnerFact struct {
	kind string
	add  func(p obj) (fact obj, path string)
}

func partnerFacts() []partnerFact {
	c := conceptAt
	push := func(o obj, key string, v obj) int {
		l, _ := o[key].(arr)
		o[key] = append(l, v)
		return len(l)
	}
	permitted := func() arr { return arr{"entur-glossary"} }
	return []partnerFact{
		{"concept backing", func(p obj) (obj, string) {
			f := obj{"id": "c-" + canary, "scheme": "pt", "sourceIDs": permitted(), "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": "c-nb-" + canary, "form": canary, "language": "nb", "sourceIDs": permitted()}}}
			i := push(p, "concepts", f)
			return f, fmt.Sprintf("concepts[%d].sourceIDs", i)
		}},
		{"preferred label", func(p obj) (obj, string) {
			f := obj{"id": "pl-" + canary, "form": canary, "language": "nn", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].preferredLabels[%d].sourceIDs", push(c(p, 0), "preferredLabels", f))
		}},
		{"alternative label", func(p obj) (obj, string) {
			f := obj{"id": "l-" + canary, "form": canary, "language": "nb", "kind": "alternative", "status": "preferred",
				"abbreviationOf": canary, "perspectives": arr{"passenger"}, "contexts": arr{"mode-rail"}, "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].labels[%d].sourceIDs", push(c(p, 0), "labels", f))
		}},
		{"hidden label", func(p obj) (obj, string) {
			f := obj{"id": "h-" + canary, "form": canary, "kind": "hidden", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[1].labels[%d].sourceIDs", push(c(p, 1), "labels", f))
		}},
		{"example", func(p obj) (obj, string) {
			label := c(p, 0)["labels"].(arr)[0].(obj)
			f := obj{"id": "x-" + canary, "text": "toget går fra " + canary, "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].labels[0].examples[%d].sourceIDs", push(label, "examples", f))
		}},
		{"definition", func(p obj) (obj, string) {
			f := obj{"language": "en", "text": canary + " definition", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].definitions[%d].sourceIDs", push(c(p, 0), "definitions", f))
		}},
		{"scope note", func(p obj) (obj, string) {
			f := obj{"language": "en", "text": canary + " scope", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].scopeNotes[%d].sourceIDs", push(c(p, 0), "scopeNotes", f))
		}},
		{"anchor association", func(p obj) (obj, string) {
			push(p, "standards", obj{"id": "std-" + canary, "iri": "https://" + canary + ".example/#X", "standard": "NeTEx",
				"name": canary, "english": canary + " english", "definition": canary, "sourceIDs": arr{"netex"}})
			f := obj{"standardID": "std-" + canary, "kind": "close", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[0].anchors[%d].sourceIDs", push(c(p, 0), "anchors", f))
		}},
		{"standard content", func(p obj) (obj, string) {
			f := obj{"id": "std-" + canary, "iri": "https://" + canary + ".example/#X", "standard": "NeTEx",
				"name": canary, "english": canary + " english", "definition": canary, "sourceIDs": permitted()}
			i := push(p, "standards", f)
			push(c(p, 1), "anchors", obj{"standardID": "std-" + canary, "kind": "close", "sourceIDs": arr{"netex"}})
			return f, fmt.Sprintf("standards[%d].sourceIDs", i)
		}},
		{"documentation pointer", func(p obj) (obj, string) {
			f := obj{"id": "std-doc-" + canary, "iri": "https://" + canary + ".example/#D", "standard": "NeTEx", "name": canary,
				"documentation": "https://" + canary + ".example/doc", "sourceIDs": permitted()}
			return f, fmt.Sprintf("standards[%d].sourceIDs", push(p, "standards", f))
		}},
		{"relation", func(p obj) (obj, string) {
			f := obj{"kind": "related", "targetID": "line", "sourceIDs": permitted()}
			return f, fmt.Sprintf("concepts[1].relations[%d].sourceIDs", push(c(p, 1), "relations", f))
		}},
		{"nonzero weight", func(p obj) (obj, string) {
			f := obj{"entryID": "quay-stopp", "observed": 10, "editorial": 20, "asOf": "2026-11-29T00:00:00Z", "sourceIDs": permitted()}
			return f, fmt.Sprintf("weights[%d].sourceIDs", push(p, "weights", f))
		}},
		{"zero weight", func(p obj) (obj, string) {
			f := obj{"entryID": "quay-kai", "asOf": "2026-11-29T00:00:00Z", "sourceIDs": permitted()}
			return f, fmt.Sprintf("weights[%d].sourceIDs", push(p, "weights", f))
		}},
		{"perspective description", func(p obj) (obj, string) {
			f := obj{"id": "p-" + canary, "addressWith": "preferredTerm", "description": canary, "sourceIDs": permitted()}
			return f, fmt.Sprintf("perspectives[%d].sourceIDs", push(p, "perspectives", f))
		}},
		{"context description", func(p obj) (obj, string) {
			f := obj{"id": "ctx-" + canary, "description": canary, "sourceIDs": permitted()}
			return f, fmt.Sprintf("contexts[%d].sourceIDs", push(p, "contexts", f))
		}},
		{"scheme description", func(p obj) (obj, string) {
			f := obj{"id": "s-" + canary, "description": canary, "sourceIDs": permitted()}
			return f, fmt.Sprintf("schemes[%d].sourceIDs", push(p, "schemes", f))
		}},
	}
}

// wantPartnerReject fails unless err rejects the whole partner artifact under a partner rule, at path, without
// quoting the canary.
func wantPartnerReject(t *testing.T, e *Engine, err error, path string) {
	t.Helper()
	if e != nil || !errors.Is(err, ErrInvalidSnapshot) || !errors.Is(err, ErrPartnerProvenance) {
		t.Fatalf("engine %v, error %v: want a partner-provenance rejection", e != nil, err)
	}
	if msg := err.Error(); !strings.Contains(msg, path+":") || strings.Contains(msg, canary) {
		t.Fatalf("error %q: want path %q and no payload value", msg, path)
	}
}

func TestPartnerFixtureLoads(t *testing.T) {
	e := mustLoadPartner(t, partnerFixture())
	md := e.Metadata()
	if md.View != PartnerView || md.Edition != EditionPartner || md.Concepts != 5 || md.Sources != 6 || md.Sequence != 3 {
		t.Fatalf("metadata %+v", md)
	}
	// An internal engine refuses the partner snapshot, and a partner engine an internal payload.
	body := marshal(t, partnerFixture())
	_, err := loadWith(body, partnerManifestFor(body), InternalView)
	wantErr(t, err, ErrEditionMismatch)
	ib := marshal(t, testPayload())
	_, err = loadPartnerBytes(ib)
	wantErr(t, err, ErrInvalidSnapshot)
}

// TestPartnerFactRules: for every fact kind, a fixture that is valid except for one fact that is unsourced,
// explicitly empty or null, or sourced by one unpermitted or unknown source among permitted ones, is rejected
// whole, at that fact, without its text.
func TestPartnerFactRules(t *testing.T) {
	for _, f := range partnerFacts() {
		t.Run(f.kind, func(t *testing.T) {
			p := partnerFixture()
			f.add(p)
			if _, err := loadPartnerBytes(marshal(t, p)); err != nil {
				t.Fatalf("with permitted sources: %v", err)
			}
			for _, v := range sourceVariants() {
				t.Run(v.name, func(t *testing.T) {
					p := partnerFixture()
					fact, path := f.add(p)
					v.set(p, fact)
					e, err := loadPartnerBytes(marshal(t, p))
					wantPartnerReject(t, e, err, path+v.suffix)
				})
			}
		})
	}
}

// TestPartnerExistingFactsNeedOwnSources removes the own sources of each existing fact of the fixture in turn: no
// fact falls back to its concept's or label's sources.
func TestPartnerExistingFactsNeedOwnSources(t *testing.T) {
	type slot struct {
		path string
		get  func(p obj) obj
	}
	c0 := func(p obj) obj { return conceptAt(p, 0) }
	elem := func(o obj, key string, i int) obj { return o[key].(arr)[i].(obj) }
	slots := []slot{
		{"concepts[0].sourceIDs", c0},
		{"concepts[0].preferredLabels[1].sourceIDs", func(p obj) obj { return elem(c0(p), "preferredLabels", 1) }},
		{"concepts[0].labels[2].sourceIDs", func(p obj) obj { return elem(c0(p), "labels", 2) }},
		{"concepts[0].labels[0].examples[0].sourceIDs", func(p obj) obj { return elem(elem(c0(p), "labels", 0), "examples", 0) }},
		{"concepts[0].definitions[0].sourceIDs", func(p obj) obj { return elem(c0(p), "definitions", 0) }},
		{"concepts[0].scopeNotes[0].sourceIDs", func(p obj) obj { return elem(c0(p), "scopeNotes", 0) }},
		{"concepts[0].anchors[0].sourceIDs", func(p obj) obj { return elem(c0(p), "anchors", 0) }},
		{"concepts[0].relations[0].sourceIDs", func(p obj) obj { return elem(c0(p), "relations", 0) }},
		{"concepts[4].labels[1].sourceIDs", func(p obj) obj { return elem(conceptAt(p, 4), "labels", 1) }}, // hidden
		{"standards[4].sourceIDs", func(p obj) obj { return elem(p, "standards", 4) }},
		{"weights[0].sourceIDs", func(p obj) obj { return elem(p, "weights", 0) }},
		{"weights[1].sourceIDs", func(p obj) obj { return elem(p, "weights", 1) }}, // a zero weight
		{"perspectives[1].sourceIDs", func(p obj) obj { return elem(p, "perspectives", 1) }},
		{"contexts[1].sourceIDs", func(p obj) obj { return elem(p, "contexts", 1) }},
		{"schemes[0].sourceIDs", func(p obj) obj { return elem(p, "schemes", 0) }},
	}
	for _, s := range slots {
		t.Run(s.path, func(t *testing.T) {
			p := partnerFixture()
			delete(s.get(p), "sourceIDs")
			e, err := loadPartnerBytes(marshal(t, p))
			wantPartnerReject(t, e, err, s.path)
		})
	}
	// A perspective, context or scheme without a description needs no sources.
	if _, err := loadPartnerBytes(marshal(t, partnerFixture())); err != nil {
		t.Fatal(err)
	}
}

func TestPermittedForPartners(t *testing.T) {
	s := func(v string) *string { return &v }
	audiences := []struct {
		name  string
		value *string
		ok    bool
	}{
		{"open", s("open"), true}, {"partner", s("partner"), true}, {"internal", s("internal"), false},
		{"absent", nil, false}, {"unknown", s("public"), false}, {"capitalised", s("Open"), false},
		{"padded", s(" partner"), false}, {"restricted", s("restricted"), false},
	}
	classifications := []struct {
		name  string
		value *string
		ok    bool
	}{
		{"absent", nil, true}, {"open", s("open"), true}, {"internal", s("internal"), false},
		{"restricted", s("restricted"), false}, {"unknown", s("confidential"), false}, {"localised", s("Åpen"), false},
		{"capitalised", s("OPEN"), false},
	}
	for _, a := range audiences {
		for _, c := range classifications {
			src := wireSource{ID: "s", Title: "t", Audience: a.value, Classification: c.value}
			if got, want := permittedForPartners(&src), a.ok && c.ok; got != want {
				t.Errorf("audience %s, classification %s: %v, want %v", a.name, c.name, got, want)
			}
		}
	}
}

// TestPartnerPermissionMatrix loads the fixture with the examples' only source set to each audience and
// classification, absent and null included: only permitted combinations load; the others reject at the example.
func TestPartnerPermissionMatrix(t *testing.T) {
	const absent = "\x00absent"
	audiences := map[string]bool{"open": true, "partner": true, "internal": false, absent: false, "": false,
		"public": false, "Partner": false}
	classifications := map[string]bool{absent: true, "": true, "open": true, "internal": false, "restricted": false,
		"secret": false, "Open": false}
	for a, aok := range audiences {
		for c, cok := range classifications {
			p := partnerFixture()
			src := p["sources"].(arr)[4].(obj) // entur-examples
			for key, v := range map[string]string{"audience": a, "classification": c} {
				switch v {
				case absent:
					delete(src, key)
				case "":
					src[key] = nil // null means absent
				default:
					src[key] = v
				}
			}
			_, err := loadPartnerBytes(marshal(t, p))
			switch {
			case aok && cok && err != nil:
				t.Errorf("audience %q, classification %q: %v", a, c, err)
			case !(aok && cok) && !errors.Is(err, ErrPartnerProvenance):
				t.Errorf("audience %q, classification %q: error %v, want a partner rejection", a, c, err)
			case !(aok && cok) && !strings.Contains(err.Error(), "concepts[0].labels[0].examples[0].sourceIDs[0]:"):
				t.Errorf("audience %q, classification %q: error %v does not name the example", a, c, err)
			}
		}
	}
}

// TestPartnerCatalogHoldsOnlyPermittedSources: a partner artifact carries no unpermitted source record, even one
// that no fact names.
func TestPartnerCatalogHoldsOnlyPermittedSources(t *testing.T) {
	p := partnerFixture()
	p["sources"] = append(p["sources"].(arr), internalSource())
	e, err := loadPartnerBytes(marshal(t, p))
	wantPartnerReject(t, e, err, "sources[6]")
	// Two records with one ID, one of them unpermitted: the fact naming it is rejected before the duplicate.
	p = partnerFixture()
	dup := internalSource()
	dup["id"] = "entur-glossary"
	p["sources"] = append(p["sources"].(arr), dup)
	e, err = loadPartnerBytes(marshal(t, p))
	wantPartnerReject(t, e, err, "contexts[1].sourceIDs[0]")
}

// TestPartnerDerivedNames: a derived standard or English entry and the standard display need a permitted anchor
// association and permitted standard content.
func TestPartnerDerivedNames(t *testing.T) {
	e := mustLoadPartner(t, partnerFixture())
	for _, term := range []string{"Quay", "stop place"} {
		res, err := e.Lookup(Query{Term: term})
		if err != nil || len(res.Candidates) != 1 || res.Candidates[0].StandardName == "" {
			t.Fatalf("%q: %+v, %v", term, res, err)
		}
	}
	cases := []struct {
		name string
		edit func(p obj)
		path string
	}{
		{"permitted content, unpermitted association", func(p obj) {
			p["sources"] = append(p["sources"].(arr), internalSource())
			conceptAt(p, 0)["anchors"].(arr)[0].(obj)["sourceIDs"] = arr{"internal-" + canary}
		}, "concepts[0].anchors[0].sourceIDs[0]"},
		{"permitted content, association without sources", func(p obj) {
			delete(conceptAt(p, 0)["anchors"].(arr)[0].(obj), "sourceIDs")
		}, "concepts[0].anchors[0].sourceIDs"},
		{"unpermitted content, permitted association", func(p obj) {
			p["sources"] = append(p["sources"].(arr), internalSource())
			p["standards"].(arr)[0].(obj)["sourceIDs"] = arr{"netex", "internal-" + canary}
		}, "standards[0].sourceIDs[1]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := partnerFixture()
			tc.edit(p)
			e, err := loadPartnerBytes(marshal(t, p))
			wantPartnerReject(t, e, err, tc.path)
		})
	}
}

// TestPartnerStandardPointer: a partner pointer shows its bundle and exactly the bundle's own sources.
func TestPartnerStandardPointer(t *testing.T) {
	res, err := committedPartnerEngine(t).Lookup(Query{Term: "journeypattern", Sender: "passenger"})
	if err != nil || res.Missing || len(res.StandardPointers) != 1 {
		t.Fatalf("lookup: %v, %+v", err, res)
	}
	sp := res.StandardPointers[0]
	if want := (Standard{Scheme: "NeTEx", Name: "JourneyPattern", IRI: "https://netex-cen.eu/ontology#JourneyPattern",
		Documentation: "https://example.org/netex/JourneyPattern"}); sp.Standard != want {
		t.Errorf("standard = %+v, want %+v", sp.Standard, want)
	}
	var ids []string
	for _, s := range sp.Sources {
		ids = append(ids, s.ID)
	}
	if want := []string{"entur-partner-docs", "netex"}; !slices.Equal(ids, want) {
		t.Errorf("sources %v, want %v", ids, want)
	}
}

// TestPartnerRelationTarget: an edge to a concept that is not in the payload rejects the artifact.
func TestPartnerRelationTarget(t *testing.T) {
	p := partnerFixture()
	conceptAt(p, 0)["relations"].(arr)[0].(obj)["targetID"] = "c-" + canary
	e, err := loadPartnerBytes(marshal(t, p))
	wantPartnerReject(t, e, err, "concepts[0].relations[0].targetID")
}

// TestPartnerEngineHoldsOnlyOwnSources: every source set in a partner engine is exactly the list its own fact
// declares. Nothing is inherited from a concept or label, and every source is permitted.
func TestPartnerEngineHoldsOnlyOwnSources(t *testing.T) {
	p := partnerFixture()
	e := mustLoadPartner(t, p)
	ids := func(set []int) []string {
		out := make([]string, 0, len(set))
		for _, i := range set {
			out = append(out, e.sources[i].ID)
		}
		slices.Sort(out)
		return out
	}
	declared := func(o obj) []string {
		var out []string
		for _, id := range o["sourceIDs"].(arr) {
			out = append(out, id.(string))
		}
		slices.Sort(out)
		return out
	}
	check := func(what string, got []int, want []string) {
		t.Helper()
		if g := ids(got); !slices.Equal(g, want) {
			t.Errorf("%s: sources %v, declared %v", what, g, want)
		}
	}
	for _, s := range e.sources {
		if !permittedForPartners(&wireSource{Audience: &s.Audience, Classification: nonEmpty(s.Classification)}) {
			t.Errorf("source %s is not permitted", s.ID)
		}
	}
	facts := map[string]obj{} // preferred label and label IDs -> record
	standards := map[string]obj{}
	for _, s := range p["standards"].(arr) {
		standards[s.(obj)["id"].(string)] = s.(obj)
	}
	for ci, wc := range p["concepts"].(arr) {
		wc := wc.(obj)
		c := &e.concepts[ci]
		check(c.id, c.sources, declared(wc))
		for _, l := range wc["preferredLabels"].(arr) {
			facts[l.(obj)["id"].(string)] = l.(obj)
			if l.(obj)["language"] == "nb" {
				check(c.id+" prefNb", c.prefNbSources, declared(l.(obj)))
				check(c.id+" prefFallback", c.prefFallbackSources, declared(l.(obj)))
			}
		}
		labels, _ := wc["labels"].(arr)
		for li, l := range labels {
			facts[l.(obj)["id"].(string)] = l.(obj)
			check(c.id+" render label", c.labels[li].sources, declared(l.(obj)))
		}
		if defs, ok := wc["definitions"].(arr); ok {
			check(c.id+" definition", c.definition.sources, declared(defs[0].(obj)))
		}
		if scopes, ok := wc["scopeNotes"].(arr); ok {
			check(c.id+" scope", c.scope.sources, declared(scopes[0].(obj)))
		}
		relations, _ := wc["relations"].(arr)
		if len(c.related) != len(relations) {
			t.Errorf("%s: %d relations kept of %d", c.id, len(c.related), len(relations))
		}
		for ri, r := range c.related {
			check(c.id+" relation", r.sources, declared(relations[ri].(obj)))
		}
		anchor := wc["anchors"].(arr)[0].(obj)
		check(c.id+" standard association", c.standard.association, declared(anchor))
		check(c.id+" standard content", c.standard.content, declared(standards[anchor["standardID"].(string)]))
	}
	weights := map[string]obj{}
	for _, w := range p["weights"].(arr) {
		weights[w.(obj)["entryID"].(string)] = w.(obj)
	}
	for _, en := range e.entries {
		if f, ok := facts[en.id]; ok {
			check(en.id, en.sources, declared(f))
			examples, _ := f["examples"].(arr)
			for xi, x := range examples {
				check(en.id+" example", en.examples[xi].sources, declared(x.(obj)))
			}
		} else if !strings.HasPrefix(en.id, "derived ") || len(en.sources) == 0 || len(en.standardSources) == 0 {
			t.Errorf("entry %s: sources %v, standard sources %v", en.id, en.sources, en.standardSources)
		}
		if w, ok := weights[en.id]; ok && (en.observed != 0 || en.editorial != 0) {
			check(en.id+" weight", en.weightSources, declared(w))
		}
	}
}

// TestPartnerDetailSources: on every lookup that reaches a form of the partner fixture, a meaning's detail sources
// are permitted catalog sources.
func TestPartnerDetailSources(t *testing.T) {
	e := committedPartnerEngine(t)
	shown := 0
	for _, q := range partnerQueries(e) {
		res, err := e.Lookup(q)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
			for _, s := range c.DetailSources {
				shown++
				if !permittedForPartners(&wireSource{Audience: &s.Audience, Classification: nonEmpty(s.Classification)}) ||
					!slices.ContainsFunc(e.sources, func(x Source) bool { return x == s }) {
					t.Fatalf("%+v: %s: detail source %+v", q, c.ConceptID, s)
				}
			}
		}
	}
	if shown == 0 {
		t.Fatal("no lookup shows a detail source")
	}
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// TestPartnerBuilderNeverInherits runs the indexing step without checkPartner: in the partner edition the builder
// itself refuses an omitted list and an unpermitted source, so no code path can index an inherited or unpermitted
// set even if the up-front check missed one.
func TestPartnerBuilderNeverInherits(t *testing.T) {
	cases := map[string]func(p obj){
		"label":          func(p obj) { delete(conceptAt(p, 0)["labels"].(arr)[2].(obj), "sourceIDs") },
		"preferred":      func(p obj) { delete(conceptAt(p, 0)["preferredLabels"].(arr)[0].(obj), "sourceIDs") },
		"example":        func(p obj) { delete(conceptAt(p, 0)["labels"].(arr)[0].(obj)["examples"].(arr)[0].(obj), "sourceIDs") },
		"definition":     func(p obj) { delete(conceptAt(p, 0)["definitions"].(arr)[0].(obj), "sourceIDs") },
		"scope note":     func(p obj) { delete(conceptAt(p, 0)["scopeNotes"].(arr)[0].(obj), "sourceIDs") },
		"anchor":         func(p obj) { delete(conceptAt(p, 0)["anchors"].(arr)[0].(obj), "sourceIDs") },
		"relation":       func(p obj) { delete(conceptAt(p, 0)["relations"].(arr)[0].(obj), "sourceIDs") },
		"zero weight":    func(p obj) { delete(p["weights"].(arr)[1].(obj), "sourceIDs") },
		"description":    func(p obj) { delete(p["contexts"].(arr)[1].(obj), "sourceIDs") },
		"unpermitted":    func(p obj) { p["sources"].(arr)[2].(obj)["audience"] = "internal" },
		"no audience":    func(p obj) { delete(p["sources"].(arr)[2].(obj), "audience") },
		"classification": func(p obj) { p["sources"].(arr)[2].(obj)["classification"] = "restricted" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := partnerFixture()
			edit(p)
			body := marshal(t, p)
			var w wirePayload
			if err := decodeStrict(body, &w); err != nil {
				t.Fatal(err)
			}
			if checkPartner(&w) == nil {
				t.Fatal("checkPartner accepted the edit")
			}
			m := partnerManifestFor(body)
			b := newBuilder(PartnerView)
			if err := b.header(&w, &m); err != nil {
				t.Fatal(err)
			}
			if err := b.index(&w); !errors.Is(err, ErrPartnerProvenance) || !errors.Is(err, ErrInvalidSnapshot) {
				t.Fatalf("index: %v", err)
			}
			// The internal builder takes the same edit (an internal edition may inherit).
			ib := newBuilder(InternalView)
			if err := ib.index(&w); err != nil {
				t.Fatalf("internal index: %v", err)
			}
		})
	}
}
