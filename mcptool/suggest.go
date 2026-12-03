package mcptool

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"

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
	// statusApprovalRequired is the staging result's only status: nothing is submitted until the user approves.
	statusApprovalRequired = "approval_required"
	// maxApprovalURLBytes bounds the approval link in JSON-content bytes, and every string of the staging result.
	maxApprovalURLBytes = 512
)

// Private failure classes of add_word_suggestion. None wraps another error, so no host or module summary can match
// a class that the store or the sink happened to wrap; each selects one fixed text.
var (
	// errSaveUnknown is any sink error other than ErrSuggestionNotSaved: the suggestion may have been saved.
	errSaveUnknown = errors.New("mcptool: saving the suggestion could not be confirmed")
	// errPrepareFailed is a store error other than ErrUnavailable or ErrInvalidInput, or a prepared record without a
	// term or without both meaning and example; nothing reached the sink.
	errPrepareFailed = errors.New("mcptool: preparing the suggestion failed")
	// errSuggestionID is a prepared record whose ID cannot be shown exactly; nothing reached the sink.
	errSuggestionID = errors.New("mcptool: the prepared suggestion has no usable ID")
	// errStaging is a link or expiry that cannot be shown or, joined with it, a StageSuggestion error: a host summary
	// still matches the host's class, but errStaging is summarised first, so no package text after it does. Nothing is
	// submitted without approval, so the fallback holds for every outcome.
	errStaging = errors.New("mcptool: staging the suggestion failed")
)

// suggester is the write tool's state, fixed when the package is built: save for Prepare and Commit, or stage for
// Handle.
type suggester struct {
	store   SuggestionPreparer
	edition runatal.Edition
	save    func(context.Context, runatal.Suggestion) error
	stage   func(context.Context, runatal.Suggestion) (string, time.Time, error)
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

// approval is the staging result, below untrusted_data. It never echoes the submitted text or snapshot data.
type approval struct {
	Status      string `json:"status" jsonschema:"Always approval_required: nothing is submitted until the user signs in at approval_url and approves the exact text."`
	ApprovalURL string `json:"approval_url" jsonschema:"The link where the user approves or declines the proposal. Show it unchanged."`
	ExpiresAt   string `json:"expires_at" jsonschema:"When the link expires, in RFC 3339."`
}

// suggestionTool declares add_word_suggestion. It declares Prepare and no Handle: the contract requires approval of
// the exact text (doc/contract.adoc, "Approval").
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

// prepare returns the plan of doc/contract.adoc, "Approval". It has no effect, and it is deterministic for the same
// proposal: the time and the hints are in neither Canonical nor Text.
func (s *suggester) prepare(_ context.Context, in suggestionInput) (mcpkit.WritePlan[receipt], error) {
	rec, text, err := s.prepared(in)
	if err != nil {
		return mcpkit.WritePlan[receipt]{}, err
	}
	return mcpkit.WritePlan[receipt]{
		Domain:    proposalDomain + string(s.edition),
		Canonical: rec.Canonical(),
		Text:      text,
		Commit:    func(ctx context.Context) (receipt, error) { return s.commit(ctx, rec) },
	}, nil
}

// prepared validates in against the snapshot and returns the record, whose ID can be shown exactly, and its review
// text. Every error it returns is a bare sentinel: a store error is classified, never returned or wrapped.
func (s *suggester) prepared(in suggestionInput) (rec runatal.Suggestion, text string, err error) {
	rec, err = s.store.PrepareSuggestion(runatal.SuggestionInput{
		Term: in.Term, Meaning: in.Meaning, Example: in.Example, ConceptID: in.ConceptID, Contexts: in.Contexts,
	}, time.Now())
	switch {
	case errors.Is(err, runatal.ErrUnavailable):
		return rec, "", runatal.ErrUnavailable
	case errors.Is(err, runatal.ErrInvalidInput):
		return rec, "", runatal.ErrInvalidInput
	case err != nil:
		return rec, "", errPrepareFailed
	}
	if rec.Edition != s.edition {
		return rec, "", errWrongEdition
	}
	// A host may implement SuggestionPreparer: refuse a record without the fields the contract requires.
	if rec.Term == "" || rec.Meaning == "" && rec.Example == "" {
		return rec, "", errPrepareFailed
	}
	if retrieved.Opaque(rec.ID, suggestionIDBytes) == "" {
		return rec, "", errSuggestionID
	}
	text, err = ReviewText(rec)
	return rec, text, err
}

// commit hands the approved record to the sink. A sink error is classified, never returned or wrapped.
func (s *suggester) commit(ctx context.Context, rec runatal.Suggestion) (receipt, error) {
	if err := s.save(ctx, rec); err != nil {
		if errors.Is(err, ErrSuggestionNotSaved) {
			return receipt{}, ErrSuggestionNotSaved
		}
		return receipt{}, errSaveUnknown
	}
	return receipt{Status: statusReceived, SuggestionID: rec.ID}, nil
}

// stagingTool declares add_word_suggestion for approval in a host page (doc/contract.adoc, "Approval in a host
// page"): a Handle write that only stages a draft, so the kit registers it without Approval.
func stagingTool(s *suggester, w wording) mcpkit.Tool {
	return mcpkit.Write(mcpkit.WriteTool[suggestionInput, approval]{
		Tool: &mcp.Tool{
			Name:        SuggestionToolName,
			Title:       suggestionTitle,
			Description: w.description,
			// The kit derives readOnlyHint false, destructiveHint false and idempotentHint false: each call stages a new
			// draft. Closed-world: an approved draft goes to a fixed review queue.
			Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(false)},
		},
		Output: output.Policy{MaxEnvelopeBytes: suggestionEnvelopeBytes, MaxStringBytes: maxApprovalURLBytes},
		Failures: mcpkit.Failures{
			Fallback: w.fallback,
			Ordered: []mcpkit.Summary{
				// First, so that no class a host error wraps selects a package text; a host summary still can.
				{Class: errStaging, Text: w.fallback},
				{Class: runatal.ErrUnavailable, Text: suggestionUnavailableText},
				{Class: runatal.ErrInvalidInput, Text: suggestionInvalidText},
				{Class: output.ErrInvalidArgument, Text: suggestionInvalidText},
			},
		},
		Handle: s.handle,
	}).WithShortDescription(w.short)
}

// handle prepares as prepare does, hands the record to the host's draft store and returns its approval link.
func (s *suggester) handle(ctx context.Context, _ *mcp.CallToolRequest, in suggestionInput) (approval, error) {
	rec, _, err := s.prepared(in)
	if err != nil {
		return approval{}, err
	}
	link, expires, err := s.stage(ctx, rec)
	if err != nil {
		return approval{}, errors.Join(errStaging, err)
	}
	stamp, err := expires.MarshalText() // RFC 3339; refuses a year outside 0 to 9999
	if u, uerr := url.Parse(link); uerr != nil || err != nil || !expires.After(time.Now()) ||
		retrieved.Opaque(link, maxApprovalURLBytes) == "" || strings.ContainsFunc(link, unicode.IsSpace) || u.Scheme != "https" ||
		u.Hostname() == "" {
		return approval{}, errStaging
	}
	return approval{Status: statusApprovalRequired, ApprovalURL: link, ExpiresAt: string(stamp)}, nil
}
