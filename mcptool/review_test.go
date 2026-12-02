package mcptool

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/entur/go-mcpkit/mcpkittest/trust"

	"github.com/entur/go-runatal"
)

// proposal is a record with only the fields the review text renders.
func proposal(e runatal.Edition, term, meaning, example, concept string, contexts ...string) runatal.Suggestion {
	if contexts == nil {
		contexts = []string{}
	}
	return runatal.Suggestion{Edition: e, Term: term, Meaning: meaning, Example: example, ConceptID: concept, Contexts: contexts}
}

// TestReviewTextGolden pins the format of doc/contract.adoc, "Review text", written out by hand: the first test
// vector of "Identity (`proposal-v1`)" and every field given.
func TestReviewTextGolden(t *testing.T) {
	for _, tc := range []struct {
		s    runatal.Suggestion
		want string
	}{
		{proposal(runatal.EditionInternal, "Fjasebillett", "En billett\n\nfor fjas", "", "", "mode-bus", "mode-rail"),
			"Review queue: internal\nTerm:\n  Fjasebillett\nMeaning:\n  En billett\n\n  for fjas\nExample: (not given)\n" +
				"Concept ID: (not given)\nContexts:\n  mode-bus\n  mode-rail"},
		{proposal(runatal.EditionPartner, "Blåbærsyltetøy", "Syltetøy laget av blåbær.", "Jeg liker blåbærsyltetøy.", "quay",
			"mode-water"),
			"Review queue: partner\nTerm:\n  Blåbærsyltetøy\nMeaning:\n  Syltetøy laget av blåbær.\nExample:\n" +
				"  Jeg liker blåbærsyltetøy.\nConcept ID:\n  quay\nContexts:\n  mode-water"},
	} {
		got, err := reviewText(tc.s)
		if err != nil || got != tc.want {
			t.Errorf("review text %q, %v\nwant %q", got, err, tc.want)
		}
	}
}

// TestReviewTextEscapes checks each class of rune the review text escapes, and runes it shows as themselves.
func TestReviewTextEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"\t": `\u{0009}`, "\v": `\u{000B}`, "\f": `\u{000C}`, "\r": `\u{000D}`, "\x1c": `\u{001C}`, "\x7f": `\u{007F}`,
		"\u0085": `\u{0085}`, "\u009b": `\u{009B}`, "\u00a0": `\u{00A0}`, "\u1680": `\u{1680}`, "\u2000": `\u{2000}`,
		"\u2028": `\u{2028}`, "\u2029": `\u{2029}`, "\u202f": `\u{202F}`, "\u205f": `\u{205F}`, "\u3000": `\u{3000}`,
		"\u00ad": `\u{00AD}`, "\u061c": `\u{061C}`, "\u200b": `\u{200B}`, "\u200d": `\u{200D}`, "\u200e": `\u{200E}`,
		"\u200f": `\u{200F}`, "\u202a": `\u{202A}`, "\u202e": `\u{202E}`, "\u2066": `\u{2066}`, "\u2069": `\u{2069}`,
		"\u2060": `\u{2060}`, "\ufeff": `\u{FEFF}`, "\U000e0001": `\u{E0001}`, "\U000e0041": `\u{E0041}`, "\ue000": `\u{E000}`,
		"\U0010fffd": `\u{10FFFD}`, "\ufdd0": `\u{FDD0}`, "\uffff": `\u{FFFF}`, "\ufe0f": `\u{FE0F}`, "\U000e0100": `\u{E0100}`,
		"\u034f": `\u{034F}`, "\u115f": `\u{115F}`, "\u3164": `\u{3164}`, "\u180e": `\u{180E}`,
		`\`: `\\`, `\u{202E}`: `\\u{202E}`, "a b": "a b", "å€«»–—😀": "å€«»–—😀", "e\u0301": "e\u0301", "<b>`x`</b>": "<b>`x`</b>",
	} {
		got, err := reviewText(proposal(runatal.EditionInternal, "t", "a"+in+"z", "", ""))
		if err != nil {
			t.Fatal(err)
		}
		if line := strings.Split(got, "\n")[4]; line != "  a"+want+"z" {
			t.Errorf("%+q is shown as %q, want %q", in, line, "  a"+want+"z")
		}
	}
	// A space that ends a line is escaped, so trailing space is visible; other spaces are not.
	got, err := reviewText(proposal(runatal.EditionInternal, "t", "a  \n  b", "", ""))
	if err != nil || !strings.Contains(got, "\nMeaning:\n  a \\u{0020}\n    b\n") {
		t.Errorf("trailing and leading spaces: %q, %v", got, err)
	}
}

// TestReviewTextBounds checks the 8 KiB limit at N and N+1, and that a proposal at every field limit without line
// breaks or escapes fits. The sizes are worked out by hand from the format.
func TestReviewTextBounds(t *testing.T) {
	// "Review queue: internal" (22), "\nTerm:" (6), "\n  t" (4), "\nMeaning:" (9), "\n  " (3), the meaning,
	// "\nExample: (not given)" (21), "\nConcept ID: (not given)" (24), "\nContexts: (not given)" (22): 111 bytes and
	// the meaning.
	for n, wantErr := range map[int]error{8_192 - 111: nil, 8_193 - 111: runatal.ErrInvalidInput} {
		got, err := reviewText(proposal(runatal.EditionInternal, "t", strings.Repeat("m", n), "", ""))
		if err != wantErr || err == nil && len(got) != 8_192 || err != nil && got != "" {
			t.Errorf("a meaning of %d bytes: %d bytes, %v; want error %v", n, len(got), err, wantErr)
		}
	}
	// Every field at its limit: a term of 256 bytes, a meaning of 2,048, an example of 4,096, a concept ID of 512 and
	// 8 contexts of 64. 22 + (6+3+256) + (9+3+2,048) + (9+3+4,096) + (12+3+512) + 10 + 8×(3+64) = 7,528 bytes.
	ctx := make([]string, 8)
	for i := range ctx {
		ctx[i] = strings.Repeat(string(rune('a'+i)), 64)
	}
	s := proposal(runatal.EditionInternal, strings.Repeat("å", 128), strings.Repeat("€", 682)+"aa", strings.Repeat("€", 1365)+"a",
		strings.Repeat("c", 512), ctx...)
	got, err := reviewText(s)
	if err != nil || len(got) != 7_528 {
		t.Errorf("every field at its limit: %d bytes, %v; want 7,528", len(got), err)
	}
}

// TestReviewTextFaithful decodes review texts with a decoder written from the contract alone and requires the
// original fields back: the rendering is injective, so two proposals never share a review text. The values include
// text that imitates labels, "(not given)", escapes typed as text, and every escaped class.
func TestReviewTextFaithful(t *testing.T) {
	values := []string{"", "x", "(not given)", "Term:", "Example: (not given)", `\u{0041}`, `\\`, `a\`, "a\n\nb",
		"Meaning:\n  fake", "a \nb", "  indented\n\tline", "\u202eevil\u202c", "\u0085\u2028\u2029\u00a0", "line\n\n\nend",
		"```\n~~~", strings.Repeat("`", 9), trust.Readable, trust.JSONBreakout, trust.EnvelopeClose, trust.LegacyCDATA,
		trust.Unsafe, trust.Poison("x"), "\U000e0041\ufe0f\u200d"}
	seen := map[string]runatal.Suggestion{}
	for _, e := range []runatal.Edition{runatal.EditionInternal, runatal.EditionPartner} {
		for i, v := range values {
			term := values[(i+1)%len(values)]
			if term == "" {
				term = "t"
			}
			contexts := []string{}
			if v != "" {
				contexts = []string{v, "mode-rail"}
			}
			s := proposal(e, term, v, values[(i+3)%len(values)], values[(i+5)%len(values)], contexts...)
			text, err := reviewText(s)
			if err != nil {
				t.Fatalf("%+q: %v", v, err)
			}
			got, err := decodeReview(text)
			if err != nil || !slices.Equal(got.Contexts, s.Contexts) || got.Edition != s.Edition || got.Term != s.Term ||
				got.Meaning != s.Meaning || got.Example != s.Example || got.ConceptID != s.ConceptID {
				t.Errorf("%+q decodes to %+v, %v", text, got, err)
			}
			if prev, ok := seen[text]; ok {
				t.Errorf("%+v and %+v share a review text", prev, s)
			}
			seen[text] = s
			checkDisplayable(t, text)
		}
	}
}

// TestReviewTextTrust runs the trust corpus through every field: the text is neutralised, as the kit requires of a
// review body, and the readable instruction text survives as data.
func TestReviewTextTrust(t *testing.T) {
	for _, c := range append(trust.Corpus(), trust.Poison("review")) {
		text, err := reviewText(proposal(runatal.EditionPartner, c, c, c, c, c))
		if err != nil {
			t.Fatal(err)
		}
		trust.AssertNeutralized(t, "review text", text)
		checkDisplayable(t, text)
		if strings.Contains(c, trust.Readable) && strings.Count(text, trust.Readable) != 5 {
			t.Errorf("the readable text is not shown in every field: %q", text)
		}
	}
	if _, err := reviewText(proposal(runatal.EditionInternal, "t", trust.InvalidUTF8(), "", "")); !errors.Is(err, errReviewText) {
		t.Errorf("invalid UTF-8: %v", err)
	}
}

// checkDisplayable requires what go-mcpkit ADR 0005, "Display", requires of a review body, and more: no control
// character other than LF (no TAB either), no line or paragraph separator, no bidirectional or other format
// character, and no space at the end of a line.
func checkDisplayable(t *testing.T, text string) {
	t.Helper()
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" || len(text) > 8_192 {
		t.Errorf("not a valid, non-blank text of at most 8 KiB: %q", text)
	}
	for _, r := range text {
		if r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Bidi_Control)) {
			t.Errorf("%U in %q", r, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimRightFunc(line, unicode.IsSpace) != line {
			t.Errorf("line %q ends in space", line)
		}
	}
}

// decodeReview parses a review text as doc/contract.adoc, "Review text", specifies it.
func decodeReview(text string) (runatal.Suggestion, error) {
	lines := strings.Split(text, "\n")
	queue, ok := strings.CutPrefix(lines[0], "Review queue: ")
	if !ok {
		return runatal.Suggestion{}, errors.New("no queue line")
	}
	s := runatal.Suggestion{Edition: runatal.Edition(queue), Contexts: []string{}}
	lines = lines[1:]
	for _, label := range []string{"Term", "Meaning", "Example", "Concept ID", "Contexts"} {
		if len(lines) == 0 {
			return s, fmt.Errorf("no %s line", label)
		}
		var values []string
		switch lines[0] {
		case label + ": (not given)":
			lines = lines[1:]
		case label + ":":
			lines = lines[1:]
			for len(lines) > 0 && (lines[0] == "" || strings.HasPrefix(lines[0], "  ")) {
				v, err := unescape(strings.TrimPrefix(lines[0], "  "))
				if err != nil {
					return s, err
				}
				values = append(values, v)
				lines = lines[1:]
			}
			if len(values) == 0 {
				return s, fmt.Errorf("%s has no value", label)
			}
		default:
			return s, fmt.Errorf("want %s, got %q", label, lines[0])
		}
		switch label {
		case "Term":
			s.Term = strings.Join(values, "\n")
		case "Meaning":
			s.Meaning = strings.Join(values, "\n")
		case "Example":
			s.Example = strings.Join(values, "\n")
		case "Concept ID":
			s.ConceptID = strings.Join(values, "\n")
		case "Contexts":
			s.Contexts = append(s.Contexts, values...)
		}
	}
	if len(lines) != 0 {
		return s, fmt.Errorf("trailing lines %q", lines)
	}
	return s, nil
}

// unescape reverses the escapes: \\ is a backslash and \u{X} the code point X; any other backslash is an error.
func unescape(line string) (string, error) {
	var b strings.Builder
	for line != "" {
		before, after, found := strings.Cut(line, `\`)
		b.WriteString(before)
		if !found {
			break
		}
		switch {
		case strings.HasPrefix(after, `\`):
			b.WriteByte('\\')
			line = after[1:]
		case strings.HasPrefix(after, "u{"):
			hex, rest, ok := strings.Cut(after[2:], "}")
			r, err := strconv.ParseUint(hex, 16, 32)
			if !ok || err != nil || len(hex) < 4 || strings.ToUpper(hex) != hex {
				return "", fmt.Errorf("bad escape in %q", line)
			}
			b.WriteRune(rune(r))
			line = rest
		default:
			return "", fmt.Errorf("bad escape in %q", line)
		}
	}
	return b.String(), nil
}

// reviewLabels is a partner review text with neutral values: its fixed labels name nothing internal.
func reviewLabels(t *testing.T) string {
	t.Helper()
	text, err := reviewText(proposal(runatal.EditionPartner, "x", "x", "x", "x", "x"))
	if err != nil {
		t.Fatal(err)
	}
	return text
}
