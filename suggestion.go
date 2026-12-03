package runatal

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

// Word suggestions (doc/contract.adoc, "Word suggestions"): a host validates and canonicalises a proposed word, meaning or example against the
// installed engine before it saves the proposal for a curator. Nothing here publishes, changes weights or counts a
// miss, and the record carries no identity.

// Fixed values of the version-one suggestion record and its identity (doc/contract.adoc, "Word suggestions").
const (
	suggestionSchemaVersion    = 1
	suggestionCanonicalization = "proposal-v1"
	suggestionDomainTag        = "runatal.word-suggestion"
	suggestionIDPrefix         = "ws1_"
	suggestionIDBytes          = 16 // of the SHA-256, rendered as 32 lowercase hex digits
	suggestionLanguage         = "nb"
)

// SuggestionInput is a proposal as the caller gives it. Term and at least one nonblank Meaning or Example are
// required; ConceptID and Contexts are optional.
type SuggestionInput struct {
	// Term is the word or abbreviation as written: at most 256 bytes, 128 runes and 16 tokens, with at least one
	// word token.
	Term string
	// Meaning is what the term means, in Bokmål: at most 2,048 bytes, 1,000 runes and 256 tokens.
	Meaning string
	// Example is a sentence where the term is used: at most 4,096 bytes, 2,048 runes and 256 tokens.
	Example string
	// ConceptID names an existing concept of the installed edition that the proposal belongs to.
	ConceptID string
	// Contexts are at most 8 known context IDs. Duplicates count towards the limit and are stored once.
	Contexts []string
}

// SuggestionKind is the curator's hint about what a suggestion proposes. It is derived, never given by the caller.
type SuggestionKind string

// Suggestion kinds.
const (
	SuggestionTerm    SuggestionKind = "term"    // a meaning for a form the installed index does not hold
	SuggestionSense   SuggestionKind = "sense"   // another meaning for a form the installed index holds
	SuggestionExample SuggestionKind = "example" // an example without a meaning
)

// Suggestion is the version-one record a host saves for a word suggestion (doc/contract.adoc, "Word suggestions"). It
// holds the canonical proposal, its content-derived ID, hints for the curator and the snapshot that validated it.
// It holds no contributor, user, partner organisation, request, session or trace.
type Suggestion struct {
	SchemaVersion    int    `json:"schemaVersion"`    // 1
	Canonicalization string `json:"canonicalization"` // "proposal-v1"
	// ID is "ws1_" and 32 lowercase hex digits, derived from the edition and the canonical proposal only.
	ID string `json:"id"`
	// At is the attempt time in UTC. The sink keeps the first accepted record of an ID.
	At time.Time `json:"at"`
	// Term is the canonical term: NFC, whitespace collapsed and trimmed, case kept.
	Term string `json:"term"`
	// NormalizedTerm is the term in lookup key form, as Result.NormalizedTerm.
	NormalizedTerm string `json:"normalizedTerm"`
	// Meaning and Example are canonical: NFC, line endings as LF, trimmed; "" when not given.
	Meaning   string `json:"meaning"`
	Example   string `json:"example"`
	ConceptID string `json:"conceptID"` // "" when not given
	// Contexts are sorted and distinct; never nil.
	Contexts []string `json:"contexts"`
	Language string   `json:"language"` // "nb"
	// Kind, KnownTerm and ConceptMatchesTerm are hints derived from the validating snapshot. They are not part of
	// the ID.
	Kind      SuggestionKind `json:"kind"`
	KnownTerm bool           `json:"knownTerm"`
	// ConceptMatchesTerm is nil when no concept was given; otherwise whether an entry of the exact normalised term
	// belongs to that concept. False is allowed.
	ConceptMatchesTerm   *bool   `json:"conceptMatchesTerm,omitempty"`
	Edition              Edition `json:"edition"`
	Sequence             int64   `json:"sequence"`
	SHA256               string  `json:"sha256"`
	NormalizationVersion string  `json:"normalizationVersion"`
}

// Suggestion input errors. None quotes a value from the input.
var (
	errNoWordToken     = errors.New("has no word token")
	errNoMeaning       = errors.New("give a meaning or an example")
	errUnknownConcept  = errors.New("names no concept of this edition")
	errUnknownContext  = errors.New("names no context of this edition")
	errTooManyContexts = errors.New("more than 8 elements")
	errStreamSafe      = errors.New("has a run of more than 30 combining marks")
)

// PrepareSuggestion validates, canonicalises and classifies a proposal against this engine and returns the
// record to save. It is pure: at is only stored, in UTC. Errors wrap ErrInvalidInput, name at most the field and
// never quote a value. Nothing is truncated.
//
// Concept and context existence and the hints use the engine's complete indexes, never Lookup: no lemmatisation,
// referent collapse or output cap applies.
func (e *Engine) PrepareSuggestion(in SuggestionInput, at time.Time) (Suggestion, error) {
	normalized, toks, err := termLimits().prepare(in.Term)
	if err == nil && len(toks) == 0 {
		err = errNoWordToken
	}
	var term string
	if err == nil {
		term, err = canonicalTerm(in.Term)
	}
	if err == nil {
		err = checkRawText(term, maxTermBytes, maxTermRunes)
	}
	if err != nil {
		return Suggestion{}, fmt.Errorf("%w: term: %w", ErrInvalidInput, err)
	}
	meaning, err := meaningLimits().canonicalProse(in.Meaning)
	if err != nil {
		return Suggestion{}, fmt.Errorf("%w: meaning: %w", ErrInvalidInput, err)
	}
	example, err := phraseLimits().canonicalProse(in.Example)
	if err != nil {
		return Suggestion{}, fmt.Errorf("%w: example: %w", ErrInvalidInput, err)
	}
	if meaning == "" && example == "" {
		return Suggestion{}, fmt.Errorf("%w: %w", ErrInvalidInput, errNoMeaning)
	}
	concept := -1
	if in.ConceptID != "" {
		if err := checkFactID(in.ConceptID); err != nil {
			return Suggestion{}, fmt.Errorf("%w: concept ID: %w", ErrInvalidInput, err)
		}
		i, ok := e.conceptIdx[in.ConceptID]
		if !ok {
			return Suggestion{}, fmt.Errorf("%w: concept ID: %w", ErrInvalidInput, errUnknownConcept)
		}
		concept = i
	}
	contexts, err := e.suggestionContexts(in.Contexts)
	if err != nil {
		return Suggestion{}, fmt.Errorf("%w: contexts: %w", ErrInvalidInput, err)
	}

	hits, known := e.words[normalized]
	s := Suggestion{
		SchemaVersion:        suggestionSchemaVersion,
		Canonicalization:     suggestionCanonicalization,
		At:                   at.UTC(),
		Term:                 term,
		NormalizedTerm:       normalized,
		Meaning:              meaning,
		Example:              example,
		ConceptID:            in.ConceptID,
		Contexts:             contexts,
		Language:             suggestionLanguage,
		KnownTerm:            known,
		Edition:              e.meta.Edition,
		Sequence:             e.meta.Sequence,
		SHA256:               e.meta.SHA256,
		NormalizationVersion: e.meta.NormalizationVersion,
	}
	switch {
	case meaning == "":
		s.Kind = SuggestionExample
	case known:
		s.Kind = SuggestionSense
	default:
		s.Kind = SuggestionTerm
	}
	if concept >= 0 {
		matches := slices.ContainsFunc(hits, func(i int) bool { return e.entries[i].concept == concept })
		s.ConceptMatchesTerm = &matches
	}
	s.ID = suggestionID(s.Edition, s.Term, s.Meaning, s.Example, s.ConceptID, s.Contexts)
	return s, nil
}

// Canonical returns the proposal-v1 byte encoding of s (doc/contract.adoc, "Identity (`proposal-v1`)"): the domain
// tag, the version, the edition and the canonical proposal, the bytes whose SHA-256 gives the ID. It leaves out the
// hints, the lookup key form, the time and the snapshot metadata. Each call returns a new slice.
func (s Suggestion) Canonical() []byte {
	return suggestionEncoding(s.Edition, s.Term, s.Meaning, s.Example, s.ConceptID, s.Contexts)
}

// suggestionContexts checks at most maxQueryContexts elements, duplicates included, each a known context ID, and
// returns them sorted and distinct in a new, non-nil slice.
func (e *Engine) suggestionContexts(in []string) ([]string, error) {
	if len(in) > maxQueryContexts {
		return nil, errTooManyContexts
	}
	out := make([]string, 0, len(in))
	for _, id := range in {
		if err := checkQueryID(id); err != nil {
			return nil, err
		}
		if _, ok := e.contexts[id]; !ok {
			return nil, errUnknownContext
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func meaningLimits() textLimits {
	return textLimits{maxMeaningBytes, maxMeaningRunes, maxMeaningTokens, false}
}

// canonicalTerm returns the display form of a term: NFC, whitespace runs collapsed to one ASCII space and trimmed,
// case kept. Unlike normalize it does not case-fold.
func canonicalTerm(s string) (string, error) {
	c, err := plainNFC(s)
	if err != nil {
		return "", err
	}
	return strings.Join(strings.FieldsFunc(c, isSpace), " "), nil
}

// plainNFC returns the NFC form of s, and refuses s when x/text's NFC also applied stream-safe processing: after 30
// non-starters in a row it inserts U+034F COMBINING GRAPHEME JOINER, which is not part of NFC and would give
// canonically equivalent inputs different canonical text and IDs (UAX #15, "Stream-Safe Text Format"). Every
// accepted proposal is therefore plain NFC. A joiner the input already holds is kept.
func plainNFC(s string) (string, error) {
	c := norm.NFC.String(s)
	if strings.Count(c, cgj) > strings.Count(s, cgj) {
		return "", errStreamSafe
	}
	return c, nil
}

// cgj is U+034F COMBINING GRAPHEME JOINER, the rune stream-safe processing inserts.
const cgj = "\u034f"

// canonicalProse validates a meaning or an example before and after canonicalisation and returns its canonical
// form: NFC, CRLF and CR as LF, surrounding whitespace trimmed, inner whitespace, paragraph breaks and case kept.
// Blank text gives "".
func (l textLimits) canonicalProse(s string) (string, error) {
	if err := l.checkProse(s); err != nil {
		return "", err
	}
	c, err := plainNFC(s)
	if err != nil {
		return "", err
	}
	c = strings.ReplaceAll(c, "\r\n", "\n")
	c = strings.ReplaceAll(c, "\r", "\n")
	c = strings.TrimFunc(c, isSpace)
	if err := l.checkProse(c); err != nil {
		return "", err
	}
	return c, nil
}

// checkProse checks the raw-text rules, the byte and rune limits and the token limit.
func (l textLimits) checkProse(s string) error {
	if err := checkRawText(s, l.bytes, l.runes); err != nil {
		return err
	}
	if len(tokens(s)) > l.tokens {
		return errTooMany
	}
	return nil
}

// suggestionID derives the proposal-v1 ID from the edition and the canonical proposal: each string as a uint32
// big-endian byte length and its UTF-8 bytes, in a fixed order, then the uint32 number of contexts and each
// context; "ws1_" and the first 16 bytes of the SHA-256, in lowercase hex.
func suggestionID(edition Edition, term, meaning, example, conceptID string, contexts []string) string {
	return suggestionIDPrefix + hex.EncodeToString(suggestionDigest(suggestionEncoding(
		edition, term, meaning, example, conceptID, contexts)))
}

func suggestionDigest(enc []byte) []byte {
	sum := sha256.Sum256(enc)
	return sum[:suggestionIDBytes]
}

// suggestionEncoding is the proposal-v1 byte encoding (doc/contract.adoc, "Word suggestions"). Every length fits in a uint32: the
// inputs are bounded far below it.
func suggestionEncoding(edition Edition, term, meaning, example, conceptID string, contexts []string) []byte {
	var b []byte
	str := func(s string) {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s))) //nolint:gosec // bounded by the input limits
		b = append(b, s...)
	}
	for _, s := range []string{
		suggestionDomainTag, suggestionCanonicalization, string(edition), term, meaning, example, conceptID,
	} {
		str(s)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(contexts))) //nolint:gosec // at most maxQueryContexts
	for _, c := range contexts {
		str(c)
	}
	return b
}
