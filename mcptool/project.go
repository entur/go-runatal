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
// envelope root (schema_version, an event_id of at most 128 bytes) and the omitted counters. One meaning or one
// standard pointer at its field caps is far below payloadBytes, so the best candidate and the first pointer are
// always shown.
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
	maxPointers     = 8 // the engine's limit per name
)

// Field caps, in JSON-encoded bytes as retrieved measures them.
const (
	idBytes         = 512   // concept and source IDs; a fact ID is at most 512 bytes
	termBytes       = 512   // terms, forms, labels, rendered text, standard names and schemes
	definitionBytes = 4_096 // a note is at most 8,192 bytes
	scopeBytes      = 2_048
	titleBytes      = 512
	uriBytes        = 1_024 // source URIs, standard IRIs and documentation links
	codeBytes       = 64    // enumerated values: edition, confidence, reason code, audience, classification
	valueBytes      = 128   // a reason's value: a status or a perspective ID
)

// result is the tool's payload, below untrusted_data.
type result struct {
	NormalizedTerm      string    `json:"normalized_term" jsonschema:"The term in lookup form: normalised, case-folded, whitespace collapsed."`
	Missing             bool      `json:"missing" jsonschema:"True when the guide knows no form of the term and no standard pointer matches. Candidates and alternatives are then empty."`
	MatchedForm         string    `json:"matched_form,omitempty" jsonschema:"The form of the term that matched."`
	Ambiguous           bool      `json:"ambiguous" jsonschema:"True when several meanings score too close to tell apart. The leading ones are in candidates; candidates_omitted counts any left out."`
	Candidates          []meaning `json:"candidates" jsonschema:"The plausible meanings, best first. candidates_omitted counts any left out."`
	Alternatives        []meaning `json:"alternatives" jsonschema:"Other meanings the guide knows for the term, less likely here."`
	CandidatesOmitted   int       `json:"candidates_omitted,omitempty" jsonschema:"Candidates left out to keep the result small. Absent means none."`
	AlternativesOmitted int       `json:"alternatives_omitted,omitempty" jsonschema:"Alternatives left out to keep the result small. Absent means none."`
	StandardPointers    []pointer `json:"standard_pointers,omitempty" jsonschema:"Present when the word is a class in a public transport data standard that the guide does not explain: it is not a ranked meaning, and candidates are empty. Show the standard and its documentation link."`
	PointersOmitted     int       `json:"standard_pointers_omitted,omitempty" jsonschema:"Standard pointers left out to keep the result small. Absent means none."`
	Snapshot            snapshot  `json:"snapshot" jsonschema:"The published dictionary snapshot that answered."`
}

// pointer is a standard class the guide does not explain.
type pointer struct {
	Standard       standard `json:"standard"`
	Sources        []source `json:"sources" jsonschema:"Sources of the standard content."`
	SourcesOmitted int      `json:"sources_omitted,omitempty" jsonschema:"Sources left out to keep the result small. Absent means none."`
}

type standard struct {
	Scheme        string `json:"scheme" jsonschema:"The standard, for example NeTEx."`
	Name          string `json:"name" jsonschema:"The class name in the standard."`
	IRI           string `json:"iri,omitempty" jsonschema:"Identifies the class. Absent when it cannot be shown exactly."`
	Documentation string `json:"documentation,omitempty" jsonschema:"Link to the class's documentation; show it unchanged. Absent when there is none or it cannot be shown exactly."`
}

// meaning is one candidate or alternative.
type meaning struct {
	ConceptID      string     `json:"concept_id" jsonschema:"Stable ID of the meaning. Empty when it cannot be shown exactly."`
	Text           string     `json:"text" jsonschema:"The answer rendered for the recipient, for example Linje (rute)."`
	PreferredLabel string     `json:"preferred_label" jsonschema:"The recipient's preferred word for this meaning."`
	StandardName   string     `json:"standard_name,omitempty" jsonschema:"The name in a public transport data standard, when there is one."`
	Standard       *standard  `json:"standard,omitempty" jsonschema:"The standard class standard_name names, with its documentation link when there is one."`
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
// exactly), Structural for enumerated values. Lists keep their order and stop at their cap or at the first item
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
	if out.Candidates, used, err = fit(r.Candidates, maxCandidates, used, project1); err != nil {
		return result{}, err
	}
	if out.Alternatives, used, err = fit(r.Alternatives, maxAlternatives, used, project1); err != nil {
		return result{}, err
	}
	if len(r.StandardPointers) > 0 {
		// The member name, its quotes, the colon, the brackets and the separating comma: `,"standard_pointers":[]`.
		used += len(`,"standard_pointers":[]`)
		if out.StandardPointers, _, err = fit(r.StandardPointers, maxPointers, used, projectPointer); err != nil {
			return result{}, err
		}
	}
	out.CandidatesOmitted = len(r.Candidates) - len(out.Candidates)
	out.AlternativesOmitted = len(r.Alternatives) - len(out.Alternatives)
	out.PointersOmitted = len(r.StandardPointers) - len(out.StandardPointers)
	return out, nil
}

// fit projects the leading items, at most limit, while the payload stays within payloadBytes. used is the
// payload's encoded size so far; fit returns it with the added items, each counted with a separating comma.
func fit[T, P any](items []T, limit, used int, project func(T) P) ([]P, int, error) {
	out := []P{}
	for _, it := range items[:min(len(items), limit)] {
		p := project(it)
		n, err := encodedSize(p)
		if err != nil {
			return nil, 0, err
		}
		if used+n+1 > payloadBytes {
			break
		}
		used += n + 1
		out = append(out, p)
	}
	return out, used, nil
}

func projectPointer(sp runatal.StandardPointer) pointer {
	p := pointer{Standard: projectStandard(sp.Standard)}
	p.Sources, p.SourcesOmitted = projectSources(sp.Sources)
	return p
}

func projectStandard(s runatal.Standard) standard {
	return standard{
		Scheme:        retrieved.Inline(s.Scheme, termBytes),
		Name:          retrieved.Inline(s.Name, termBytes),
		IRI:           retrieved.Opaque(s.IRI, uriBytes),
		Documentation: retrieved.Opaque(s.Documentation, uriBytes),
	}
}

// projectSources projects the leading sources, at most maxSources, and counts the rest.
func projectSources(ss []runatal.Source) ([]source, int) {
	out := make([]source, 0, min(len(ss), maxSources))
	for _, s := range ss[:min(len(ss), maxSources)] {
		out = append(out, source{
			ID:             retrieved.Opaque(s.ID, idBytes),
			Title:          retrieved.Inline(s.Title, titleBytes),
			URI:            retrieved.Opaque(s.URI, uriBytes),
			Audience:       retrieved.Structural(s.Audience, codeBytes),
			Classification: retrieved.Structural(s.Classification, codeBytes),
		})
	}
	return out, len(ss) - len(out)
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
	}
	if c.Standard != nil {
		s := projectStandard(*c.Standard)
		m.Standard = &s
	}
	for _, r := range c.Reasons[:min(len(c.Reasons), maxReasons)] {
		m.Reasons = append(m.Reasons, reason{
			Code:   retrieved.Structural(string(r.Code), codeBytes),
			Value:  retrieved.Structural(r.Value, valueBytes),
			Points: r.Points,
		})
	}
	m.Sources, m.SourcesOmitted = projectSources(c.Sources)
	m.ReasonsOmitted = len(c.Reasons) - len(m.Reasons)
	return m
}

// encodedSize is v's length as encoding/json writes it, which is what the kit measures.
func encodedSize(v any) (int, error) {
	b, err := json.Marshal(v)
	return len(b), err
}
