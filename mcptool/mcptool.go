// Package mcptool ships Runatal's MCP tools as a go-mcpkit tool package.
//
// An internal host and a partner host each add it with one AddPackage call per endpoint. The host builds the store, keeps it
// current with refresh.Store.Run, and owns everything around the call: admission, authorization, the event_id,
// audit and metrics. This package never receives an endpoint, a builder, an identity, a token or host
// configuration.
//
//	p, err := mcptool.Package(store, runatal.InternalView, mcptool.Options{OnMiss: logMiss, Contact: "team-x in #team-x-help"})
//	if err != nil {
//		return err
//	}
//	if err := ep.AddPackage(p, mcpkit.HostPolicy{Admit: admit, Authorize: authorize}); err != nil {
//		return err
//	}
//
// The package declares one read-only tool, [ToolName]. It looks up 1 to 10 terms per call and answers with one row
// per term, in input order, each a projection of [runatal.Result]: by default a short row (the flags, the best
// candidate or the first standard pointer, and counts of what was left out), and with full set for a single term the
// full record. Every string from the snapshot is normalised and bounded with go-mcpkit's retrieved package, lists are
// capped and report what they left out, and the whole envelope stays within 48 KiB. A failure is a fixed literal that never renders an
// error, a query or snapshot text.
//
// The same code serves both editions: the view chooses the wording, and a result from the other edition fails the
// call instead of being shown. Partner wording names nothing internal.
//
// Like the root package, mcptool starts no goroutines, reads no environment and does no logging: every record that
// [runatal.NewMiss] returns for a lookup is handed to [Options.OnMiss], and the host writes it.
//
// With [Options.SaveSuggestion] set, the package also declares the additive write [SuggestionToolName]
// (doc/contract.adoc, "Word suggestions"):
// it validates a proposed word, meaning or example against the installed snapshot with
// [SuggestionPreparer.PrepareSuggestion] and, once the client has approved the exact review text, hands the
// identity-free record to the host's sink. The write requires approval (go-mcpkit ADR 0005): a host serves it only on
// a protected endpoint whose write policy has Approval, with HostPolicy.AllowWrites and its own texts for the three
// approval refusals (README), and builds a second package without SaveSuggestion for its other endpoints.
//
// With [Options.StageSuggestion] set instead, the host approves on its own page (doc/contract.adoc, "Approval in a
// host page"): the tool prepares the record the same way, hands it to the host's draft store and returns the link where
// the user signs in and approves its [ReviewText]. Nothing is submitted until then.
package mcptool

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/entur/go-mcpkit"
	"github.com/entur/go-mcpkit/output"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
)

// Names a host can use in its admission and authorization policy.
const (
	// PackageName is the go-mcpkit package name.
	PackageName = "runatal"
	// ToolName is the read tool the package always declares.
	ToolName = "suggest_word_meaning"
	// SuggestionToolName is the write tool the package declares when Options.SaveSuggestion or
	// Options.StageSuggestion is set.
	SuggestionToolName = "add_word_suggestion"
)

// Owner of the package, as the host's admission sees it. It is never shown to a client.
const (
	ownerTeam    = "team-ki-effekt"
	ownerContact = "https://github.com/entur/go-runatal/issues"
)

// maxContactBytes bounds Options.Contact.
const maxContactBytes = 128

// Lookuper answers a lookup from the installed snapshot. *refresh.Store and *runatal.Engine satisfy it.
type Lookuper interface {
	Lookup(q runatal.Query) (runatal.Result, error)
}

// Options configures Package. The zero value is valid.
type Options struct {
	// OnMiss receives the record of every looked-up term for which runatal.NewMiss returns one: a term where neither
	// the dictionary nor the standard pointer lookup found a match, or an unknown compound answered with its last part
	// (doc/contract.adoc, "Missing words"). A call with several terms hands over one record per such term, repeats
	// included, in input order, and only after every term has been
	// answered; a call that fails before dispatch hands over none. The host writes each as one runatal_miss log event and may add
	// its own service name and, on a partner host, the partner organisation, which it can take from ctx. The record
	// never holds the phrase. OnMiss runs synchronously on the call's goroutine before the result is returned, so it
	// must not block; a panic fails the call with the fallback text, and callbacks that ran before it stay run. Nil
	// drops misses.
	OnMiss func(ctx context.Context, m runatal.Miss)
	// SaveSuggestion, when set, adds the write tool add_word_suggestion, and the store must then implement
	// SuggestionPreparer. It runs only after the client approved the exact review text. It receives every approved
	// suggestion of the view's edition and returns nil only when the suggestion is durably accepted or an identical
	// one (same edition and ID) is already retained; it keeps the first accepted record. It returns
	// ErrSuggestionNotSaved, or an error wrapping it, only when this attempt was refused before anything new was
	// committed; any other error means the outcome is unknown. The error is never shown or passed on: the tool answers
	// with a fixed text. It runs on the call's goroutine and must honour ctx.
	// The record holds no identity; what a host may keep beside it is in doc/contract.adoc, "Host obligations".
	SaveSuggestion func(ctx context.Context, s runatal.Suggestion) error
	// StageSuggestion, when set instead of SaveSuggestion, adds add_word_suggestion for approval in the host's own
	// page, and the store must then implement SuggestionPreparer. It receives every prepared suggestion of the view's
	// edition, stores it as a bounded, expiring, one-time draft, and returns the absolute https URL of the page where
	// the same user signs in and approves its ReviewText, at most 512 bytes with a hostname and no white space, and
	// when that link expires, in the future; the tool shows expires in its own zone. It never submits: the host commits
	// only after that approval (doc/contract.adoc, "Approval in a host page"). A link or expiry that cannot be shown
	// fails the call with the fallback text. Its error is never shown: a host summary (mcpkit.HostPolicy.Failures) for
	// its class selects the host's text, except for go-mcpkit's approval classes, which answer the fallback, and any
	// other error the fallback. Every such text must hold when a draft may already exist. It runs on the call's
	// goroutine and must honour ctx.
	StageSuggestion func(ctx context.Context, s runatal.Suggestion) (url string, expires time.Time, err error)
	// Contact is whom internal users contact when a tool keeps failing, for example a team and its chat channel. The
	// internal fallback texts end with "contact <Contact>."; empty names the team that runs the service. It is at
	// most 128 bytes of printable UTF-8 text without leading or trailing space. The partner view refuses it: partner
	// wording names no one internal.
	Contact string
}

// SuggestionPreparer validates and canonicalises a word suggestion against the installed snapshot.
// *refresh.Store and *runatal.Engine satisfy it.
type SuggestionPreparer interface {
	PrepareSuggestion(in runatal.SuggestionInput, at time.Time) (runatal.Suggestion, error)
}

// ErrSuggestionNotSaved is what SaveSuggestion returns, or wraps, when it refused this attempt before anything new
// was committed: a policy or quota refusal, a proven abort, or an ID whose stored content differs.
var ErrSuggestionNotSaved = errors.New("mcptool: suggestion not saved")

// errWrongEdition reports a result from another edition than the view's: the host wired a store for the other
// view. The call fails with the fallback text and nothing from the result is shown.
var errWrongEdition = errors.New("mcptool: the store answered from another edition than the view")

// errOutputTooLarge reports a payload past its budget. The caps make it unreachable; the call fails with the
// fallback text rather than return it.
var errOutputTooLarge = errors.New("mcptool: the payload is past its budget")

// Package returns the tool package for one view: [runatal.InternalView] for the internal host, [runatal.PartnerView]
// for the partner host, with a store built for the same view. It returns an error wrapping [runatal.ErrInvalidView]
// for the zero or an unknown view, and an error for a nil store, a typed nil such as a nil *refresh.Store included,
// and for an invalid opts.Contact or one given with the partner view. With opts.SaveSuggestion set, it also returns
// an error when the store does not implement [SuggestionPreparer]; likewise with opts.StageSuggestion, and setting both
// is an error.
// Package registers nothing; the host passes the result to AddPackage once per endpoint.
func Package(store Lookuper, view runatal.View, opts Options) (mcpkit.Package, error) {
	edition, err := view.Edition()
	if err != nil {
		return mcpkit.Package{}, err
	}
	if isNil(store) {
		return mcpkit.Package{}, errors.New("mcptool: nil Lookuper")
	}
	if err := checkContact(view, opts.Contact); err != nil {
		return mcpkit.Package{}, err
	}
	w := wordingFor(view, opts.Contact)
	t := &tool{store: store, edition: edition, onMiss: opts.OnMiss}
	tools := []mcpkit.Tool{readTool(t, w)}
	if opts.SaveSuggestion != nil && opts.StageSuggestion != nil {
		return mcpkit.Package{}, errors.New("mcptool: set at most one of SaveSuggestion and StageSuggestion")
	}
	if opts.SaveSuggestion != nil || opts.StageSuggestion != nil {
		prep, ok := store.(SuggestionPreparer)
		if !ok {
			return mcpkit.Package{}, errors.New("mcptool: add_word_suggestion needs a store that implements SuggestionPreparer")
		}
		s := &suggester{store: prep, edition: edition, save: opts.SaveSuggestion, stage: opts.StageSuggestion}
		if s.stage != nil {
			tools = append(tools, stagingTool(s, stagingWordingFor(view, opts.Contact)))
		} else {
			tools = append(tools, suggestionTool(s, suggestionWordingFor(view, opts.Contact)))
		}
	}
	return mcpkit.Package{
		Name:  PackageName,
		Owner: mcpkit.Owner{Team: ownerTeam, Contact: ownerContact},
		Tools: tools,
	}, nil
}

// readTool declares suggest_word_meaning.
func readTool(t *tool, w wording) mcpkit.Tool {
	return mcpkit.Read(mcpkit.ReadTool[input, answer]{
		Tool: &mcp.Tool{
			Name:        ToolName,
			Title:       title,
			Description: w.description,
			// Read-only, as the kit also sets: the tool submits nothing, whatever "suggest" may sound like. Closed-world:
			// it answers from the installed snapshot and reaches nothing else.
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
		},
		Output: output.Policy{MaxEnvelopeBytes: maxEnvelopeBytes, MaxStringBytes: maxStringBytes},
		Failures: mcpkit.Failures{
			Fallback: w.fallback,
			Ordered: []mcpkit.Summary{
				{Class: runatal.ErrUnavailable, Text: unavailableText},
				{Class: runatal.ErrInvalidInput, Text: invalidInputText},
				{Class: output.ErrInvalidArgument, Text: invalidInputText},
			},
		},
		Handle: t.lookup,
	}).WithShortDescription(w.short)
}

// checkContact validates Options.Contact for the view.
func checkContact(view runatal.View, contact string) error {
	switch {
	case contact == "":
		return nil
	case view == runatal.PartnerView:
		return errors.New("mcptool: Contact is for the internal view only")
	case len(contact) > maxContactBytes || !utf8.ValidString(contact) || strings.TrimSpace(contact) != contact:
		return errors.New("mcptool: invalid Contact")
	}
	for _, r := range contact {
		if !unicode.IsPrint(r) {
			return errors.New("mcptool: invalid Contact")
		}
	}
	return nil
}

// isNil reports whether store is nil or holds a nil pointer, map, slice, func, channel or interface: a typed nil
// passes an interface comparison with nil and would only fail on the first call.
func isNil(store Lookuper) bool {
	if store == nil {
		return true
	}
	switch v := reflect.ValueOf(store); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}

// tool is the handler's state, fixed when the package is built.
type tool struct {
	store   Lookuper
	edition runatal.Edition
	onMiss  func(context.Context, runatal.Miss)
}

// maxTerms is the most terms one call may look up.
const maxTerms = 10

// input is the tool's arguments. The kit infers the input schema from it and refuses unknown properties; the
// handler checks the number of terms and the engine enforces the other limits and that every ID is known.
type input struct {
	Terms     []string `json:"terms" jsonschema:"The whole terms to look up, as written: 1 to 10 entries, each a word, abbreviation or phrase of at most 128 characters and 16 words."`
	Phrase    string   `json:"phrase,omitempty" jsonschema:"Optional. The sentence the terms appeared in, at most 2,048 characters. It is used for ranking every term only and is never recorded."`
	Sender    string   `json:"sender,omitempty" jsonschema:"Optional. Perspective ID of whoever wrote the terms. Empty gives neutral scoring."`
	Recipient string   `json:"recipient,omitempty" jsonschema:"Optional. Perspective ID of whoever the answer is for. Empty means the sender's."`
	Contexts  []string `json:"contexts,omitempty" jsonschema:"Optional. At most 8 context IDs, such as a transport mode or a data format."`
	Full      bool     `json:"full,omitempty" jsonschema:"Optional, only with one term. True returns the full record of the term instead of the short answer."`
}

// lookup answers every term in input order. Any failure withholds all rows, and OnMiss runs only after every
// lookup, edition check and projection has succeeded.
func (t *tool) lookup(ctx context.Context, _ *mcp.CallToolRequest, in input) (answer, error) {
	if n := len(in.Terms); n < 1 || n > maxTerms || in.Full && n != 1 {
		return answer{}, runatal.ErrInvalidInput
	}
	rows := make([]result, 0, len(in.Terms))
	var misses []runatal.Miss
	for _, term := range in.Terms {
		q := runatal.Query{Term: term, Phrase: in.Phrase, Sender: in.Sender, Recipient: in.Recipient, Contexts: in.Contexts}
		res, err := t.store.Lookup(q)
		if err != nil {
			return answer{}, err
		}
		if res.Snapshot.Edition != t.edition {
			return answer{}, errWrongEdition
		}
		if t.onMiss != nil {
			if m, ok := runatal.NewMiss(q, res, time.Now()); ok {
				misses = append(misses, m)
			}
		}
		if !in.Full {
			rows = append(rows, projectShort(res))
			continue
		}
		row, err := project(res)
		if err != nil {
			return answer{}, err
		}
		rows = append(rows, row)
	}
	out := answer{Results: rows}
	if n, err := encodedSize(out); err != nil || n > payloadBytes {
		return answer{}, errors.Join(errOutputTooLarge, err)
	}
	for _, m := range misses {
		t.onMiss(ctx, m)
	}
	return out, nil
}
