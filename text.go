package runatal

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// Text handling for the nfc-casefold-v1 normalization profile (doc/contract.adoc, "Text handling"): normalisation, tokens and
// lemma candidates, with NFC before and after full case folding and rune-based lengths throughout.

var (
	errInvalidUTF8 = errors.New("invalid UTF-8")
	errNUL         = errors.New("contains NUL")
	errControl     = errors.New("contains a control character")
	errTooLong     = errors.New("too long")
	errTooMany     = errors.New("too many tokens")
	errBlank       = errors.New("empty or whitespace only")
)

// isSpace reports whether r is whitespace in the reference (Python str.split): Unicode White_Space plus the
// information separators U+001C..U+001F, which Python also treats as whitespace.
func isSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

// isTokenRune reports whether r belongs to a token run: Unicode letters and numbers, '_' and ':'.
func isTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == ':'
}

// normalize returns the lookup key form of s: NFC, full Unicode case folding, NFC again, then whitespace runs
// collapsed to one ASCII space and trimmed.
func normalize(s string) string {
	s = norm.NFC.String(s)
	s = cases.Fold().String(s)
	s = norm.NFC.String(s)
	return strings.Join(strings.FieldsFunc(s, isSpace), " ")
}

// tokenize splits an already normalised string into token runs.
func tokenize(normalized string) []string {
	return strings.FieldsFunc(normalized, func(r rune) bool { return !isTokenRune(r) })
}

// tokens normalises text and splits it into token runs.
func tokens(text string) []string { return tokenize(normalize(text)) }

// checkRawText validates text before normalization: valid UTF-8, no NUL, no control characters other than
// whitespace, and at most maxBytes bytes and maxRunes runes.
func checkRawText(s string, maxBytes, maxRunes int) error {
	if len(s) > maxBytes {
		return errTooLong
	}
	if !utf8.ValidString(s) {
		return errInvalidUTF8
	}
	n := 0
	for _, r := range s {
		n++
		switch {
		case r == 0:
			return errNUL
		case unicode.IsControl(r) && !isSpace(r):
			return errControl
		}
	}
	if n > maxRunes {
		return errTooLong
	}
	return nil
}

// textLimits bounds one kind of text (a term or a phrase) before and after normalization.
type textLimits struct {
	bytes, runes, tokens int
	required             bool
}

func termLimits() textLimits { return textLimits{maxTermBytes, maxTermRunes, maxTermTokens, true} }
func phraseLimits() textLimits {
	return textLimits{maxPhraseBytes, maxPhraseRunes, maxPhraseTokens, false}
}

// prepare validates s, normalises it and rechecks the limits on the normalised form. It returns the normalised
// form and its tokens. Nothing is truncated.
func (l textLimits) prepare(s string) (string, []string, error) {
	if err := checkRawText(s, l.bytes, l.runes); err != nil {
		return "", nil, err
	}
	n := normalize(s)
	if l.required && n == "" {
		return "", nil, errBlank
	}
	if len(n) > l.bytes || utf8.RuneCountInString(n) > l.runes {
		return "", nil, errTooLong
	}
	toks := tokenize(n)
	if len(toks) > l.tokens {
		return "", nil, errTooMany
	}
	return n, toks, nil
}

// suffix is one entry of the ordered Bokmål suffix table: strip it and append add.
type suffix struct{ strip, add string }

// suffixTable returns the profile's ordered suffix table. All suffixes are ASCII, so
// their byte length is their rune length.
func suffixTable() [16]suffix {
	return [16]suffix{
		{"ene", ""}, {"ene", "e"}, {"ane", ""}, {"ane", "e"}, {"en", ""}, {"en", "e"}, {"et", ""}, {"et", "e"},
		{"a", "e"}, {"a", ""}, {"er", ""}, {"er", "e"}, {"ar", ""}, {"ar", "e"}, {"e", ""}, {"s", ""},
	}
}

// minLemmaStemRunes is how many runes must remain after stripping a suffix.
const minLemmaStemRunes = 2

// minCompoundRunes is the fewest runes each part of a compound split has: the modifier, also after removing a
// linking s or e, and the head (prototype-v2, "Matching").
const minCompoundRunes = 3

// isStopword reports whether a normalised token is one of the profile's example-cue stopwords.
func isStopword(t string) bool {
	switch t {
	case "jeg", "du", "vi", "de", "har", "det", "den", "er", "var", "til", "for", "med", "som", "ikke", "kan",
		"skal", "min", "mitt", "mine", "the", "and", "fra", "hva", "når", "hvor", "hvilken", "hvilket":
		return true
	}
	return false
}

// vocabulary is the set of whitespace-separated words of every normalised lookup form.
type vocabulary map[string]struct{}

func (v vocabulary) has(w string) bool { _, ok := v[w]; return ok }

// lemmaCandidates returns known base forms of a normalised token or space-separated word, the original first
// when known, de-duplicated in order. Only the trailing token run counts towards the minimum stem length.
func (v vocabulary) lemmaCandidates(token string) []string {
	var found []string
	if v.has(token) {
		found = append(found, token)
	}
	prefix := strings.TrimRightFunc(token, isTokenRune)
	n := utf8.RuneCountInString(token[len(prefix):])
	for _, s := range suffixTable() {
		if !strings.HasSuffix(token, s.strip) || n-len(s.strip) < minLemmaStemRunes {
			continue
		}
		c := token[:len(token)-len(s.strip)] + s.add
		if v.has(c) && !slices.Contains(found, c) {
			found = append(found, c)
		}
	}
	return found
}

// lemmatize combines the candidates of normalised tokens or space-separated words from left to right,
// using the word itself when no candidate is known. It keeps the first maxLemmaForms combinations after
// each word without building the full Cartesian product.
func (v vocabulary) lemmatize(words []string) []string {
	forms := []string{""}
	for _, t := range words {
		options := v.lemmaCandidates(t)
		if len(options) == 0 {
			options = []string{t}
		}
		next := make([]string, 0, maxLemmaForms)
	combine:
		for _, f := range forms {
			for _, o := range options {
				if len(next) == maxLemmaForms {
					break combine
				}
				if f == "" {
					next = append(next, o)
				} else {
					next = append(next, f+" "+o)
				}
			}
		}
		forms = next
	}
	return forms
}

// allCapitals reports whether s has a letter and every letter is uppercase (Lu); other runes are ignored.
func allCapitals(s string) bool {
	letter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			if !unicode.IsUpper(r) {
				return false
			}
			letter = true
		}
	}
	return letter
}

// sameWord reports whether a and b share a lemmatised form (the render-time "same word" test).
func (v vocabulary) sameWord(a, b string) bool {
	fa := v.lemmatize(tokens(a))
	for _, f := range v.lemmatize(tokens(b)) {
		if slices.Contains(fa, f) {
			return true
		}
	}
	return false
}

// hasDecimalDigit reports whether s contains a Unicode decimal digit (Nd), the example number-shape cue.
func hasDecimalDigit(s string) bool {
	return strings.IndexFunc(s, unicode.IsDigit) >= 0
}

// upperFirst upper-cases the first rune of s with full Unicode case mapping, as Python's str.upper does.
func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}
	return cases.Upper(language.Und).String(string(r)) + s[size:]
}

// firstRunes returns the first n runes of s.
func firstRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
