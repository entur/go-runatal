package runatal

import (
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// sharedStandardPayload is an amplification shape: nConcepts concepts, each anchored to one of nStandards
// shared standard bundles that cite all nSources sources. Each concept cites r0 and has one preferred label.
func sharedStandardPayload(nConcepts, nSources, nStandards int) obj {
	p := testPayload()
	ss := make(arr, 0, nSources)
	ids := make(arr, 0, nSources)
	for i := range nSources {
		id := fmt.Sprintf("r%d", i)
		ss = append(ss, obj{"id": id, "title": "T"})
		ids = append(ids, id)
	}
	stds := make(arr, 0, nStandards)
	for i := range nStandards {
		stds = append(stds, obj{"id": fmt.Sprintf("s%d", i), "iri": fmt.Sprintf("https://example.org/%d", i),
			"standard": "X", "name": fmt.Sprintf("Class%d", i), "sourceIDs": ids})
	}
	perStandard := (nConcepts + nStandards - 1) / nStandards
	cs := make(arr, 0, nConcepts)
	for i := range nConcepts {
		cs = append(cs, obj{
			"id": fmt.Sprintf("c%d", i), "scheme": "pt", "sourceIDs": arr{"r0"}, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": fmt.Sprintf("p%d", i), "form": fmt.Sprintf("word%d", i), "language": "nb"}},
			"anchors":         arr{obj{"kind": "exact", "standardID": fmt.Sprintf("s%d", i/perStandard)}},
		})
	}
	p["sources"], p["standards"], p["concepts"] = ss, stds, cs
	return p
}

// retainedHeap loads body and returns the heap the engine retains.
func retainedHeap(t *testing.T, body []byte) (*Engine, int64) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	e, err := loadBytes(body)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	return e, int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

// maxRetainedFactor bounds an engine's retained heap as a multiple of its payload size. The shapes below cite one
// large source set from every concept through a shared standard. Materialising the per-concept union (as d93fa3f
// did) retained about 63 times the payload for the small shape and would need about 1.6 GB for the full one;
// interned, shared sets retain about 0.3 to 3 times (fixed engine overhead dominates the small shape). 8 leaves
// margin for allocator, race-detector and GC noise and still fails the materialising behaviour.
const maxRetainedFactor = 8

func TestSharedProvenanceIsNotAmplified(t *testing.T) {
	cases := []struct {
		name                         string
		concepts, sources, standards int
	}{
		{"amplification shape", 500, 4_000, 2},
		// The bounded ceiling: 10,000 concepts, 20,000 sources, 40 standards, fanout 250 per standard name.
		{"full bounded shape", maxConcepts, maxSources, 40},
	}
	parent := t
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.concepts > 1000 && (testing.Short() || parent.Failed()) {
				t.Skip("large payload; skipped in -short mode or after the small shape failed")
			}
			body := marshal(t, sharedStandardPayload(tc.concepts, tc.sources, tc.standards))
			if len(body) > maxPayloadBytes {
				t.Fatalf("payload %d bytes is over the bound", len(body))
			}
			e, retained := retainedHeap(t, body)
			t.Logf("payload %d bytes, %d entries, retained heap %d bytes (%.2fx)", len(body),
				e.Metadata().LookupEntries, retained, float64(retained)/float64(len(body)))
			if retained > int64(maxRetainedFactor*len(body)) {
				t.Errorf("retained %d bytes for a %d-byte payload (limit %dx)", retained, len(body), maxRetainedFactor)
			}
			// Results still carry the full, independent dependency set.
			res, err := e.Lookup(Query{Term: "word1"})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(res.Candidates[0].Sources); got != tc.sources {
				t.Fatalf("%d sources, want %d", got, tc.sources)
			}
			res.Candidates[0].Sources[0].Title = "changed"
			again, _ := e.Lookup(Query{Term: "word1"})
			if again.Candidates[0].Sources[0].Title == "changed" {
				t.Fatal("result shares memory with the engine")
			}
			runtime.KeepAlive(e)
		})
	}
}

// overlappingCuePayload is an overlap shape: nMatches concepts share the word "stopp", and nCues cue concepts
// in the same scheme each cite all nSources sources but one (a different one each), so their evidence sets overlap
// heavily without being identical.
func overlappingCuePayload(nSources, nCues, nMatches int) (obj, string) {
	p := testPayload()
	ss := make(arr, 0, nSources)
	for i := range nSources {
		ss = append(ss, obj{"id": fmt.Sprintf("r%d", i), "title": "T"})
	}
	var cs arr
	for i := range nMatches {
		cs = append(cs, obj{"id": fmt.Sprintf("target%d", i), "scheme": "pt", "sourceIDs": arr{"r0"}, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": fmt.Sprintf("target-pref%d", i), "form": "stopp", "language": "nb"}}})
	}
	var phrase []string
	for j := range nCues {
		refs := make(arr, 0, nSources-1)
		for i := range nSources {
			if i != j {
				refs = append(refs, fmt.Sprintf("r%d", i))
			}
		}
		word := fmt.Sprintf("alpha%03d", j)
		phrase = append(phrase, word)
		cs = append(cs, obj{"id": fmt.Sprintf("cue%d", j), "scheme": "pt", "sourceIDs": refs, "renderingMode": "preferredTerm",
			"preferredLabels": arr{obj{"id": fmt.Sprintf("cue-pref%d", j), "form": word, "language": "nb"}}})
	}
	p["sources"], p["concepts"], p["standards"] = ss, cs, arr{}
	return p, strings.Join(phrase, " ")
}

// TestLookupUnionScratchIsBounded checks that one lookup allocates in proportion to the catalog's distinct sources
// and the sources it returns, not to the summed lengths of overlapping evidence sets times the candidates. The
// budget is twice the returned Source values, 32 bytes per distinct catalog source (mark and index scratch) and
// 1 MiB for everything else. An earlier implementation expanded and sorted every overlapping set for every
// candidate and allocated about 2.4 MB per candidate here (38.2 MB in all); the shared union needs about 5.5 MB.
func TestLookupUnionScratchIsBounded(t *testing.T) {
	const nSources, nCues, nMatches = 4_000, 64, 16
	p, phrase := overlappingCuePayload(nSources, nCues, nMatches)
	e := mustLoad(t, p)
	q := Query{Term: "stopp", Phrase: phrase}
	if _, err := e.Lookup(q); err != nil { // warm up
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, err := e.Lookup(q)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	returned := 0
	for _, c := range res.Candidates {
		if c.RuleScore != 4 || len(c.Sources) != nSources { // primary 3 + same-domain 1
			t.Fatalf("%s: score %d, %d sources", c.ConceptID, c.RuleScore, len(c.Sources))
		}
		if !slices.IsSortedFunc(c.Sources, func(a, b Source) int { return strings.Compare(a.ID, b.ID) }) {
			t.Fatal("sources not ordered by ID")
		}
		returned += len(c.Sources)
	}
	if len(res.Candidates) != nMatches {
		t.Fatalf("%d candidates", len(res.Candidates))
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	budget := 2*uint64(returned)*uint64(reflect.TypeFor[Source]().Size()) + 32*nSources + 1<<20
	t.Logf("lookup allocated %d bytes for %d candidates and %d returned sources (budget %d)", allocated, len(res.Candidates), returned, budget)
	if allocated > budget {
		t.Errorf("lookup allocated %d bytes, budget %d", allocated, budget)
	}
	// Results are independent of each other and of the engine.
	res.Candidates[0].Sources[0].Title = "changed"
	if res.Candidates[1].Sources[0].Title == "changed" {
		t.Fatal("candidates share a Source slice")
	}
}

// TestSourceUnionOverlappingSets unions 64 overlapping, nonidentical sets of 3,999 sources each. The scratch is one
// mark per catalog source plus the distinct indexes, so the allocation stays within the returned Source values
// plus 32 bytes per catalog source and 256 KiB of headroom; an earlier implementation that summed the lengths and
// then sorted allocated about 2.4 MB.
func TestSourceUnionOverlappingSets(t *testing.T) {
	const nSources, nSets = 4_000, 64
	e := &Engine{sources: make([]Source, nSources)}
	for i := range e.sources {
		e.sources[i] = Source{ID: fmt.Sprintf("r%04d", nSources-1-i), Title: "source"} // IDs in reverse index order
	}
	var d deps
	for omit := range nSets {
		set := make([]int, 0, nSources-1)
		for i := range nSources {
			if i != omit {
				set = append(set, i)
			}
		}
		d.add(set)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	out := e.sourcesAt(newSourceUnion(nSources).collect(&d))
	runtime.ReadMemStats(&after)
	if len(out) != nSources || out[0].ID != "r0000" || out[nSources-1].ID != "r3999" ||
		!slices.IsSortedFunc(out, func(a, b Source) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatalf("union of %d sources, first %q", len(out), out[0].ID)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	budget := uint64(nSources)*uint64(reflect.TypeFor[Source]().Size()) + 32*nSources + 256<<10
	t.Logf("allocated %d bytes (budget %d)", allocated, budget)
	if allocated > budget {
		t.Errorf("allocated %d bytes, budget %d", allocated, budget)
	}
}
