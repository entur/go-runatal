package runatal

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// partnerStructuralCases break the partner fixture structurally while every fact keeps permitted sources, so the
// error comes from the indexing step that both editions share. Each puts the canary in the offending value.
func partnerStructuralCases() []diagnosticCase {
	c := func(i int) func(p obj) obj { return func(p obj) obj { return conceptAt(p, i) } }
	label := func(ci, li int) func(p obj) obj {
		return func(p obj) obj { return c(ci)(p)["labels"].(arr)[li].(obj) }
	}
	set := func(path func(p obj) obj, k string, v any) func(p obj) { return func(p obj) { path(p)[k] = v } }
	root := func(p obj) obj { return p }
	weight := func(p obj) obj { return p["weights"].(arr)[0].(obj) }
	return []diagnosticCase{
		{"unsupported rules profile", set(root, "rulesVersion", canary), ErrUnsupportedVersion, "rulesVersion"},
		{"unsupported capability", set(root, "requiredCapabilities", arr{canary}), ErrUnsupportedVersion, "capabilities"},
		{"malformed publishedAt", set(root, "publishedAt", canary), ErrInvalidSnapshot, "publishedAt"},
		{"duplicate source ID", func(p obj) {
			p["sources"] = append(p["sources"].(arr), obj{"id": "netex", "title": canary, "uri": canary, "audience": "open"})
		}, ErrInvalidSnapshot, "sources[6].id: duplicates sources[0]"},
		{"source title with a control character", func(p obj) {
			p["sources"].(arr)[1].(obj)["title"] = canary + "\x07"
		}, ErrInvalidSnapshot, "sources[1].title"},
		{"perspective ID with a space", func(p obj) {
			p["perspectives"].(arr)[2].(obj)["id"] = "p " + canary
		}, ErrInvalidSnapshot, "perspectives[2].id"},
		{"unknown addressWith", func(p obj) { p["perspectives"].(arr)[0].(obj)["addressWith"] = canary }, ErrInvalidSnapshot, "perspectives[0].addressWith"},
		{"description with NUL", func(p obj) { p["contexts"].(arr)[1].(obj)["description"] = canary + "\x00" }, ErrInvalidSnapshot, "contexts[1].description"},
		{"duplicate standard IRI", func(p obj) {
			p["standards"].(arr)[0].(obj)["iri"] = canary
			p["standards"].(arr)[1].(obj)["iri"] = canary
		}, ErrInvalidSnapshot, "standards[1].iri: duplicates standards[0].iri"},
		{"duplicate concept ID", func(p obj) {
			c(2)(p)["id"] = canary
			c(3)(p)["id"] = canary
		}, ErrInvalidSnapshot, "concepts[3].id: duplicates concepts[2]"},
		{"dangling scheme", set(c(0), "scheme", canary), ErrInvalidSnapshot, "concepts[0].scheme"},
		{"unknown rendering mode", set(c(0), "renderingMode", canary), ErrInvalidSnapshot, "concepts[0].renderingMode"},
		{"duplicate label ID", func(p obj) {
			label(0, 2)(p)["id"] = canary
			label(1, 1)(p)["id"] = canary
		}, ErrInvalidSnapshot, "concepts[1].labels[1].id"},
		{"label form over 128 runes", set(label(0, 2), "form", strings.Repeat(canary, 15)), ErrInvalidSnapshot, "concepts[0].labels[2].form"},
		{"unknown label kind", set(label(0, 2), "kind", canary), ErrInvalidSnapshot, "concepts[0].labels[2].kind"},
		{"unknown label status", set(label(0, 2), "status", canary), ErrInvalidSnapshot, "concepts[0].labels[2].status"},
		{"dangling label perspective", set(label(0, 0), "perspectives", arr{canary}), ErrInvalidSnapshot, "concepts[0].labels[0].perspectives[0]"},
		{"dangling label context", set(label(0, 0), "contexts", arr{canary}), ErrInvalidSnapshot, "concepts[0].labels[0].contexts[0]"},
		{"example with NUL", func(p obj) {
			label(0, 0)(p)["examples"].(arr)[0].(obj)["text"] = canary + "\x00"
		}, ErrInvalidSnapshot, "concepts[0].labels[0].examples[0].text"},
		{"definition over 8 KiB", func(p obj) {
			c(0)(p)["definitions"].(arr)[0].(obj)["text"] = strings.Repeat(canary, 1000)
		}, ErrInvalidSnapshot, "concepts[0].definitions[0].text"},
		{"dangling anchor standard", func(p obj) {
			c(0)(p)["anchors"].(arr)[0].(obj)["standardID"] = canary
		}, ErrInvalidSnapshot, "concepts[0].anchors[0].standardID"},
		{"unknown anchor kind", func(p obj) { c(0)(p)["anchors"].(arr)[0].(obj)["kind"] = canary }, ErrInvalidSnapshot, "concepts[0].anchors[0].kind"},
		{"unknown relation kind", func(p obj) { c(0)(p)["relations"].(arr)[0].(obj)["kind"] = canary }, ErrInvalidSnapshot, "concepts[0].relations[0].kind"},
		{"weight for an unknown entry", set(weight, "entryID", canary), ErrInvalidSnapshot, "weights[0].entryID"},
		{"malformed weight asOf", set(weight, "asOf", canary), ErrInvalidSnapshot, "weights[0].asOf"},
	}
}

// TestPartnerErrorsHoldNoPayloadValues: structural failures of a partner payload, which come from the code paths
// the internal edition uses too, name a path but never a payload value.
func TestPartnerErrorsHoldNoPayloadValues(t *testing.T) {
	for _, tc := range partnerStructuralCases() {
		t.Run(tc.name, func(t *testing.T) {
			p := partnerFixture()
			tc.edit(p)
			e, err := loadPartnerBytes(marshal(t, p))
			if e != nil {
				t.Fatal("accepted")
			}
			wantErr(t, err, tc.want)
			if msg := err.Error(); !strings.Contains(msg, tc.path) || strings.Contains(msg, canary) {
				t.Fatalf("error %q: want path %q and no payload value", msg, tc.path)
			}
		})
	}
}

// partnerQueries returns lookups that reach every indexed form of e for no sender and for every perspective,
// with and without each context, plus the oracle's queries.
func partnerQueries(e *Engine) []Query {
	var qs []Query
	for _, row := range partnerOracle() {
		qs = append(qs, row.q)
	}
	forms := make([]string, 0, len(e.words))
	for form := range e.words {
		forms = append(forms, form)
	}
	slices.Sort(forms)
	senders := append([]string{""}, e.perspectiveIDs...)
	contexts := [][]string{nil}
	for id := range e.contexts {
		contexts = append(contexts, []string{id})
	}
	slices.SortFunc(contexts, func(a, b []string) int { return strings.Compare(strings.Join(a, ","), strings.Join(b, ",")) })
	for _, form := range forms {
		for _, s := range senders {
			for _, ctx := range contexts {
				qs = append(qs, Query{Term: form, Sender: s, Contexts: ctx, Phrase: form + " toget går fra spor 3 bussen venter"})
			}
		}
	}
	return qs
}

// results returns the JSON of every lookup in qs, without the snapshot identity (whose size and digest follow the
// payload bytes).
func results(t *testing.T, e *Engine, qs []Query) []string {
	t.Helper()
	out := make([]string, 0, len(qs))
	for _, q := range qs {
		res, err := e.Lookup(q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		res.Snapshot = Metadata{}
		out = append(out, string(marshal(t, res)))
	}
	return out
}

// addIgnoredMembers puts the canary in an unknown member of every object of v, at every depth.
func addIgnoredMembers(v any) {
	switch x := v.(type) {
	case obj:
		for _, child := range x {
			addIgnoredMembers(child)
		}
		x["internalNote"] = canary + " intern merknad"
		x["x-"+canary] = obj{"sourceIDs": arr{"internal-" + canary}, "audience": "internal"}
	case arr:
		for _, child := range x {
			addIgnoredMembers(child)
		}
	}
}

// TestPartnerResultsHoldNoCanary: a valid partner payload whose every object also carries canary text in members
// the contract ignores serves exactly the results of the plain fixture, and no result contains the canary.
func TestPartnerResultsHoldNoCanary(t *testing.T) {
	plain := mustLoadPartner(t, partnerFixture())
	p := partnerFixture()
	addIgnoredMembers(p)
	body := marshal(t, p)
	if !bytes.Contains(body, []byte(canary)) {
		t.Fatal("no canary in the payload")
	}
	e := mustLoadPartner(t, p)
	qs := partnerQueries(e)
	want, got := results(t, plain, qs), results(t, e, qs)
	for i := range qs {
		if got[i] != want[i] {
			t.Fatalf("%+v: ignored members changed the result:\n got %s\nwant %s", qs[i], got[i], want[i])
		}
		if strings.Contains(got[i], canary) {
			t.Fatalf("%+v: result holds the canary: %s", qs[i], got[i])
		}
	}
	if md := string(marshal(t, e.Metadata())); strings.Contains(md, canary) {
		t.Fatalf("metadata holds the canary: %s", md)
	}
}

// TestPartnerResultsIgnoreOrder is metamorphic: reordering the source catalog, the IDs in every sourceIDs list and
// the concepts changes no partner result.
func TestPartnerResultsIgnoreOrder(t *testing.T) {
	plain := mustLoadPartner(t, partnerFixture())
	qs := partnerQueries(plain)
	want := results(t, plain, qs)
	rng := rand.New(rand.NewPCG(1, 2))
	var shuffleSources func(v any)
	shuffleSources = func(v any) {
		switch x := v.(type) {
		case obj:
			for k, child := range x {
				if l, ok := child.(arr); ok && k == "sourceIDs" {
					rng.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
				}
				shuffleSources(child)
			}
		case arr:
			for _, child := range x {
				shuffleSources(child)
			}
		}
	}
	for round := range 5 {
		p := partnerFixture()
		for _, key := range []string{"sources", "concepts"} {
			l := p[key].(arr)
			rng.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
		}
		shuffleSources(p)
		got := results(t, mustLoadPartner(t, p), qs)
		for i := range qs {
			if got[i] != want[i] {
				t.Fatalf("round %d, %+v: order changed the result:\n got %s\nwant %s", round, qs[i], got[i], want[i])
			}
		}
	}
}

// TestPartnerRejectsWhatInternalServes is metamorphic across editions: each canary fact, permitted only
// internally, reaches internal results when the same graph is published as the internal edition, and makes the
// partner edition of that graph fail to load at all. A partner engine therefore never serves a graph that differs
// from the validated partner payload.
func TestPartnerRejectsWhatInternalServes(t *testing.T) {
	visible := map[string]Query{
		"concept backing":       {Term: canary},
		"preferred label":       {Term: canary},
		"alternative label":     {Term: canary},
		"hidden label":          {Term: canary},
		"anchor association":    {Term: canary},
		"standard content":      {Term: canary},
		"documentation pointer": {Term: canary},
	}
	for _, f := range partnerFacts() {
		t.Run(f.kind, func(t *testing.T) {
			p := partnerFixture()
			fact, path := f.add(p)
			p["sources"] = append(p["sources"].(arr), internalSource())
			fact["sourceIDs"] = arr{"internal-" + canary}
			e, err := loadPartnerBytes(marshal(t, p))
			wantPartnerReject(t, e, err, path+"[0]")

			p["edition"] = "internal"
			body := marshal(t, p)
			m := partnerManifestFor(body)
			m.Edition = EditionInternal
			ie, err := loadWith(body, m, InternalView)
			if err != nil {
				t.Fatalf("internal edition: %v", err)
			}
			q, ok := visible[f.kind]
			if !ok {
				return
			}
			res, err := ie.Lookup(q)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(marshal(t, res)), canary) {
				t.Fatalf("the internal result does not show the canary fact: %s", marshal(t, res))
			}
		})
	}
}

// TestPartnerSender: sender=entur-internal on a partner engine reaches nothing beyond the partner graph. The
// perspective exists in a partner payload only with a permitted description.
func TestPartnerSender(t *testing.T) {
	const internal = "entur-internal"
	t.Run("absent perspective", func(t *testing.T) {
		e := mustLoadPartner(t, partnerFixture())
		for _, q := range []Query{{Term: "rute", Sender: internal}, {Term: "rute", Recipient: internal}} {
			if _, err := e.Lookup(q); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%+v: %v", q, err)
			}
		}
	})
	t.Run("unpermitted description", func(t *testing.T) {
		p := partnerFixture()
		p["sources"] = append(p["sources"].(arr), internalSource())
		p["perspectives"] = append(p["perspectives"].(arr), obj{"id": internal, "addressWith": "preferredTerm",
			"description": canary + " Entur-ansatte", "sourceIDs": arr{"internal-" + canary}})
		e, err := loadPartnerBytes(marshal(t, p))
		wantPartnerReject(t, e, err, "perspectives[3].sourceIDs[0]")
	})
	t.Run("permitted description", func(t *testing.T) {
		p := partnerFixture()
		p["perspectives"] = append(p["perspectives"].(arr), obj{"id": internal, "addressWith": "preferredTerm",
			"standardVocabulary": true, "description": "Entur-ansatte.", "sourceIDs": arr{"entur-partner-docs"}})
		e := mustLoadPartner(t, p)
		concepts := map[string]bool{}
		for _, c := range p["concepts"].(arr) {
			concepts[c.(obj)["id"].(string)] = true
		}
		// Every word of the internal fixture and of the partner fixture, said by and to entur-internal.
		terms := slices.Collect(func(yield func(string) bool) {
			for form := range mustInternal(t).words {
				if !yield(form) {
					return
				}
			}
			for form := range e.words {
				if !yield(form) {
					return
				}
			}
		})
		slices.Sort(terms)
		reached := 0
		for _, term := range slices.Compact(terms) {
			for _, q := range []Query{{Term: term, Sender: internal}, {Term: term, Recipient: internal}} {
				res, err := e.Lookup(q)
				if err != nil {
					t.Fatalf("%+v: %v", q, err)
				}
				neutral, err := e.Lookup(Query{Term: term})
				if err != nil {
					t.Fatal(err)
				}
				// The sender scores and the recipient renders, but neither changes which referents match.
				got, want := ids(slices.Concat(res.Candidates, res.Alternatives)), ids(slices.Concat(neutral.Candidates, neutral.Alternatives))
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("%+v: referents %v, neutral %v", q, got, want)
				}
				for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
					reached++
					if !concepts[c.ConceptID] {
						t.Errorf("%+v: concept %s is not in the partner payload", q, c.ConceptID)
					}
					for _, s := range c.Sources {
						if !permittedForPartners(&wireSource{Audience: &s.Audience, Classification: nonEmpty(s.Classification)}) {
							t.Errorf("%+v: source %s is not permitted", q, s.ID)
						}
					}
				}
			}
		}
		if reached == 0 {
			t.Fatal("no lookup reached the partner graph")
		}
	})
}
