package runatal

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLookupMarksMissing(t *testing.T) {
	e := mustInternal(t)
	cases := []struct {
		name, term string
		missing    bool
		normalized string
	}{
		{"unknown word", "  Fjasebillett\t", true, "fjasebillett"},
		{"unknown inflected word", "Fjasebillettene", true, "fjasebillettene"},
		{"known word", "rute", false, "rute"},
		{"known inflected form", "Ruta", false, "ruta"},
		{"known multiword term", "Buss  for   tog", false, "buss for tog"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := e.Lookup(Query{Term: tc.term, Sender: "passenger"})
			if err != nil {
				t.Fatal(err)
			}
			if r.Missing != tc.missing {
				t.Fatalf("Missing = %v, want %v", r.Missing, tc.missing)
			}
			if r.NormalizedTerm != tc.normalized {
				t.Fatalf("NormalizedTerm = %q, want %q", r.NormalizedTerm, tc.normalized)
			}
			if r.Missing && (len(r.Candidates) != 0 || len(r.Alternatives) != 0 || r.Ambiguous || r.MatchedForm != "") {
				t.Fatalf("a miss must have no candidates, alternatives, ambiguity or matched form: %+v", r)
			}
			if !r.Missing && len(r.Candidates) == 0 {
				t.Fatal("a hit must have at least one candidate")
			}
		})
	}
}

func TestLookupInvalidInputIsNotAMiss(t *testing.T) {
	e := mustInternal(t)
	r, err := e.Lookup(Query{Term: "   "})
	if err == nil {
		t.Fatal("blank term accepted")
	}
	if r.Missing {
		t.Fatal("invalid input reported as a miss")
	}
}

func TestNewMiss(t *testing.T) {
	e := mustInternal(t)
	at := time.Date(2026, 11, 30, 13, 0, 0, 0, time.FixedZone("CET", 3600))
	const phrase = "hvor kjøper jeg fjasebillett til hytta"

	q := Query{Term: "Fjasebillett", Phrase: phrase, Sender: "passenger", Contexts: []string{"mode-rail", "mode-bus", "mode-rail"}}
	r, err := e.Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := NewMiss(q, r, at)
	if !ok {
		t.Fatal("NewMiss did not record a miss")
	}
	if m.NormalizedTerm != "fjasebillett" || m.Sender != "passenger" || m.Recipient != "passenger" {
		t.Fatalf("unexpected miss: %+v", m)
	}
	if !m.At.Equal(at) || m.At.Location() != time.UTC {
		t.Fatalf("At = %v, want %v in UTC", m.At, at)
	}
	if got := strings.Join(m.Contexts, ","); got != "mode-bus,mode-rail" {
		t.Fatalf("Contexts = %q, want sorted distinct", got)
	}
	if m.Edition != r.Snapshot.Edition || m.Sequence != r.Snapshot.Sequence || m.NormalizationVersion != r.Snapshot.NormalizationVersion {
		t.Fatalf("snapshot identity not copied: %+v", m)
	}

	q.Contexts[0] = "changed"
	if m.Contexts[0] == "changed" || m.Contexts[1] == "changed" {
		t.Fatal("miss shares the query's context slice")
	}

	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"hytta", "kjøper", phrase} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("miss record contains phrase text %q: %s", word, raw)
		}
	}
}

func TestNewMissIgnoresHits(t *testing.T) {
	e := mustInternal(t)
	q := Query{Term: "rute", Sender: "passenger"}
	r, err := e.Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := NewMiss(q, r, time.Now()); ok {
		t.Fatalf("NewMiss recorded a hit: %+v", m)
	}
}

func TestNewMissRecipient(t *testing.T) {
	e := mustInternal(t)
	q := Query{Term: "fjasebillett", Sender: "passenger", Recipient: "developer"}
	r, err := e.Lookup(q)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := NewMiss(q, r, time.Now())
	if !ok || m.Sender != "passenger" || m.Recipient != "developer" {
		t.Fatalf("unexpected miss: %+v, %v", m, ok)
	}
}

// TestStandardPointers covers the pointer lookup ("Engine and scoring", "Matching"): only when no whole-term lemma
// form has entries, the normalised whole term is compared with the names of documented bundles that no concept
// anchors with exact or close. A hit is no miss and lists every such bundle by scheme, then IRI, with its own
// sources ordered by ID.
func TestStandardPointers(t *testing.T) {
	p := testPayload()
	jpA := documented("jp-a", "NeTEx", "JOURNEYPATTERN")
	jpA["english"] = "journey pattern"
	jpA["sourceIDs"] = arr{"src-b", "src-a"}
	noLink := documented("sl", "NeTEx", "ServiceLink")
	delete(noLink, "documentation")
	addStandards(p, documented("jp-siri", "SIRI", "journeypattern"), documented("jp-b", "NeTEx", "JourneyPattern"), jpA,
		documented("stopp", "NeTEx", "Stopp"), documented("stoppen", "NeTEx", "Stoppen"), noLink)
	e := mustLoadMinor1(t, p)

	res, err := e.Lookup(Query{Term: " Journeypattern ", Sender: "passenger"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Missing || res.Ambiguous || res.NormalizedTerm != "journeypattern" || res.MatchedForm != res.NormalizedTerm ||
		res.Candidates == nil || len(res.Candidates) != 0 || res.Alternatives == nil || len(res.Alternatives) != 0 {
		t.Fatalf("result = %+v", res)
	}
	var iris []string
	for _, sp := range res.StandardPointers {
		iris = append(iris, sp.Standard.IRI)
	}
	if want := []string{"https://example.org/NeTEx#jp-a", "https://example.org/NeTEx#jp-b", "https://example.org/SIRI#jp-siri"}; !slices.Equal(iris, want) {
		t.Fatalf("pointers %v, want %v", iris, want)
	}
	first := res.StandardPointers[0]
	if want := (Standard{Scheme: "NeTEx", Name: "JOURNEYPATTERN", IRI: "https://example.org/NeTEx#jp-a",
		Documentation: "https://example.org/doc/jp-a"}); first.Standard != want {
		t.Errorf("standard = %+v, want %+v", first.Standard, want)
	}
	for i, want := range [][]string{{"src-a", "src-b"}, {"src-b"}, {"src-b"}} {
		var got []string
		for _, s := range res.StandardPointers[i].Sources {
			got = append(got, s.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("pointer %d sources %v, want %v", i, got, want)
		}
	}

	for _, term := range []string{"journey pattern", "JourneyPatterns", "journeypatternen", "ServiceLink"} {
		res, err := e.Lookup(Query{Term: term})
		if err != nil || !res.Missing || res.StandardPointers != nil {
			t.Errorf("%q: %v, %+v; want a miss", term, err, res)
		}
	}
	// The dictionary wins, also through a lemma form (stoppen -> stopp).
	for _, term := range []string{"stopp", "Stoppen"} {
		res, err := e.Lookup(Query{Term: term})
		if err != nil || res.Missing || len(res.Candidates) == 0 || res.StandardPointers != nil {
			t.Errorf("%q: %v, %+v; want dictionary candidates", term, err, res)
		}
	}
	// Bundles that give no entries change no ordinary lookup.
	plain := mustLoadMinor1(t, testPayload())
	for _, q := range []Query{{Term: "stopp", Sender: "passenger"}, {Term: "Quay", Sender: "developer"}, {Term: "spor", Phrase: "spor 3"}} {
		a, errA := plain.Lookup(q)
		b, errB := e.Lookup(q)
		a.Snapshot, b.Snapshot = Metadata{}, Metadata{}
		if errA != nil || errB != nil || string(marshal(t, a)) != string(marshal(t, b)) {
			t.Errorf("%+v differs with pointer bundles:\n%s\n%s", q, marshal(t, a), marshal(t, b))
		}
	}
}

// TestStandardPointerNeedsWeakAnchor: a documented bundle that a concept anchors with exact or close is not a
// pointer, even when its punctuated name ("Frame-Link") is tokenised by the dictionary lookup and so misses there; a
// broad, narrow or related anchor leaves it a pointer.
func TestStandardPointerNeedsWeakAnchor(t *testing.T) {
	for kind, pointer := range map[string]bool{"exact": false, "close": false, "broad": true, "narrow": true, "related": true} {
		p := testPayload()
		addStandards(p, documented("frame", "NeTEx", "Frame-Link"))
		p["concepts"] = append(concepts(p), obj{"id": "frame-link", "scheme": "pt", "sourceIDs": arr{"src-a"},
			"renderingMode": "preferredTerm", "preferredLabels": arr{obj{"id": "fl-nb", "form": "rammelenke", "language": "nb"}},
			"anchors": arr{obj{"standardID": "frame", "kind": kind}}})
		res, err := mustLoadMinor1(t, p).Lookup(Query{Term: "Frame-Link"})
		if err != nil || res.Missing == pointer || (len(res.StandardPointers) == 1) != pointer || len(res.Candidates) != 0 {
			t.Errorf("%s anchor: %v, %+v; want pointer %v", kind, err, res, pointer)
		}
	}
}

// TestNewMissCompoundHead: a compound fallback (missing false, basis compound-head) is still a wanted word: one record
// of the whole normalised term with the snapshot, without the phrase. Its head looked up directly is not.
func TestNewMissCompoundHead(t *testing.T) {
	e := mustCompound(t, "prototype-v2")
	q := Query{Term: " Togavgang ", Phrase: "når går togavgang fra hytta", Sender: "passenger", Contexts: []string{"mode-rail"}}
	r, err := e.Lookup(q)
	if err != nil || r.Missing || r.MatchedForm != "avgang" {
		t.Fatalf("%v, %+v", err, r)
	}
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	m, ok := NewMiss(q, r, at)
	want := Miss{At: at, NormalizedTerm: "togavgang", Sender: "passenger", Recipient: "passenger", Contexts: []string{"mode-rail"},
		Edition: EditionInternal, Sequence: 7, NormalizationVersion: "nfc-casefold-v1"}
	if !ok || !reflect.DeepEqual(m, want) {
		t.Fatalf("NewMiss = %+v, %v; want %+v", m, ok, want)
	}
	if raw, _ := json.Marshal(m); strings.Contains(string(raw), "hytta") {
		t.Errorf("the record holds the phrase: %s", raw)
	}
	if r, err = e.Lookup(Query{Term: "avgang"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := NewMiss(Query{Term: "avgang"}, r, at); ok {
		t.Error("a direct hit of the head is recorded")
	}
}
