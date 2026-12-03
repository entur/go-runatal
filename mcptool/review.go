package mcptool

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/entur/go-mcpkit/output"

	"github.com/entur/go-runatal"
)

// The approval plan of add_word_suggestion (doc/contract.adoc, "Approval" and "Review text").
const (
	// proposalDomain prefixes the edition in WritePlan.Domain: the semantic and canonicalisation version and the
	// target queue.
	proposalDomain = "runatal/proposal-v1/"
	// maxReviewTextBytes is go-mcpkit's limit for WritePlan.Text (ADR 0005, "Display"). A longer review text is
	// refused as invalid input, never truncated.
	maxReviewTextBytes = 8 * output.KiB
	// reviewIndent starts every line of a given value, so that a value line can never be read as a label line.
	reviewIndent = "  "
	// notGiven stands, on the label line, for an absent optional value; a given value is never on its label line.
	notGiven = "(not given)"
)

// errReviewText is a prepared record that no review text can render faithfully: an unknown edition, a field that is
// not valid UTF-8, or an empty context (which would read as no contexts). PrepareSuggestion never returns one, but a host may implement
// SuggestionPreparer; nothing reached the sink.
var errReviewText = errors.New("mcptool: the prepared suggestion cannot be rendered for review")

// ReviewText renders the edition and the canonical fields of s in the format of doc/contract.adoc, "Review text": the
// text the client shows for approval with Options.SaveSuggestion, and the text a host page shows with
// Options.StageSuggestion. It returns runatal.ErrInvalidInput, never a truncated text, when the text would exceed
// 8 KiB, and another error for a record that no review text can render faithfully.
func ReviewText(s runatal.Suggestion) (string, error) {
	if s.Edition != runatal.EditionInternal && s.Edition != runatal.EditionPartner || slices.Contains(s.Contexts, "") {
		return "", errReviewText
	}
	for _, v := range append([]string{s.Term, s.Meaning, s.Example, s.ConceptID}, s.Contexts...) {
		if !utf8.ValidString(v) {
			return "", errReviewText
		}
	}
	var b strings.Builder
	b.WriteString("Review queue: " + string(s.Edition)) // prepare also checks it against the view
	reviewField(&b, "Term", strings.Split(s.Term, "\n"))
	reviewField(&b, "Meaning", strings.Split(s.Meaning, "\n"))
	reviewField(&b, "Example", strings.Split(s.Example, "\n"))
	reviewField(&b, "Concept ID", strings.Split(s.ConceptID, "\n"))
	reviewField(&b, "Contexts", s.Contexts)
	if b.Len() > maxReviewTextBytes {
		return "", runatal.ErrInvalidInput
	}
	return b.String(), nil
}

// reviewField writes a label line and the value's lines below it, each indented; an empty line of the value stays
// empty. A value that is absent (no lines, or one empty line) is notGiven on the label line.
func reviewField(b *strings.Builder, label string, lines []string) {
	b.WriteString("\n" + label + ":")
	if len(lines) == 0 || len(lines) == 1 && lines[0] == "" {
		b.WriteString(" " + notGiven)
		return
	}
	for _, line := range lines {
		b.WriteByte('\n')
		if line != "" {
			b.WriteString(reviewIndent)
			writeEscaped(b, line)
		}
	}
}

// writeEscaped writes one line of a value. A backslash is doubled, a space that ends the line and every rune
// reviewRune reports are written as \u{XXXX} (uppercase hex, at least four digits), and every other rune as itself.
// The rendering is therefore injective, and the text holds no control character other than LF, no line or paragraph
// separator and no bidirectional or other invisible formatting character.
func writeEscaped(b *strings.Builder, line string) {
	for i, r := range line {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == ' ' && i == len(line)-1, reviewRune(r):
			fmt.Fprintf(b, `\u{%04X}`, r)
		default:
			b.WriteRune(r)
		}
	}
}

// reviewRune reports whether r is shown as an escape: white space other than U+0020 (TAB, NBSP, the line and
// paragraph separators and NEL included), any other control character, a format character (category Cf: the
// bidirectional controls, zero-width characters, the soft hyphen, the byte order mark and the tag characters), a
// private-use character, a noncharacter, a variation selector, or another default-ignorable code point (such as
// U+034F or U+3164), as Go's unicode tables classify them. LF never reaches it: it separates lines.
func reviewRune(r rune) bool {
	switch {
	case r == ' ':
		return false
	case unicode.Is(unicode.White_Space, r), unicode.IsControl(r):
		return true
	}
	return unicode.In(r, unicode.Cf, unicode.Co, unicode.Noncharacter_Code_Point, unicode.Variation_Selector,
		unicode.Other_Default_Ignorable_Code_Point)
}
