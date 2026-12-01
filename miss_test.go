package runatal

import (
	"encoding/json"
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
