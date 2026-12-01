package runatal

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"testing"
)

// FuzzLoadPartner loads partner payloads made by a structured mutator over the valid partner fixture (ops and
// text), or raw payload bytes under a matching partner manifest (raw). Load must not panic, must fail only with
// ErrInvalidSnapshot or ErrUnsupportedVersion, and must never accept a payload in which a fact lacks its own
// permitted provenance: partnerViolation, an independent check over the raw JSON, confirms every accepted payload.
// Lookups on an accepted engine return only permitted sources.
func FuzzLoadPartner(f *testing.F) {
	f.Add([]byte{}, "", []byte{})
	for op := range byte(mutationOps) {
		for _, slot := range []byte{0, 3, 9, 17, 30, 44} {
			f.Add([]byte{slot, op}, "internal", []byte{})
		}
	}
	f.Add([]byte{0, 9, 5, 3}, "fz", []byte{})           // add a permitted source, then cite it
	f.Add([]byte{1, 10, 1, 0}, "beskrivelse", []byte{}) // describe a record, then drop its sources
	f.Add([]byte{}, "", marshal(f, partnerFixture()))
	f.Fuzz(func(t *testing.T, ops []byte, text string, raw []byte) {
		body := raw
		if len(raw) == 0 {
			p := partnerFixture()
			mutatePartner(p, ops, text)
			b, err := json.Marshal(p, json.Deterministic(true))
			if err != nil {
				return // text is not valid UTF-8
			}
			body = b
		}
		e, err := loadPartnerBytes(body)
		if err != nil {
			if !errors.Is(err, ErrInvalidSnapshot) && !errors.Is(err, ErrUnsupportedVersion) {
				t.Fatalf("unexpected error class: %v", err)
			}
			if errors.Is(err, ErrPartnerProvenance) && !errors.Is(err, ErrInvalidSnapshot) {
				t.Fatalf("a partner rejection must be an invalid snapshot: %v", err)
			}
			return
		}
		if v := partnerViolation(body); v != "" {
			t.Fatalf("accepted a partner payload where %s", v)
		}
		for form := range e.words {
			res, err := e.Lookup(Query{Term: form})
			if err != nil {
				t.Fatalf("lookup %q: %v", form, err)
			}
			for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
				for _, s := range c.Sources {
					if !permittedForPartners(&wireSource{Audience: &s.Audience, Classification: nonEmpty(s.Classification)}) {
						t.Fatalf("lookup %q returned source %q", form, s.ID)
					}
				}
			}
		}
	})
}

// mutationOps is the number of mutations mutatePartner knows.
const mutationOps = 20

// mutatePartner applies one mutation per pair of op bytes (object slot, mutation) to p. Slots are the objects of
// p in a fixed walk order, recomputed after each mutation. text is the value that mutations write.
func mutatePartner(p obj, ops []byte, text string) {
	added := 0
	for i := 0; i+1 < len(ops); i += 2 {
		slots := objects(p)
		o := slots[int(ops[i])%len(slots)]
		other := slots[(int(ops[i])+1)%len(slots)]
		added++
		id := fmt.Sprintf("fz-%d", added)
		switch ops[i+1] % mutationOps {
		case 0:
			delete(o, "sourceIDs")
		case 1:
			o["sourceIDs"] = arr{}
		case 2:
			o["sourceIDs"] = nil
		case 3:
			l, _ := o["sourceIDs"].(arr)
			o["sourceIDs"] = append(slices.Clone(l), text)
		case 4:
			p["sources"] = append(p["sources"].(arr), obj{"id": "internal-src", "title": "Intern", "audience": "internal"})
			o["sourceIDs"] = arr{"entur-glossary", "internal-src"}
		case 5:
			o["audience"] = text
		case 6:
			delete(o, "audience")
		case 7:
			o["classification"] = text
		case 8:
			o["classification"] = nil
		case 9:
			p["sources"] = append(p["sources"].(arr), obj{"id": text, "title": "Fuzz", "audience": "partner"})
		case 10:
			o["description"] = text
		case 11:
			o["labels"] = append(asArr(o["labels"]), obj{"id": id, "form": text, "kind": "alternative"})
		case 12:
			o["examples"] = append(asArr(o["examples"]), obj{"id": id, "text": text})
		case 13:
			o["kind"] = text
		case 14:
			o["targetID"] = text
		case 15:
			p["weights"] = append(asArr(p["weights"]), obj{"entryID": text, "observed": 1, "asOf": "2026-11-29T00:00:00Z"})
		case 16:
			o["sourceIDs"] = arr{"netex", "netex"}
		case 17:
			if l, ok := other["sourceIDs"].(arr); ok {
				o["sourceIDs"] = slices.Clone(l)
			}
		case 18:
			o["audience"] = nil
		case 19:
			o["definitions"] = append(asArr(o["definitions"]), obj{"language": "en", "text": text})
		}
	}
}

func asArr(v any) arr {
	l, _ := v.(arr)
	return l
}

// objects returns every object in v, depth first, in a fixed order (sorted member names).
func objects(v any) []obj {
	var out []obj
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case obj:
			out = append(out, x)
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(x[k])
			}
		case arr:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(v)
	return out
}

// partnerViolation checks a partner payload's raw JSON against the partner rules, independently of the loader:
// every source permitted, every fact with its own nonempty sourceIDs naming permitted sources only, and every
// relation targeting a concept of the payload. It returns "" when the payload follows them.
func partnerViolation(body []byte) string {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return "the payload is not a JSON object"
	}
	list := func(o map[string]any, key string) ([]map[string]any, string) {
		v, ok := o[key]
		if !ok || v == nil {
			return nil, ""
		}
		items, ok := v.([]any)
		if !ok {
			return nil, key + " is not an array"
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				return nil, key + " holds a non-object"
			}
			out = append(out, m)
		}
		return out, ""
	}
	sources, bad := list(root, "sources")
	if bad != "" {
		return bad
	}
	permitted := map[string]bool{}
	for i, s := range sources {
		aud, _ := s["audience"].(string)
		cls, hasCls := s["classification"]
		ok := (aud == "open" || aud == "partner") && (!hasCls || cls == nil || cls == "open")
		if !ok {
			return fmt.Sprintf("sources[%d] is not permitted", i)
		}
		id, _ := s["id"].(string)
		permitted[id] = true
	}
	own := func(o map[string]any, what string) string {
		v, ok := o["sourceIDs"]
		ids, isList := v.([]any)
		if !ok || !isList || len(ids) == 0 {
			return what + " has no own sources"
		}
		for _, id := range ids {
			if s, ok := id.(string); !ok || !permitted[s] {
				return what + " names an unpermitted source"
			}
		}
		return ""
	}
	for _, key := range []string{"perspectives", "contexts", "schemes"} {
		recs, bad := list(root, key)
		if bad != "" {
			return bad
		}
		for i, r := range recs {
			d, described := r["description"]
			_, sourced := r["sourceIDs"]
			if (described && d != nil) || sourced {
				if v := own(r, fmt.Sprintf("%s[%d]", key, i)); v != "" {
					return v
				}
			}
		}
	}
	for _, key := range []string{"standards", "weights"} {
		recs, bad := list(root, key)
		if bad != "" {
			return bad
		}
		for i, r := range recs {
			if v := own(r, fmt.Sprintf("%s[%d]", key, i)); v != "" {
				return v
			}
		}
	}
	concepts, bad := list(root, "concepts")
	if bad != "" {
		return bad
	}
	conceptIDs := map[string]bool{}
	for _, c := range concepts {
		id, _ := c["id"].(string)
		conceptIDs[id] = true
	}
	for ci, c := range concepts {
		at := fmt.Sprintf("concepts[%d]", ci)
		if v := own(c, at); v != "" {
			return v
		}
		for _, key := range []string{"preferredLabels", "labels", "definitions", "scopeNotes", "anchors", "relations"} {
			recs, bad := list(c, key)
			if bad != "" {
				return at + "." + bad
			}
			for i, r := range recs {
				what := fmt.Sprintf("%s.%s[%d]", at, key, i)
				if v := own(r, what); v != "" {
					return v
				}
				if key == "relations" {
					if target, _ := r["targetID"].(string); !conceptIDs[target] {
						return what + " targets a concept outside the payload"
					}
				}
				if key != "labels" {
					continue
				}
				examples, bad := list(r, "examples")
				if bad != "" {
					return what + "." + bad
				}
				for j, x := range examples {
					if v := own(x, fmt.Sprintf("%s.examples[%d]", what, j)); v != "" {
						return v
					}
				}
			}
		}
	}
	return ""
}

// TestPartnerViolationChecker keeps the fuzz oracle honest: it passes the fixture and flags each kind of
// violation that the loader rejects.
func TestPartnerViolationChecker(t *testing.T) {
	if v := partnerViolation(marshal(t, partnerFixture())); v != "" {
		t.Fatalf("fixture: %s", v)
	}
	for _, f := range partnerFacts() {
		for _, sv := range sourceVariants() {
			p := partnerFixture()
			fact, _ := f.add(p)
			sv.set(p, fact)
			if partnerViolation(marshal(t, p)) == "" {
				t.Errorf("%s, %s: not flagged", f.kind, sv.name)
			}
		}
	}
	p := partnerFixture()
	p["sources"] = append(p["sources"].(arr), internalSource())
	if partnerViolation(marshal(t, p)) == "" {
		t.Error("unpermitted catalog source: not flagged")
	}
	p = partnerFixture()
	conceptAt(p, 0)["relations"].(arr)[0].(obj)["targetID"] = "nope"
	if partnerViolation(marshal(t, p)) == "" {
		t.Error("relation outside the payload: not flagged")
	}
}
