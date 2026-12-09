package runatal

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Bestillingsområde", "bestillingsområde"},
		{"BESTILLINGSOMRÅDE", "bestillingsområde"}, // decomposed Å
		{"bestillingsområde", "bestillingsområde"},
		{"STRASSE", "strasse"},
		{"Straße", "strasse"},                  // full case folding
		{"ﬁlter", "filter"},                    // ligature fi
		{"  buss for tog\n", "buss for tog"},   // Unicode whitespace collapse and trim
		{"a\x1cb\x1dc\x1ed\x1fe", "a b c d e"}, // Python treats the information separators as whitespace
		{"a​b", "a​b"},                         // zero-width space is not whitespace
		{"a\u0085b c　d", "a b c d"},
		{"NSR:Quay:7203", "nsr:quay:7203"},
		{"ΣΊΣΥΦΟΣ", "σίσυφοσ"}, // folding, not lower-casing: final sigma folds to σ
	}
	for _, tc := range cases {
		if got := normalize(tc.in); got != tc.want {
			t.Errorf("normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTokens(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"NSR:Quay:7203", []string{"nsr:quay:7203"}},
		{"stop_place_ref, spor-3!", []string{"stop_place_ref", "spor", "3"}},
		{"avgangen 08:15 i morgen", []string{"avgangen", "08:15", "i", "morgen"}},
		{"tog ٣٤ Ⅻ ½", []string{"tog", "٣٤", "ⅻ", "½"}}, // Unicode numbers (Nd, Nl, No) are token runes
		{"«Buss for tog»", []string{"buss", "for", "tog"}},
		{"!!!", nil},
	}
	for _, tc := range cases {
		if got := tokens(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("tokens(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// The example number-shape cue tests decimal digits only.
	for s, want := range map[string]bool{"08:15": true, "٣": true, "ⅻ": false, "½": false, "tog": false} {
		if hasDecimalDigit(s) != want {
			t.Errorf("hasDecimalDigit(%q) != %v", s, want)
		}
	}
}

func TestLemmaCandidates(t *testing.T) {
	v := vocabulary{"rute": {}, "billett": {}, "sone": {}, "avgang": {}, "ruta": {}, "å": {}, "øye": {}}
	cases := []struct {
		token string
		want  []string
	}{
		{"ruta", []string{"ruta", "rute"}}, // the known original first
		{"billetten", []string{"billett"}},
		{"soner", []string{"sone"}},
		{"avgangen", []string{"avgang"}},
		{"øya", []string{"øye"}},
		{"åa", nil}, // stripping "a" leaves one rune (two bytes): too short
		{"ukjent", nil},
	}
	for _, tc := range cases {
		if got := v.lemmaCandidates(tc.token); !slices.Equal(got, tc.want) {
			t.Errorf("lemmaCandidates(%q) = %q, want %q", tc.token, got, tc.want)
		}
	}
}

func TestLemmatizeCap(t *testing.T) {
	// Each token "xa" has the candidates "xa" and "xe": five tokens give 32 combinations, of which the first 16
	// in reference order are kept.
	v := vocabulary{}
	for _, c := range "bcdfg" {
		v[string(c)+"xa"] = struct{}{}
		v[string(c)+"xe"] = struct{}{}
	}
	got := v.lemmatize("bxa cxa dxa fxa gxa")
	if len(got) != maxLemmaForms {
		t.Fatalf("%d forms", len(got))
	}
	if got[0] != "bxa cxa dxa fxa gxa" || got[1] != "bxa cxa dxa fxa gxe" || got[15] != "bxa cxe dxe fxe gxe" {
		t.Fatalf("forms = %q", got)
	}
	if !slices.Equal(v.lemmatize("!!"), []string{""}) {
		t.Fatal("no tokens")
	}
}

func TestLookupNorwegianForms(t *testing.T) {
	e := mustInternal(t)
	cases := []struct{ term, matched string }{
		{"ruta", "rute"},
		{"billetten", "billett"},
		{"soner", "sone"},
		{"avgangen", "avgang"},
		{"NSR:Quay", "nsr:quay"},
		{"nsr:quay", "nsr:quay"},
		{"BESTILLINGSOMRÅDE", "bestillingsområde"},
		{"Buss for  tog", "buss for tog"},
	}
	for _, tc := range cases {
		res, err := e.Lookup(Query{Term: tc.term})
		if err != nil {
			t.Fatal(err)
		}
		if res.MatchedForm != tc.matched || len(res.Candidates) == 0 {
			t.Errorf("%q: matched %q (%d candidates), want %q", tc.term, res.MatchedForm, len(res.Candidates), tc.matched)
		}
	}
	res, err := e.Lookup(Query{Term: "NSR:Quay", Sender: "developer"})
	if err != nil || !slices.Equal(ids(res.Candidates), []string{"quay"}) {
		t.Fatalf("NSR:Quay: %v %v", ids(res.Candidates), err)
	}
}

// TestAllCapitals: at least one letter and every letter Lu; digits, marks, spaces and punctuation are ignored, and a
// titlecase (Lt), lowercase or uncased (Lo) letter fails.
func TestAllCapitals(t *testing.T) {
	for s, want := range map[string]bool{
		"PSA": true, "ÅSA 42": true, "PSA RUTA": true, "A\u030aSA-42": true, "ΣΊΣΥΦΟΣ": true, "NSR:QUAY:7": true,
		"42": false, "!!!": false, "ǅA": false, "PSA 路": false, "PSA ruta": false, "Psa": false, "ß": false,
	} {
		if allCapitals(s) != want {
			t.Errorf("allCapitals(%q) != %v", s, want)
		}
	}
}

// TestLookupMatchingProfiles runs the same entries under both rules profiles ("Matching"). Under prototype-v1 the
// term's lemma forms are tried; under prototype-v2 the whole key first, then for an all-capitals term only its
// normalised tokens joined by one space, otherwise the lemma forms; under both the pointer lookup and the miss follow.
// Each expectation is derived from the suffix table and the indexed forms below.
func TestLookupMatchingProfiles(t *testing.T) {
	payload := func(rules string, extra ...any) obj {
		p := withRules(testPayload(), rules)
		p["standards"] = arr{documented("psx", "NeTEx", "PSX")} // unanchored, so a pointer
		p["concepts"] = append(arr{
			conceptWith("ps", "PS"), conceptWith("rute", "rute"), conceptWith("ps-rute", "PS rute"),
			conceptWith("ps-lo", "PS 路"), conceptWith("as-42", "Ås 42"),
			conceptWith("dag-rute-rare", "dag-rute"), conceptWith("dag-rute", "dag rute"),
			conceptWith("sj-compact", "ServiceJourney"), conceptWith("sj-spaced", "service journey"),
		}, extra...)
		return p
	}
	type hit struct{ form, concept string } // form "" is a miss
	cases := []struct {
		term   string
		v1, v2 hit
	}{
		{"PSA", hit{"ps", "ps"}, hit{}},                                    // v1 strips a; v2 tries only psa
		{"ruta", hit{"rute", "rute"}, hit{"rute", "rute"}},                 // mixed case: a -> e under both
		{"RUTA", hit{"rute", "rute"}, hit{}},                               // all capitals: not inflected
		{"PSA RUTA", hit{"ps rute", "ps-rute"}, hit{}},                     // several tokens, all capitals
		{"PSA ruta", hit{"ps rute", "ps-rute"}, hit{"ps rute", "ps-rute"}}, // a lowercase letter: lemma forms
		{"PSA 路", hit{"ps 路", "ps-lo"}, hit{"ps 路", "ps-lo"}},              // an uncased letter: lemma forms
		{"ÅSEN 42", hit{"ås 42", "as-42"}, hit{}},                          // uppercase Unicode with digits: en is not stripped
		{"Åsen 42", hit{"ås 42", "as-42"}, hit{"ås 42", "as-42"}},
		{"A\u030aS-42", hit{"ås 42", "as-42"}, hit{"ås 42", "as-42"}},               // v2: the joined normalised tokens
		{"dag-rute", hit{"dag rute", "dag-rute"}, hit{"dag-rute", "dag-rute-rare"}}, // v2: the exact whole key wins
		{"dag rute", hit{"dag rute", "dag-rute"}, hit{"dag rute", "dag-rute"}},
		{"ServiceJourneys", hit{"servicejourney", "sj-compact"}, hit{"servicejourney", "sj-compact"}}, // s stripped
		{"service journeys", hit{"service journey", "sj-spaced"}, hit{"service journey", "sj-spaced"}},
	}
	for _, rules := range []string{"prototype-v1", "prototype-v2"} {
		e := mustLoadMinor1(t, payload(rules))
		for _, tc := range cases {
			want := tc.v1
			if rules == "prototype-v2" {
				want = tc.v2
			}
			res, err := e.Lookup(Query{Term: tc.term})
			if err != nil {
				t.Fatal(err)
			}
			got := hit{form: res.MatchedForm}
			if len(res.Candidates) > 0 {
				got.concept = res.Candidates[0].ConceptID
			}
			if got != want || res.Missing != (want.form == "") || res.StandardPointers != nil {
				t.Errorf("%s %q: %+v, missing %v; want %+v", rules, tc.term, got, res.Missing, want)
			}
		}
		// The pointer lookup and the miss follow the dictionary probes.
		res, err := e.Lookup(Query{Term: "PSX"})
		if err != nil || res.Missing || res.MatchedForm != "psx" || len(res.StandardPointers) != 1 || len(res.Candidates) != 0 {
			t.Errorf("%s PSX: %v, %+v; want a pointer", rules, err, res)
		}
		res, err = e.Lookup(Query{Term: "QQQ"})
		if err != nil || !res.Missing || res.MatchedForm != "" {
			t.Errorf("%s QQQ: %v, %+v; want a miss", rules, err, res)
		}
		// With an exact PSA entry, PSA hits it under both profiles.
		res, err = mustLoadMinor1(t, payload(rules, conceptWith("psa", "PSA"))).Lookup(Query{Term: "PSA"})
		if err != nil || res.MatchedForm != "psa" || !slices.Equal(ids(res.Candidates), []string{"psa"}) {
			t.Errorf("%s PSA with an exact entry: %v, %+v", rules, err, res)
		}
	}
}

func TestLookupNoMatch(t *testing.T) {
	e := mustInternal(t)
	for _, term := range []string{"finnesikke", "!!!", "​"} {
		res, err := e.Lookup(Query{Term: term, Sender: "passenger"})
		if err != nil {
			t.Fatalf("%q: %v", term, err)
		}
		if res.Ambiguous || res.Candidates == nil || res.Alternatives == nil || len(res.Candidates)+len(res.Alternatives) != 0 {
			t.Fatalf("%q: %+v", term, res)
		}
	}
}

func TestQueryLimits(t *testing.T) {
	e := mustInternal(t)
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("a ", n)) }
	ctx := func(ids ...string) Query { return Query{Term: "spor", Contexts: ids} }
	cases := []struct {
		name string
		q    Query
		ok   bool
	}{
		{"128 runes", Query{Term: strings.Repeat("a", 128)}, true},
		{"129 runes", Query{Term: strings.Repeat("a", 129)}, false},
		{"256 bytes", Query{Term: strings.Repeat("ø", 128)}, true},
		{"257 bytes", Query{Term: strings.Repeat("ø", 128) + "a"}, false},
		{"16 tokens", Query{Term: words(16)}, true},
		{"17 tokens", Query{Term: words(17)}, false},
		{"fold expands past 128 runes", Query{Term: strings.Repeat("ß", 128)}, false},
		{"fold expands ligatures", Query{Term: strings.Repeat("ﬃ", 50)}, false},
		{"empty term", Query{Term: ""}, false},
		{"whitespace term", Query{Term: " \t　 "}, false},
		{"NUL", Query{Term: "sp\x00or"}, false},
		{"bell", Query{Term: "sp\x07or"}, false},
		{"DEL", Query{Term: "sp\x7for"}, false},
		{"C1 control", Query{Term: "sp\u0090or"}, false},
		{"tab and separators are whitespace", Query{Term: "spor\t\x1f"}, true},
		{"invalid UTF-8", Query{Term: "sp\xffor"}, false},
		{"phrase 2048 runes", Query{Term: "spor", Phrase: strings.Repeat("a", 2048)}, true},
		{"phrase 2049 runes", Query{Term: "spor", Phrase: strings.Repeat("a", 2049)}, false},
		{"phrase 4096 bytes", Query{Term: "spor", Phrase: strings.Repeat("ø", 2048)}, true},
		{"phrase 4097 bytes", Query{Term: "spor", Phrase: strings.Repeat("ø", 2048) + "a"}, false},
		{"phrase 256 tokens", Query{Term: "spor", Phrase: words(256)}, true},
		{"phrase 257 tokens", Query{Term: "spor", Phrase: words(257)}, false},
		{"phrase whitespace only", Query{Term: "spor", Phrase: "   "}, true},
		{"phrase NUL", Query{Term: "spor", Phrase: "a\x00"}, false},
		{"known sender", Query{Term: "spor", Sender: "passenger"}, true},
		{"unknown sender", Query{Term: "spor", Sender: "pilot"}, false},
		{"sender 65 bytes", Query{Term: "spor", Sender: strings.Repeat("p", 65)}, false},
		{"non-ASCII sender", Query{Term: "spor", Sender: "pässenger"}, false},
		{"unknown recipient", Query{Term: "spor", Recipient: "pilot"}, false},
		{"known contexts", ctx("mode-rail", "mode-bus"), true},
		{"8 distinct contexts", ctx("mode-rail", "mode-bus", "mode-water", "mode-tram", "mode-air", "format-netex", "format-siri", "format-gtfs"), true},
		{"duplicate contexts", ctx("mode-rail", "mode-rail", "mode-rail", "mode-rail", "mode-rail", "mode-rail", "mode-rail", "mode-rail", "mode-rail"), true},
		{"unknown context", ctx("mode-space"), false},
		{"empty context", ctx(""), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.Lookup(tc.q)
			switch {
			case tc.ok && err != nil:
				t.Fatal(err)
			case !tc.ok && !errors.Is(err, ErrInvalidInput):
				t.Fatalf("error = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestQueryContextLimit(t *testing.T) {
	p := testPayload()
	var cs arr
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"} {
		cs = append(cs, obj{"id": id})
	}
	p["contexts"] = cs
	for _, c := range concepts(p) {
		ls, _ := c.(obj)["labels"].(arr)
		for _, l := range ls {
			delete(l.(obj), "contexts")
		}
	}
	e := mustLoad(t, p)
	if _, err := e.Lookup(Query{Term: "stopp", Contexts: []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8"}}); err != nil {
		t.Fatal(err)
	}
	_, err := e.Lookup(Query{Term: "stopp", Contexts: []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"}})
	wantErr(t, err, ErrInvalidInput)
}

func TestUpperFirst(t *testing.T) {
	for in, want := range map[string]string{"spor": "Spor", "øya": "Øya", "ßx": "SSx", "": "", "Quay": "Quay"} {
		if got := upperFirst(in); got != want {
			t.Errorf("upperFirst(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNormalizeStreamSafe pins the four conformance vectors of doc/contract.adoc, "Text handling": both NFC stages of
// nfc-casefold-v1 are NFC in the Stream-Safe Text Format (UAX #15, section 13), so the lookup key form can hold
// U+034F COMBINING GRAPHEME JOINER, and the limits on normalised text count it.
func TestNormalizeStreamSafe(t *testing.T) {
	const acute, cgj = "\u0301", "\u034f"

	// Vector (a). "x" followed by 31 U+0301 (ccc 230, a non-starter). NFC composes nothing: there is no precomposed
	// "x" with an acute accent. UAX #15 section 13 allows at most 30 non-starters in a row, so the Stream-Safe Text
	// Format inserts U+034F (ccc 0, a starter) before the 31st: "x", 30 × U+0301, U+034F, 1 × U+0301. That is
	// 1 + 30 + 1 + 1 = 33 code points. Case folding leaves all of them unchanged, and the second NFC finds a run of
	// 30, then a joiner, then a run of 1, so it inserts nothing more.
	in := "x" + strings.Repeat(acute, 31)
	want := "x" + strings.Repeat(acute, 30) + cgj + acute
	if got := normalize(in); got != want {
		t.Errorf("normalize(x + 31 × U+0301) = %+q, want %+q", got, want)
	}
	if n := len([]rune(want)); n != 33 {
		t.Fatalf("the expected string has %d code points, derived 33", n)
	}

	// Vector (c). U+FF9E HALFWIDTH KATAKANA VOICED SOUND MARK has combining class 0, but its NFKD decomposition is
	// U+3099 (ccc 8), and x/text counts through that decomposition: each U+FF9E adds one leading non-starter. After
	// 30 of them the 31st would make 31, so the joiner goes before it: 30 × U+FF9E, U+034F, 1 × U+FF9E, 32 code
	// points. NFC does not decompose compatibility characters, so the U+FF9E themselves are kept, and case folding
	// leaves them alone. The second NFC stage sees a joiner (a starter) and so inserts nothing more.
	const halfwidthVoiced = "\uff9e"
	wantC := strings.Repeat(halfwidthVoiced, 30) + cgj + halfwidthVoiced
	if got := normalize(strings.Repeat(halfwidthVoiced, 31)); got != wantC {
		t.Errorf("normalize(31 × U+FF9E) = %+q, want %+q", got, wantC)
	}
	if n := len([]rune(wantC)); n != 32 {
		t.Fatalf("vector (c) has %d code points, derived 32", n)
	}

	// Vector (d). U+AC00 HANGUL SYLLABLE GA is a starter, but it can combine with a following mark, and x/text
	// counts a precomposed Hangul syllable without a final consonant as one trailing non-starter. After the
	// syllable the count is 1, so 29 accents bring it to 30 and the 30th accent makes 31: the joiner goes before it.
	// Result: U+AC00, 29 × U+0301, U+034F, 1 × U+0301, 32 code points. UAX #15 alone counts 30 accents and inserts
	// no joiner. NFC composes nothing here and case folding changes nothing.
	const hangulGa = "\uac00"
	wantD := hangulGa + strings.Repeat(acute, 29) + cgj + acute
	if got := normalize(hangulGa + strings.Repeat(acute, 30)); got != wantD {
		t.Errorf("normalize(U+AC00 + 30 × U+0301) = %+q, want %+q", got, wantD)
	}
	if n := len([]rune(wantD)); n != 32 {
		t.Fatalf("vector (d) has %d code points, derived 32", n)
	}

	// Vector (b). The same text, a space and 95 × "a". Before normalisation: 1 + 31 + 1 + 95 = 128 runes, the term
	// limit (maxTermRunes), and 1 + 31×2 + 1 + 95 = 159 bytes, within maxTermBytes (256), so checkRawText accepts it.
	// After normalisation: 33 + 1 + 95 = 129 runes, one over the limit, so prepare refuses it with errTooLong, which
	// Lookup wraps in ErrInvalidInput. Without the joiner it would have been 128 runes and accepted; dropping one
	// "a" gives 128 again, which is accepted.
	term := in + " " + strings.Repeat("a", 95)
	if n := len([]rune(term)); n != maxTermRunes {
		t.Fatalf("the vector has %d runes, derived %d", n, maxTermRunes)
	}
	if n := len(term); n != 159 {
		t.Fatalf("the vector has %d bytes, derived 159", n)
	}
	if n := len([]rune(normalize(term))); n != maxTermRunes+1 {
		t.Errorf("the normalised vector has %d runes, derived %d", n, maxTermRunes+1)
	}
	e := mustLoad(t, testPayload())
	_, err := e.Lookup(Query{Term: term})
	wantErr(t, err, ErrInvalidInput)
	if err != nil && !errors.Is(err, errTooLong) {
		t.Errorf("Lookup error = %v, want too long", err)
	}
	if _, err := e.Lookup(Query{Term: term[:len(term)-1]}); err != nil {
		t.Errorf("Lookup with one rune less: %v, want no error", err)
	}
}
