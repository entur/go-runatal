package mcptool

import (
	"context"
	"errors"
	"time"

	"github.com/entur/go-mcpkit"
	"github.com/entur/go-mcpkit/output"
	"github.com/entur/go-mcpkit/retrieved"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
)

// Output budget of add_word_suggestion: the receipt is two short strings below untrusted_data.
const (
	suggestionEnvelopeBytes = 4 * output.KiB
	suggestionStringBytes   = 256
	// suggestionIDBytes bounds the receipt's ID in JSON-content bytes; a proposal-v1 ID is 36.
	suggestionIDBytes = 64
	// statusReceived is the receipt's only status: received, never accepted or published.
	statusReceived = "received"
)

// Private failure classes of add_word_suggestion. None wraps another error, so no host or module summary can match
// a class that the store or the sink happened to wrap; each selects one fixed text.
var (
	// errSaveUnknown is any sink error other than ErrSuggestionNotSaved: the suggestion may have been saved.
	errSaveUnknown = errors.New("mcptool: saving the suggestion could not be confirmed")
	// errPrepareFailed is a store error other than ErrUnavailable or ErrInvalidInput; nothing reached the sink.
	errPrepareFailed = errors.New("mcptool: preparing the suggestion failed")
	// errSuggestionID is a prepared record whose ID cannot be shown exactly; nothing reached the sink.
	errSuggestionID = errors.New("mcptool: the prepared suggestion has no usable ID")
)

// suggester is the write tool's state (its Prepare and Commit), fixed when the package is built.
type suggester struct {
	store   SuggestionPreparer
	edition runatal.Edition
	save    func(context.Context, runatal.Suggestion) error
}

// suggestionInput is the write tool's arguments. The kit infers the input schema from it and refuses unknown
// properties; the engine enforces the limits and that every ID is known. The descriptions name no ID, so they hold
// for both editions.
type suggestionInput struct {
	Term      string   `json:"term" jsonschema:"The word or abbreviation as written: at most 128 characters and 16 words."`
	Meaning   string   `json:"meaning,omitempty" jsonschema:"What the word means, in Norwegian Bokmål: at most 1,000 characters. Give meaning, example or both."`
	Example   string   `json:"example,omitempty" jsonschema:"A sentence where the word is used: at most 2,048 characters. Give meaning, example or both."`
	ConceptID string   `json:"concept_id,omitempty" jsonschema:"Optional. The concept_id of an existing meaning this proposal belongs to, as a word-meaning result gives it. An unknown ID is refused."`
	Contexts  []string `json:"contexts,omitempty" jsonschema:"Optional. At most 8 context IDs the guide knows, such as a transport mode or a data format. An unknown ID is refused."`
}

// receipt is the write tool's payload, below untrusted_data. It never echoes the submitted text or snapshot data.
type receipt struct {
	Status       string `json:"status" jsonschema:"Always received: the suggestion is in the review queue, or an identical one already was. It does not mean accepted or published."`
	SuggestionID string `json:"suggestion_id" jsonschema:"The suggestion's ID, derived from its content. Identical proposals have the same ID."`
}

// suggestionTool declares add_word_suggestion. It is approval-only (go-mcpkit ADR 0005): it declares Prepare and no
// Handle, so it registers only on an endpoint whose WritePolicy has Approval, and every call commits only after the
// client approved the exact review text.
func suggestionTool(s *suggester, w wording) mcpkit.Tool {
	return mcpkit.Write(mcpkit.WriteTool[suggestionInput, receipt]{
		Tool: &mcp.Tool{
			Name:        SuggestionToolName,
			Title:       suggestionTitle,
			Description: w.description,
			// The kit derives readOnlyHint false, destructiveHint false and idempotentHint false: deduplication lasts only
			// as long as the host retains the record. Closed-world: it adds to a fixed review queue.
			Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(false)},
		},
		Idempotent: false,
		Output:     output.Policy{MaxEnvelopeBytes: suggestionEnvelopeBytes, MaxStringBytes: suggestionStringBytes},
		Failures: mcpkit.Failures{
			Fallback: w.fallback,
			Ordered: []mcpkit.Summary{
				{Class: ErrSuggestionNotSaved, Text: notSavedText},
				{Class: errSaveUnknown, Text: unknownOutcomeText},
				{Class: runatal.ErrUnavailable, Text: suggestionUnavailableText},
				{Class: runatal.ErrInvalidInput, Text: suggestionInvalidText},
				{Class: output.ErrInvalidArgument, Text: suggestionInvalidText},
			},
		},
		Prepare: s.prepare,
	}).WithShortDescription(w.short)
}

// prepare validates and canonicalises the proposal against one installed snapshot, checks its edition and ID, and
// returns the plan the client approves: the proposal-v1 encoding, its review text and the commit of exactly this
// record. It has no effect: the sink runs only in Commit. It is deterministic for the same proposal: the call's time
// and the hints are stored in the record but are in neither Canonical nor Text, so a refresh that changes only a
// hint keeps the approval. Every error it returns is a bare sentinel: a store error is classified, never returned
// or wrapped.
func (s *suggester) prepare(_ context.Context, in suggestionInput) (mcpkit.WritePlan[receipt], error) {
	rec, err := s.store.PrepareSuggestion(runatal.SuggestionInput{
		Term: in.Term, Meaning: in.Meaning, Example: in.Example, ConceptID: in.ConceptID, Contexts: in.Contexts,
	}, time.Now())
	switch {
	case errors.Is(err, runatal.ErrUnavailable):
		return mcpkit.WritePlan[receipt]{}, runatal.ErrUnavailable
	case errors.Is(err, runatal.ErrInvalidInput):
		return mcpkit.WritePlan[receipt]{}, runatal.ErrInvalidInput
	case err != nil:
		return mcpkit.WritePlan[receipt]{}, errPrepareFailed
	}
	if rec.Edition != s.edition {
		return mcpkit.WritePlan[receipt]{}, errWrongEdition
	}
	id := retrieved.Opaque(rec.ID, suggestionIDBytes)
	if id == "" {
		return mcpkit.WritePlan[receipt]{}, errSuggestionID
	}
	text, err := reviewText(rec)
	if err != nil {
		return mcpkit.WritePlan[receipt]{}, err
	}
	return mcpkit.WritePlan[receipt]{
		Domain:    proposalDomain + string(s.edition),
		Canonical: rec.Canonical(),
		Text:      text,
		Commit:    func(ctx context.Context) (receipt, error) { return s.commit(ctx, rec, id) },
	}, nil
}

// commit hands the approved record to the sink. A sink error is classified, never returned or wrapped.
func (s *suggester) commit(ctx context.Context, rec runatal.Suggestion, id string) (receipt, error) {
	if err := s.save(ctx, rec); err != nil {
		if errors.Is(err, ErrSuggestionNotSaved) {
			return receipt{}, ErrSuggestionNotSaved
		}
		return receipt{}, errSaveUnknown
	}
	return receipt{Status: statusReceived, SuggestionID: id}, nil
}
