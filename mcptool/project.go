package mcptool

import (
	"encoding/json"
	"time"

	"github.com/entur/go-mcpkit/output"
	"github.com/entur/go-mcpkit/retrieved"

	"github.com/entur/go-runatal"
)

// Output budget. Claude Code moves a tool result over 50,000 characters to a file, so the envelope stays at
// 48 KiB. The projector fills lists only while the payload fits payloadBytes, which leaves envelopeReserve for the
// envelope root (schema_version, an event_id of at most 128 bytes) and the omitted counters. One meaning at its
// field caps is far below payloadBytes, so the best candidate is always shown.
const (
	maxEnvelopeBytes = 48 * output.KiB
	envelopeReserve  = 512
	payloadBytes     = maxEnvelopeBytes - envelopeReserve
	// maxStringBytes is the kit's per-string backstop. No projected string is longer, so it never cuts one.
	maxStringBytes = definitionBytes
)

// List caps. The engine bounds a result by the entries of one form (256); the tool shows the leading ones.
const (
	maxCandidates   = 8
	maxAlternatives = 8
	maxSources      = 5
	maxReasons      = 8
)

// Field caps, in JSON-encoded bytes as retrieved measures them.
const (
	idBytes         = 512   // concept and source IDs; a fact ID is at most 512 bytes
	termBytes       = 512   // terms, forms, labels, rendered text and standard names
	definitionBytes = 4_096 // a note is at most 8,192 bytes
	scopeBytes      = 2_048
	titleBytes      = 512
	uriBytes        = 1_024
	codeBytes       = 64  // enumerated values: edition, confidence, reason code, audience, classification
	valueBytes      = 128 // a reason's value: a status or a perspective ID
)

// result is the tool's payload, below untrusted_data.
type result struct {
	NormalizedTerm      string    `json:"normalized_term" jsonschema:"The term in lookup form: normalised, case-folded, whitespace collapsed."`
	Missing             bool      `json:"missing" jsonschema:"True when the guide knows no form of the term. Candidates and alternatives are then empty."`
	MatchedForm         string    `json:"matched_form,omitempty" jsonschema:"The form of the term that matched."`
	Ambiguous           bool      `json:"ambiguous" jsonschema:"True when several meanings score too close to tell apart. The leading ones are in candidates; candidates_omitted counts any left out."`
	Candidates          []meaning `json:"candidates" jsonschema:"The plausible meanings, best first. candidates_omitted counts any left out."`
	Alternatives        []meaning `json:"alternatives" jsonschema:"Other meanings the guide knows for the term, less likely here."`
	CandidatesOmitted   int       `json:"candidates_omitted,omitempty" jsonschema:"Candidates left out to keep the result small. Absent means none."`
	AlternativesOmitted int       `json:"alternatives_omitted,omitempty" jsonschema:"Alternatives left out to keep the result small. Absent means none."`
	Snapshot            snapshot  `json:"snapshot" jsonschema:"The published dictionary snapshot that answered."`
}

// meaning is one candidate or alternative.
type meaning struct {
	ConceptID      string     `json:"concept_id" jsonschema:"Stable ID of the meaning. Empty when it cannot be shown exactly."`
	Text           string     `json:"text" jsonschema:"The answer rendered for the recipient, for example Linje (rute)."`
	PreferredLabel string     `json:"preferred_label" jsonschema:"The recipient's preferred word for this meaning."`
	StandardName   string     `json:"standard_name,omitempty" jsonschema:"The name in a public transport data standard, when there is one."`
	Definition     string     `json:"definition,omitempty" jsonschema:"Definition, in Norwegian Bokmål."`
	Scope          string     `json:"scope,omitempty" jsonschema:"When the meaning applies, in Norwegian Bokmål."`
	Confidence     confidence `json:"confidence"`
	RuleScore      int        `json:"rule_score" jsonschema:"Integer score from the lookup rules. Ambiguity and the shortlist come from it."`
	Observed       int        `json:"observed" jsonschema:"Observed-use weight, 0 to 1000."`
	Editorial      int        `json:"editorial" jsonschema:"Editorial weight, 0 to 1000."`
	RankMillis     int        `json:"rank_millis" jsonschema:"The rule score with the weights as a tie-break, in thousandths. Lists are ordered by it."`
	Reasons        []reason   `json:"reasons" jsonschema:"What made up the rule score."`
	ReasonsOmitted int        `json:"reasons_omitted,omitempty" jsonschema:"Reasons left out. Absent means none."`
	Sources        []source   `json:"sources" jsonschema:"Sources this meaning rests on."`
	SourcesOmitted int        `json:"sources_omitted,omitempty" jsonschema:"Sources left out to keep the result small. Absent means none."`
}

type confidence struct {
	Level      string `json:"level" jsonschema:"low, medium or high. A categorical heuristic, not a probability."`
	Basis      string `json:"basis" jsonschema:"Why: ambiguous, sole-referent, margin-with-cue, margin-without-cue or alternative."`
	RuleMargin int    `json:"rule_margin" jsonschema:"Rule score minus the best rule score of the other meanings; 0 when there are none."`
}

type reason struct {
	Code   string `json:"code" jsonschema:"status, sender, context-match, context-mismatch, example-cue or same-domain."`
	Value  string `json:"value,omitempty" jsonschema:"The status or the sender, for those codes."`
	Points int    `json:"points"`
}

type source struct {
	ID             string `json:"id" jsonschema:"Source ID. Empty when it cannot be shown exactly."`
	Title          string `json:"title"`
	URI            string `json:"uri,omitempty" jsonschema:"Link to the source. Absent when there is none or it cannot be shown exactly."`
	Audience       string `json:"audience,omitempty"`
	Classification string `json:"classification,omitempty"`
}

type snapshot struct {
	Edition     string `json:"edition"`
	Sequence    int64  `json:"sequence" jsonschema:"Publication sequence number; higher is newer."`
	PublishedAt string `json:"published_at" jsonschema:"Publication time, RFC 3339 in UTC."`
}

// project builds the payload for r. Strings go through retrieved: Inline for terms, labels and titles, Block for
// definitions and scope notes, Opaque for IDs and links that must not be rewritten (empty when they cannot be shown
// exactly), Structural for enumerated values. Lists keep their order and stop at their cap or at the first meaning
// that would take the payload past payloadBytes; the counters say how many were left out.
func project(r runatal.Result) (result, error) {
	out := result{
		NormalizedTerm: retrieved.Inline(r.NormalizedTerm, termBytes),
		Missing:        r.Missing,
		MatchedForm:    retrieved.Inline(r.MatchedForm, termBytes),
		Ambiguous:      r.Ambiguous,
		Candidates:     []meaning{},
		Alternatives:   []meaning{},
		Snapshot: snapshot{
			Edition:     retrieved.Structural(string(r.Snapshot.Edition), codeBytes),
			Sequence:    r.Snapshot.Sequence,
			PublishedAt: r.Snapshot.PublishedAt.UTC().Format(time.RFC3339),
		},
	}
	used, err := encodedSize(out)
	if err != nil {
		return result{}, err
	}
	if out.Candidates, used, err = fit(r.Candidates, maxCandidates, used); err != nil {
		return result{}, err
	}
	if out.Alternatives, _, err = fit(r.Alternatives, maxAlternatives, used); err != nil {
		return result{}, err
	}
	out.CandidatesOmitted = len(r.Candidates) - len(out.Candidates)
	out.AlternativesOmitted = len(r.Alternatives) - len(out.Alternatives)
	return out, nil
}

// fit projects the leading candidates, at most limit, while the payload stays within payloadBytes. used is the
// payload's encoded size so far; fit returns it with the added meanings, each counted with a separating comma.
func fit(cs []runatal.Candidate, limit, used int) ([]meaning, int, error) {
	out := []meaning{}
	for _, c := range cs[:min(len(cs), limit)] {
		m := project1(c)
		n, err := encodedSize(m)
		if err != nil {
			return nil, 0, err
		}
		if used+n+1 > payloadBytes {
			break
		}
		used += n + 1
		out = append(out, m)
	}
	return out, used, nil
}

func project1(c runatal.Candidate) meaning {
	m := meaning{
		ConceptID:      retrieved.Opaque(c.ConceptID, idBytes),
		Text:           retrieved.Inline(c.Text, termBytes),
		PreferredLabel: retrieved.Inline(c.PreferredLabel, termBytes),
		StandardName:   retrieved.Inline(c.StandardName, termBytes),
		Definition:     retrieved.Block(c.Definition, definitionBytes),
		Scope:          retrieved.Block(c.Scope, scopeBytes),
		Confidence: confidence{
			Level:      retrieved.Structural(string(c.Confidence.Level), codeBytes),
			Basis:      retrieved.Structural(string(c.Confidence.Basis), codeBytes),
			RuleMargin: c.Confidence.RuleMargin,
		},
		RuleScore:  c.RuleScore,
		Observed:   c.Observed,
		Editorial:  c.Editorial,
		RankMillis: c.RankMillis,
		Reasons:    make([]reason, 0, min(len(c.Reasons), maxReasons)),
		Sources:    make([]source, 0, min(len(c.Sources), maxSources)),
	}
	for _, r := range c.Reasons[:min(len(c.Reasons), maxReasons)] {
		m.Reasons = append(m.Reasons, reason{
			Code:   retrieved.Structural(string(r.Code), codeBytes),
			Value:  retrieved.Structural(r.Value, valueBytes),
			Points: r.Points,
		})
	}
	for _, s := range c.Sources[:min(len(c.Sources), maxSources)] {
		m.Sources = append(m.Sources, source{
			ID:             retrieved.Opaque(s.ID, idBytes),
			Title:          retrieved.Inline(s.Title, titleBytes),
			URI:            retrieved.Opaque(s.URI, uriBytes),
			Audience:       retrieved.Structural(s.Audience, codeBytes),
			Classification: retrieved.Structural(s.Classification, codeBytes),
		})
	}
	m.ReasonsOmitted = len(c.Reasons) - len(m.Reasons)
	m.SourcesOmitted = len(c.Sources) - len(m.Sources)
	return m
}

// encodedSize is v's length as encoding/json writes it, which is what the kit measures.
func encodedSize(v any) (int, error) {
	b, err := json.Marshal(v)
	return len(b), err
}
