package runatal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Golden proposal-v1 encodings. Each is written out by hand from doc/contract.adoc, "Word suggestions": every string
// as a uint32 big-endian byte length and its UTF-8 bytes, in the order domain tag, version, edition, term, meaning,
// example, concept ID; then the uint32 context count and each context. The IDs were computed once outside Go from the
// same bytes (hex → xxd -r -p → shasum -a 256, first 32 hex digits).
const (
	goldenPrefix = "\x00\x00\x00\x17runatal.word-suggestion" + "\x00\x00\x00\x0bproposal-v1"

	// Contexts out of order and duplicated in the input; a paragraph break in the meaning; no example or concept.
	goldenEncoding1 = goldenPrefix +
		"\x00\x00\x00\x08internal" +
		"\x00\x00\x00\x0cFjasebillett" +
		"\x00\x00\x00\x14En billett\n\nfor fjas" +
		"\x00\x00\x00\x00" + // example
		"\x00\x00\x00\x00" + // concept ID
		"\x00\x00\x00\x02" +
		"\x00\x00\x00\x08mode-bus" +
		"\x00\x00\x00\x09mode-rail"
	goldenID1 = "ws1_72e5eb52b2e2ae748352316013e8f966"

	// Empty optional fields: no meaning, concept or contexts.
	goldenEncoding2 = goldenPrefix +
		"\x00\x00\x00\x08internal" +
		"\x00\x00\x00\x05stopp" +
		"\x00\x00\x00\x00" + // meaning
		"\x00\x00\x00\x11toget stopper her" +
		"\x00\x00\x00\x00" + // concept ID
		"\x00\x00\x00\x00" // no contexts
	goldenID2 = "ws1_597afc1c2c7a343b35df500113c69418"

	// A non-ASCII term (given decomposed, stored NFC) in the partner edition, with a concept and a context.
	goldenEncoding3 = goldenPrefix +
		"\x00\x00\x00\x07partner" +
		"\x00\x00\x00\x11Bl\xc3\xa5b\xc3\xa6rsyltet\xc3\xb8y" +
		"\x00\x00\x00\x1cSyltet\xc3\xb8y laget av bl\xc3\xa5b\xc3\xa6r." +
		"\x00\x00\x00\x00" + // example
		"\x00\x00\x00\x04quay" +
		"\x00\x00\x00\x01" +
		"\x00\x00\x00\x0amode-water"
	goldenID3 = "ws1_3fd6958e8eecef1e7ed0b6fac94b13c3"

	// Field-boundary pair: term "stopp", internal, no concept or contexts; meaning "ab" and example "c", then
	// meaning "a" and example "bc".
	goldenIDBoundaryABC = "ws1_85b73ade5c767b367209125aac5bef09"
	goldenIDBoundaryAB  = "ws1_49301ef5f17bf4d5b62a3cf82ff8a38c"
)

var suggestionAt = time.Date(2026, 11, 30, 13, 0, 0, 0, time.FixedZone("CET", 3600))

func prepare(t *testing.T, e *Engine, in SuggestionInput) Suggestion {
	t.Helper()
	s, err := e.PrepareSuggestion(in, suggestionAt)
	if err != nil {
		t.Fatalf("PrepareSuggestion(%+v): %v", in, err)
	}
	return s
}

func TestSuggestionGoldenVectors(t *testing.T) {
	internal := mustLoad(t, testPayload())
	partner := committedPartnerEngine(t)
	for _, tc := range []struct {
		name     string
		e        *Engine
		in       SuggestionInput
		encoding string
		id       string
		want     Suggestion // canonical fields and hints only
	}{
		{
			name: "contexts out of order and duplicated",
			e:    internal,
			in: SuggestionInput{Term: "  Fjasebillett\t", Meaning: "\r\nEn billett\r\n\r\nfor fjas  ",
				Contexts: []string{"mode-rail", "mode-bus", "mode-rail"}},
			encoding: goldenEncoding1,
			id:       goldenID1,
			want: Suggestion{Term: "Fjasebillett", NormalizedTerm: "fjasebillett", Meaning: "En billett\n\nfor fjas",
				Contexts: []string{"mode-bus", "mode-rail"}, Kind: SuggestionTerm},
		},
		{
			name:     "empty optional fields",
			e:        internal,
			in:       SuggestionInput{Term: "stopp", Example: "  toget stopper her\n"},
			encoding: goldenEncoding2,
			id:       goldenID2,
			want: Suggestion{Term: "stopp", NormalizedTerm: "stopp", Example: "toget stopper her", Contexts: []string{},
				Kind: SuggestionExample, KnownTerm: true},
		},
		{
			name: "non-ASCII term in the partner edition",
			e:    partner,
			in: SuggestionInput{Term: "Blåbærsyltetøy", Meaning: "Syltetøy laget av blåbær.", ConceptID: "quay",
				Contexts: []string{"mode-water"}},
			encoding: goldenEncoding3,
			id:       goldenID3,
			want: Suggestion{Term: "Blåbærsyltetøy", NormalizedTerm: "blåbærsyltetøy", Meaning: "Syltetøy laget av blåbær.",
				ConceptID: "quay", Contexts: []string{"mode-water"}, Kind: SuggestionTerm,
				ConceptMatchesTerm: new(false)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sum := sha256.Sum256([]byte(tc.encoding))
			if got := "ws1_" + hex.EncodeToString(sum[:16]); got != tc.id {
				t.Fatalf("the literal encoding hashes to %s, want %s", got, tc.id)
			}
			s := prepare(t, tc.e, tc.in)
			m := tc.e.Metadata()
			enc := s.Canonical()
			if !bytes.Equal(enc, []byte(tc.encoding)) {
				t.Fatalf("Canonical()\n got %q\nwant %q", enc, tc.encoding)
			}
			// The exported encoding is what the ID is computed over: SHA-256 of the domain-tagged bytes.
			if sum := sha256.Sum256(enc); "ws1_"+hex.EncodeToString(sum[:16]) != s.ID {
				t.Fatalf("SHA-256 of Canonical() gives %x, the ID is %s", sum[:16], s.ID)
			}
			// Each call returns a new slice, and the hints, the time and the snapshot are not part of it.
			enc[0] ^= 0xff
			other := s
			other.At, other.Kind, other.KnownTerm, other.ConceptMatchesTerm = time.Time{}, SuggestionExample, !s.KnownTerm, new(true)
			other.Sequence, other.SHA256, other.NormalizedTerm, other.NormalizationVersion = s.Sequence+1, "", "", ""
			if !bytes.Equal(s.Canonical(), []byte(tc.encoding)) || !bytes.Equal(other.Canonical(), []byte(tc.encoding)) {
				t.Fatal("Canonical() shares its slice or depends on a hint, the time or the snapshot")
			}
			if s.ID != tc.id {
				t.Fatalf("ID = %s, want %s", s.ID, tc.id)
			}
			want := tc.want
			want.SchemaVersion, want.Canonicalization, want.ID, want.Language = 1, "proposal-v1", tc.id, "nb"
			want.At = suggestionAt.UTC()
			want.Edition, want.Sequence, want.SHA256 = m.Edition, m.Sequence, m.SHA256
			want.NormalizationVersion = m.NormalizationVersion
			if !reflect.DeepEqual(s, want) {
				t.Fatalf("record\n got %+v\nwant %+v", s, want)
			}
			if s.At.Location() != time.UTC || !s.At.Equal(suggestionAt) {
				t.Fatalf("At = %v", s.At)
			}
		})
	}
	if m := partner.Metadata(); m.Edition != EditionPartner || m.Sequence != 3 {
		t.Fatalf("partner fixture metadata %+v", m)
	}
}

func TestSuggestionIDProperties(t *testing.T) {
	e := mustLoad(t, testPayload())
	id := func(in SuggestionInput) string { t.Helper(); return prepare(t, e, in).ID }

	t.Run("field boundaries", func(t *testing.T) {
		abc := id(SuggestionInput{Term: "stopp", Meaning: "ab", Example: "c"})
		ab := id(SuggestionInput{Term: "stopp", Meaning: "a", Example: "bc"})
		if abc != goldenIDBoundaryABC || ab != goldenIDBoundaryAB {
			t.Fatalf("got %s and %s, want %s and %s", abc, ab, goldenIDBoundaryABC, goldenIDBoundaryAB)
		}
	})
	same := []struct {
		name string
		a, b SuggestionInput
	}{
		{"NFC term", SuggestionInput{Term: "blåb", Meaning: "x"}, SuggestionInput{Term: "blåb", Meaning: "x"}},
		{"NFC meaning", SuggestionInput{Term: "t", Meaning: "blåb"}, SuggestionInput{Term: "t", Meaning: "blåb"}},
		{"NFC example", SuggestionInput{Term: "t", Example: "é"}, SuggestionInput{Term: "t", Example: "é"}},
		{"CRLF", SuggestionInput{Term: "t", Meaning: "a\r\nb"}, SuggestionInput{Term: "t", Meaning: "a\nb"}},
		{"CR", SuggestionInput{Term: "t", Example: "a\rb"}, SuggestionInput{Term: "t", Example: "a\nb"}},
		{"surrounding whitespace", SuggestionInput{Term: "\n t  u ", Meaning: " \tm\n\n"},
			SuggestionInput{Term: "t u", Meaning: "m"}},
		{"nil and empty contexts", SuggestionInput{Term: "t", Meaning: "m"},
			SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{}}},
		{"context order and duplicates", SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-rail", "mode-bus"}},
			SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-bus", "mode-rail", "mode-bus"}}},
		{"blank meaning is absent", SuggestionInput{Term: "t", Meaning: " \r\n ", Example: "e"},
			SuggestionInput{Term: "t", Example: "e"}},
	}
	for _, tc := range same {
		t.Run("same/"+tc.name, func(t *testing.T) {
			if a, b := id(tc.a), id(tc.b); a != b {
				t.Fatalf("%s != %s", a, b)
			}
		})
	}
	differ := []struct {
		name string
		a, b SuggestionInput
	}{
		{"term case", SuggestionInput{Term: "IT", Meaning: "m"}, SuggestionInput{Term: "it", Meaning: "m"}},
		{"meaning case", SuggestionInput{Term: "t", Meaning: "Buss"}, SuggestionInput{Term: "t", Meaning: "buss"}},
		{"paragraph break", SuggestionInput{Term: "t", Meaning: "a\n\nb"}, SuggestionInput{Term: "t", Meaning: "a\nb"}},
		{"inner whitespace", SuggestionInput{Term: "t", Example: "a  b"}, SuggestionInput{Term: "t", Example: "a b"}},
		{"meaning or example", SuggestionInput{Term: "t", Meaning: "m"}, SuggestionInput{Term: "t", Example: "m"}},
		{"concept", SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "quay"},
			SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "stop-place"}},
		{"context", SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-rail"}},
			SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-bus"}}},
	}
	for _, tc := range differ {
		t.Run("differ/"+tc.name, func(t *testing.T) {
			if a, b := id(tc.a), id(tc.b); a == b {
				t.Fatalf("both %s", a)
			}
		})
	}
	t.Run("case kept, lookup form folded", func(t *testing.T) {
		s := prepare(t, e, SuggestionInput{Term: "  NeTEx   Quay ", Meaning: "Plattform"})
		if s.Term != "NeTEx Quay" || s.NormalizedTerm != "netex quay" || s.Meaning != "Plattform" {
			t.Fatalf("%+v", s)
		}
	})
	t.Run("edition changes the ID", func(t *testing.T) {
		in := SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "quay", Contexts: []string{"mode-rail"}}
		if a, b := id(in), prepare(t, committedPartnerEngine(t), in).ID; a == b {
			t.Fatalf("internal and partner share %s", a)
		}
		if suggestionID(EditionInternal, "t", "m", "", "", nil) == suggestionID(EditionPartner, "t", "m", "", "", nil) {
			t.Fatal("editions share an ID")
		}
	})
	t.Run("snapshot and hints do not change the ID", func(t *testing.T) {
		// A later snapshot that knows the word: another sequence and digest, and other hints.
		p := testPayload()
		p["sequence"] = 8
		conceptAt(p, 1)["labels"] = append(conceptAt(p, 1)["labels"].(arr),
			obj{"id": "sp-fjas", "form": "fjasebillett", "language": "nb", "kind": "alternative"})
		body := marshal(t, p)
		m := manifestFor(body)
		m.Sequence = 8
		later, err := Load(bytes.NewReader(body), m, LoadOptions{View: InternalView})
		if err != nil {
			t.Fatal(err)
		}
		in := SuggestionInput{Term: "Fjasebillett", Meaning: "m", ConceptID: "stop-place"}
		a, b := prepare(t, e, in), prepare(t, later, in)
		if a.Sequence == b.Sequence || a.SHA256 == b.SHA256 || a.Kind == b.Kind || a.KnownTerm == b.KnownTerm ||
			*a.ConceptMatchesTerm == *b.ConceptMatchesTerm {
			t.Fatalf("the engines should differ in snapshot and hints:\n%+v\n%+v", a, b)
		}
		if a.ID != b.ID {
			t.Fatalf("IDs %s and %s", a.ID, b.ID)
		}
		c, err := e.PrepareSuggestion(in, suggestionAt.Add(time.Hour))
		if err != nil || c.ID != a.ID {
			t.Fatalf("another time: %v, %s", err, c.ID)
		}
	})
}

// suggestionPayload is testPayload with a concept and a context whose IDs have the maximum length.
func suggestionPayload() obj {
	p := testPayload()
	p["contexts"] = append(p["contexts"].(arr), obj{"id": strings.Repeat("c", maxQueryIDBytes)})
	p["concepts"] = append(concepts(p), obj{
		"id": strings.Repeat("k", maxFactIDBytes), "scheme": "pt", "sourceIDs": arr{"src-a"},
		"renderingMode":   "preferredTerm",
		"preferredLabels": arr{obj{"id": "long-nb", "form": "langkonsept", "language": "nb"}},
	})
	return p
}

func TestPrepareSuggestionLimits(t *testing.T) {
	e := mustLoad(t, suggestionPayload())
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("a ", n)) }
	ctx := func(n int, id string) []string { return slices.Repeat([]string{id}, n) }
	cases := []struct {
		name string
		in   SuggestionInput
		ok   bool
	}{
		{"term bytes max", SuggestionInput{Term: strings.Repeat("あ", 85) + "a", Meaning: "m"}, true},
		{"term bytes max+1", SuggestionInput{Term: strings.Repeat("あ", 85) + "ab", Meaning: "m"}, false},
		{"term runes max", SuggestionInput{Term: strings.Repeat("a", 128), Meaning: "m"}, true},
		{"term runes max+1", SuggestionInput{Term: strings.Repeat("a", 129), Meaning: "m"}, false},
		{"term tokens max", SuggestionInput{Term: words(16), Meaning: "m"}, true},
		{"term tokens max+1", SuggestionInput{Term: words(17), Meaning: "m"}, false},
		{"term over the limit after folding", SuggestionInput{Term: strings.Repeat("ß", 128), Meaning: "m"}, false},
		{"term limit before collapsing", SuggestionInput{Term: strings.Repeat("a", 128) + " ", Meaning: "m"}, false},
		{"meaning bytes max", SuggestionInput{Term: "t", Meaning: strings.Repeat("あ", 682) + "aa"}, true},
		{"meaning bytes max+1", SuggestionInput{Term: "t", Meaning: strings.Repeat("あ", 682) + "aaa"}, false},
		{"meaning runes max", SuggestionInput{Term: "t", Meaning: strings.Repeat("a", 1000)}, true},
		{"meaning runes max+1", SuggestionInput{Term: "t", Meaning: strings.Repeat("a", 1001)}, false},
		{"meaning tokens max", SuggestionInput{Term: "t", Meaning: words(256)}, true},
		{"meaning tokens max+1", SuggestionInput{Term: "t", Meaning: words(257)}, false},
		{"meaning limit before trimming", SuggestionInput{Term: "t", Meaning: strings.Repeat("a", 1000) + "\n"}, false},
		{"example bytes max", SuggestionInput{Term: "t", Example: strings.Repeat("あ", 1365) + "a"}, true},
		{"example bytes max+1", SuggestionInput{Term: "t", Example: strings.Repeat("あ", 1365) + "ab"}, false},
		{"example runes max", SuggestionInput{Term: "t", Example: strings.Repeat("a", 2048)}, true},
		{"example runes max+1", SuggestionInput{Term: "t", Example: strings.Repeat("a", 2049)}, false},
		{"example tokens max", SuggestionInput{Term: "t", Example: words(256)}, true},
		{"example tokens max+1", SuggestionInput{Term: "t", Example: words(257)}, false},
		{"example limit before trimming", SuggestionInput{Term: "t", Example: " " + strings.Repeat("a", 2048)}, false},
		{"concept ID bytes max", SuggestionInput{Term: "t", Meaning: "m", ConceptID: strings.Repeat("k", 512)}, true},
		{"concept ID bytes max+1", SuggestionInput{Term: "t", Meaning: "m", ConceptID: strings.Repeat("k", 513)}, false},
		{"context ID bytes max", SuggestionInput{Term: "t", Meaning: "m", Contexts: ctx(1, strings.Repeat("c", 64))}, true},
		{"context ID bytes max+1", SuggestionInput{Term: "t", Meaning: "m", Contexts: ctx(1, strings.Repeat("c", 65))}, false},
		{"contexts max, all duplicates", SuggestionInput{Term: "t", Meaning: "m", Contexts: ctx(8, "mode-rail")}, true},
		{"contexts max+1, all duplicates", SuggestionInput{Term: "t", Meaning: "m", Contexts: ctx(9, "mode-rail")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := e.PrepareSuggestion(tc.in, suggestionAt)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantErr(t, err, ErrInvalidInput)
			if !reflect.DeepEqual(s, Suggestion{}) {
				t.Fatalf("an error came with a record: %+v", s)
			}
		})
	}
	s := prepare(t, e, SuggestionInput{Term: "t", Meaning: "m", Contexts: ctx(8, "mode-rail")})
	if !slices.Equal(s.Contexts, []string{"mode-rail"}) {
		t.Fatalf("contexts %q", s.Contexts)
	}
}

func TestPrepareSuggestionRefuses(t *testing.T) {
	e := mustLoad(t, testPayload())
	cases := []struct {
		name   string
		in     SuggestionInput
		secret string // a value the error must not quote
	}{
		{"empty term", SuggestionInput{Meaning: "m"}, ""},
		{"whitespace-only term", SuggestionInput{Term: " \t\r\n ", Meaning: "m"}, ""},
		{"punctuation-only term", SuggestionInput{Term: "!?-.", Meaning: "m"}, ""},
		{"invalid UTF-8 term", SuggestionInput{Term: "a\xffb", Meaning: "m"}, ""},
		{"NUL in term", SuggestionInput{Term: "a\x00b", Meaning: "m"}, ""},
		{"control in term", SuggestionInput{Term: "a\x07b", Meaning: "m"}, ""},
		{"invalid UTF-8 meaning", SuggestionInput{Term: "t", Meaning: "a\xffb"}, ""},
		{"NUL in meaning", SuggestionInput{Term: "t", Meaning: "a\x00b"}, ""},
		{"control in meaning", SuggestionInput{Term: "t", Meaning: "a\x1bb"}, ""},
		{"invalid UTF-8 example", SuggestionInput{Term: "t", Example: "\xc3"}, ""},
		{"NUL in example", SuggestionInput{Term: "t", Example: "a\x00"}, ""},
		{"control in example", SuggestionInput{Term: "t", Example: "a\u0080b"}, ""},
		{"neither meaning nor example", SuggestionInput{Term: "t"}, ""},
		{"whitespace-only meaning alone", SuggestionInput{Term: "t", Meaning: " \r\n\t "}, ""},
		{"whitespace-only example alone", SuggestionInput{Term: "t", Example: "　\n"}, ""},
		{"both blank", SuggestionInput{Term: "t", Meaning: "\n", Example: " "}, ""},
		{"unknown context", SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-rail", "mode-secret"}},
			"mode-secret"},
		{"malformed context", SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode secret"}}, "mode secret"},
		{"empty context", SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{""}}, ""},
		{"unknown concept", SuggestionInput{Term: "t", Meaning: "m", ConceptID: "secret-concept-7"}, "secret-concept-7"},
		{"malformed concept", SuggestionInput{Term: "t", Meaning: "m", ConceptID: "secret concept"}, "secret concept"},
		{"concept with a control", SuggestionInput{Term: "t", Meaning: "m", ConceptID: "secret\x07"}, "secret"},
		{"concept ID is exact", SuggestionInput{Term: "t", Meaning: "m", ConceptID: "Quay"}, "Quay"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := e.PrepareSuggestion(tc.in, suggestionAt)
			wantErr(t, err, ErrInvalidInput)
			if !reflect.DeepEqual(s, Suggestion{}) {
				t.Fatalf("an error came with a record: %+v", s)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("error %q quotes the input", err)
			}
		})
	}
}

func TestPrepareSuggestionOneBlankField(t *testing.T) {
	e := mustLoad(t, testPayload())
	s := prepare(t, e, SuggestionInput{Term: "t", Meaning: " \n ", Example: " e "})
	if s.Meaning != "" || s.Example != "e" || s.Kind != SuggestionExample {
		t.Fatalf("%+v", s)
	}
	s = prepare(t, e, SuggestionInput{Term: "t", Meaning: " m ", Example: "\r\n"})
	if s.Meaning != "m" || s.Example != "" || s.Kind != SuggestionTerm {
		t.Fatalf("%+v", s)
	}
}

func TestPrepareSuggestionClassification(t *testing.T) {
	e := mustLoad(t, testPayload())
	cases := []struct {
		name    string
		in      SuggestionInput
		kind    SuggestionKind
		known   bool
		matches *bool
	}{
		{"unknown form", SuggestionInput{Term: "Fjasebillett", Meaning: "m"}, SuggestionTerm, false, nil},
		{"known exact form", SuggestionInput{Term: " STOPP ", Meaning: "m"}, SuggestionSense, true, nil},
		{"known form with an example too", SuggestionInput{Term: "spor", Meaning: "m", Example: "e"}, SuggestionSense, true, nil},
		{"lemma-only hit", SuggestionInput{Term: "stoppen", Meaning: "m"}, SuggestionTerm, false, nil},
		{"example only, known form", SuggestionInput{Term: "spor", Example: "spor 3"}, SuggestionExample, true, nil},
		{"example only, unknown form", SuggestionInput{Term: "fjas", Example: "e"}, SuggestionExample, false, nil},
		{"associated concept", SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "stop-place"}, SuggestionSense,
			true, new(true)},
		{"associated by a derived standard name", SuggestionInput{Term: "Quay", Example: "e", ConceptID: "quay"},
			SuggestionExample, true, new(true)},
		{"known but unassociated", SuggestionInput{Term: "plattform", Meaning: "m", ConceptID: "stop-place"},
			SuggestionSense, true, new(false)},
		{"unknown form, concept given", SuggestionInput{Term: "fjas", Meaning: "m", ConceptID: "quay"}, SuggestionTerm,
			false, new(false)},
		{"lemma-only hit is no association", SuggestionInput{Term: "stoppen", Meaning: "m", ConceptID: "quay"},
			SuggestionTerm, false, new(false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := prepare(t, e, tc.in)
			if s.Kind != tc.kind || s.KnownTerm != tc.known || !reflect.DeepEqual(s.ConceptMatchesTerm, tc.matches) {
				t.Fatalf("kind %s, known %v, matches %v; want %s, %v, %v", s.Kind, s.KnownTerm,
					s.ConceptMatchesTerm, tc.kind, tc.known, tc.matches)
			}
		})
	}
	t.Run("the lemma-only case is a lookup hit", func(t *testing.T) {
		r, err := e.Lookup(Query{Term: "stoppen"})
		if err != nil || r.Missing || r.MatchedForm != "stopp" {
			t.Fatalf("Lookup(stoppen) = %+v, %v", r, err)
		}
	})
	t.Run("a concept hidden by referent collapse still validates", func(t *testing.T) {
		r, err := e.Lookup(Query{Term: "quay"})
		if err != nil {
			t.Fatal(err)
		}
		shown := ids(slices.Concat(r.Candidates, r.Alternatives))
		var hidden string
		for _, id := range []string{"quay", "quay-copy"} {
			if !slices.Contains(shown, id) {
				hidden = id
			}
		}
		if hidden == "" || len(shown) != 1 {
			t.Fatalf("Lookup(quay) shows %q; the fixture should collapse quay and quay-copy", shown)
		}
		s := prepare(t, e, SuggestionInput{Term: "quay", Meaning: "m", ConceptID: hidden})
		if s.ConceptMatchesTerm == nil || !*s.ConceptMatchesTerm || s.ConceptID != hidden {
			t.Fatalf("%s: %+v", hidden, s)
		}
	})
}

func TestSuggestionJSON(t *testing.T) {
	e := mustLoad(t, testPayload())
	for _, tc := range []struct {
		in   SuggestionInput
		want string
	}{
		{SuggestionInput{Term: "t", Meaning: "m"}, `"contexts":[]`},
		{SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "quay"}, `"conceptMatchesTerm":true`},
		{SuggestionInput{Term: "t", Meaning: "m", ConceptID: "quay"}, `"conceptMatchesTerm":false`},
	} {
		b, err := json.Marshal(prepare(t, e, tc.in))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), tc.want) {
			t.Errorf("%s lacks %s", b, tc.want)
		}
		if tc.in.ConceptID == "" && strings.Contains(string(b), "conceptMatchesTerm") {
			t.Errorf("%s has conceptMatchesTerm without a concept", b)
		}
		for _, key := range []string{`"schemaVersion":1`, `"canonicalization":"proposal-v1"`, `"language":"nb"`,
			`"at":"2026-11-30T12:00:00Z"`, `"edition":"internal"`, `"sequence":7`, `"normalizedTerm"`, `"sha256"`,
			`"normalizationVersion":"nfc-casefold-v1"`, `"knownTerm"`, `"kind"`, `"meaning"`, `"example"`, `"conceptID"`} {
			if !strings.Contains(string(b), key) {
				t.Errorf("%s lacks %s", b, key)
			}
		}
	}
}

func TestSuggestionIsDetached(t *testing.T) {
	e := mustLoad(t, testPayload())
	in := SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-rail", "mode-bus"}}
	s := prepare(t, e, in)
	if !slices.Equal(in.Contexts, []string{"mode-rail", "mode-bus"}) {
		t.Fatalf("the input was reordered: %q", in.Contexts)
	}
	in.Contexts[0], in.Contexts[1] = "x", "y"
	if !slices.Equal(s.Contexts, []string{"mode-bus", "mode-rail"}) {
		t.Fatalf("the record follows the input: %q", s.Contexts)
	}
	s.Contexts[0] = "changed"
	again := prepare(t, e, SuggestionInput{Term: "t", Meaning: "m", Contexts: []string{"mode-bus", "mode-rail"}})
	if !slices.Equal(again.Contexts, []string{"mode-bus", "mode-rail"}) || again.ID != s.ID {
		t.Fatalf("a record shares state with the engine: %+v", again)
	}
}

func TestPrepareSuggestionPartner(t *testing.T) {
	partner := committedPartnerEngine(t)
	internal := mustInternal(t)
	s := prepare(t, partner, SuggestionInput{Term: "kai", Meaning: "m", ConceptID: "quay",
		Contexts: []string{"mode-water"}})
	if s.Edition != EditionPartner || s.ConceptMatchesTerm == nil || !*s.ConceptMatchesTerm || !s.KnownTerm {
		t.Fatalf("%+v", s)
	}
	// The internal fixture has the concept booking-area and the context mode-bus; the partner fixture has neither.
	for _, in := range []SuggestionInput{
		{Term: "bestillingsområde", Meaning: "m", ConceptID: "booking-area"},
		{Term: "buss", Meaning: "m", Contexts: []string{"mode-bus"}},
	} {
		if _, err := internal.PrepareSuggestion(in, suggestionAt); err != nil {
			t.Fatalf("internal: %v", err)
		}
		_, err := partner.PrepareSuggestion(in, suggestionAt)
		wantErr(t, err, ErrInvalidInput)
		if strings.Contains(err.Error(), "booking-area") || strings.Contains(err.Error(), "mode-bus") {
			t.Fatalf("error %q quotes the input", err)
		}
	}
}

func TestPrepareSuggestionEmptySnapshot(t *testing.T) {
	p := testPayload()
	for _, k := range []string{"sources", "perspectives", "contexts", "schemes", "standards", "concepts"} {
		delete(p, k)
	}
	e := mustLoad(t, p)
	s := prepare(t, e, SuggestionInput{Term: "stopp", Meaning: "m"})
	if s.KnownTerm || s.Kind != SuggestionTerm {
		t.Fatalf("%+v", s)
	}
	_, err := e.PrepareSuggestion(SuggestionInput{Term: "stopp", Meaning: "m", ConceptID: "quay"}, suggestionAt)
	wantErr(t, err, ErrInvalidInput)
}

// FuzzPrepareSuggestion runs arbitrary proposals against the test payload: no panic, deterministic, an error only
// as ErrInvalidInput and never with a record, and every record well formed with the ID of its own content.
func FuzzPrepareSuggestion(f *testing.F) {
	f.Add("Fjasebillett", "En billett\r\n\r\nfor fjas", "", "", "mode-rail,mode-bus,mode-rail")
	f.Add("stopp", "", "toget stopper her", "stop-place", "")
	f.Add("Blåb", " ", "\t", "quay-copy", "mode-rail")
	f.Add(strings.Repeat("ß", 128), "a\x00", "\xff", "secret concept", "mode-space")
	f.Add("!!", strings.Repeat("a ", 300), "", "", strings.Repeat("mode-rail,", 9))
	e := mustLoad(f, testPayload())
	f.Fuzz(func(t *testing.T, term, meaning, example, conceptID, contexts string) {
		in := SuggestionInput{Term: term, Meaning: meaning, Example: example, ConceptID: conceptID}
		if contexts != "" {
			in.Contexts = strings.Split(contexts, ",")
		}
		s1, err1 := e.PrepareSuggestion(in, suggestionAt)
		s2, err2 := e.PrepareSuggestion(in, suggestionAt)
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(s1, s2) {
			t.Fatal("not deterministic")
		}
		if err1 != nil {
			if !errors.Is(err1, ErrInvalidInput) {
				t.Fatalf("unexpected error class: %v", err1)
			}
			if !reflect.DeepEqual(s1, Suggestion{}) {
				t.Fatal("an error came with a record")
			}
			return
		}
		if s1.Meaning == "" && s1.Example == "" || s1.Term == "" || len(s1.Contexts) > maxQueryContexts ||
			!slices.IsSorted(s1.Contexts) || len(slices.Compact(slices.Clone(s1.Contexts))) != len(s1.Contexts) {
			t.Fatalf("record %+v", s1)
		}
		if len(s1.ID) != len("ws1_")+32 || !strings.HasPrefix(s1.ID, "ws1_") ||
			s1.ID != suggestionID(s1.Edition, s1.Term, s1.Meaning, s1.Example, s1.ConceptID, s1.Contexts) {
			t.Fatalf("ID %s", s1.ID)
		}
		if (s1.ConceptID == "") != (s1.ConceptMatchesTerm == nil) {
			t.Fatalf("conceptMatchesTerm %v with concept ID %q", s1.ConceptMatchesTerm, s1.ConceptID)
		}
		switch s1.Kind {
		case SuggestionTerm, SuggestionSense, SuggestionExample:
		default:
			t.Fatalf("kind %q", s1.Kind)
		}
	})
}

// Golden vector for a long combining sequence: term "t", internal, a meaning of "x", U+0323 (dot below, class 220)
// and 29 × U+0301 (acute, class 230), which is the NFC order; no example, concept or contexts.
// Neither mark composes with "x". The meaning is 61 bytes.
const (
	goldenEncodingMarks = goldenPrefix +
		"\x00\x00\x00\x08internal" +
		"\x00\x00\x00\x01t" +
		"\x00\x00\x00\x3dx\xcc\xa3" + "\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81" +
		"\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81" +
		"\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81\xcc\x81" +
		"\x00\x00\x00\x00" + // example
		"\x00\x00\x00\x00" + // concept ID
		"\x00\x00\x00\x00" // no contexts
	goldenIDMarks = "ws1_65efe02a3500ebbb19730ff3f04f4469"
)

// TestSuggestionStreamSafe covers text whose x/text NFC would need stream-safe processing: more than 30
// non-starters in a row make it insert U+034F, so canonically equivalent inputs would get different IDs. Such text is
// refused in every field; 30 non-starters are accepted, both orderings give one ID, and a joiner the input already
// holds is kept.
func TestSuggestionStreamSafe(t *testing.T) {
	e := mustLoad(t, testPayload())
	acute := func(n int) string { return strings.Repeat("́", n) }
	long := []string{"x" + acute(30) + "̣", "x̣" + acute(30)}
	for _, s := range long {
		for name, in := range map[string]SuggestionInput{
			"term":    {Term: s, Meaning: "m"},
			"meaning": {Term: "t", Meaning: s},
			"example": {Term: "t", Example: s},
		} {
			got, err := e.PrepareSuggestion(in, suggestionAt)
			wantErr(t, err, ErrInvalidInput)
			if !reflect.DeepEqual(got, Suggestion{}) || !strings.Contains(err.Error(), name) ||
				strings.Contains(err.Error(), "́") {
				t.Errorf("%s: %+v, %v", name, got, err)
			}
		}
	}

	sum := sha256.Sum256([]byte(goldenEncodingMarks))
	if got := "ws1_" + hex.EncodeToString(sum[:16]); got != goldenIDMarks {
		t.Fatalf("the literal encoding hashes to %s, want %s", got, goldenIDMarks)
	}
	canonical := "x̣" + acute(29)
	for _, s := range []string{"x" + acute(29) + "̣", canonical} {
		got := prepare(t, e, SuggestionInput{Term: "t", Meaning: s})
		enc := suggestionEncoding(got.Edition, got.Term, got.Meaning, got.Example, got.ConceptID, got.Contexts)
		if got.Meaning != canonical || got.ID != goldenIDMarks || !bytes.Equal(enc, []byte(goldenEncodingMarks)) {
			t.Errorf("meaning %+q gives %+q and %s", s, got.Meaning, got.ID)
		}
	}
	for _, field := range []string{"term", "example"} {
		ids := map[string]bool{}
		for _, s := range []string{"x" + acute(29) + "̣", canonical} {
			in := SuggestionInput{Term: s, Meaning: "m"}
			if field == "example" {
				in = SuggestionInput{Term: "t", Example: s}
			}
			ids[prepare(t, e, in).ID] = true
		}
		if len(ids) != 1 {
			t.Errorf("%s: the two orderings give %d IDs", field, len(ids))
		}
	}

	// A joiner in the input is kept: it also ends the run of non-starters, so 40 marks around it need no insertion.
	for _, s := range []string{"a͏b", "x" + acute(20) + "͏" + acute(20)} {
		got := prepare(t, e, SuggestionInput{Term: "t" + s, Meaning: s, Example: s})
		if got.Meaning != s || got.Example != s || got.Term != "t"+s {
			t.Errorf("%+q canonicalised to %+q, %+q, %+q", s, got.Term, got.Meaning, got.Example)
		}
	}
}
