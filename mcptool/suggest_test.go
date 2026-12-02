package mcptool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/entur/go-mcpkit"
	"github.com/entur/go-mcpkit/httpguard"
	"github.com/entur/go-mcpkit/mcpkittest/packagetest"
	"github.com/entur/go-mcpkit/mcpkittest/trust"
	"github.com/entur/go-mcpkit/output"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"

	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
)

// The store a host builds and the engine itself both prepare suggestions.
var (
	_ SuggestionPreparer = (*refresh.Store)(nil)
	_ SuggestionPreparer = (*runatal.Engine)(nil)
)

// The failure literals of doc/contract.adoc, "Word suggestions", spelled out here rather than taken from wording.go.
const (
	contractUnavailable = "Word suggestions are temporarily unavailable because the dictionary is not loaded. No new suggestion was " +
		"submitted by this attempt."
	contractInvalid = "This proposal cannot be used. Give a term and at least one of meaning or example. Use a known concept_id if you " +
		"give one, only known context IDs, and stay within the field limits."
	contractNotSaved       = "This attempt did not save a new suggestion. Check your access and the proposal before trying again."
	contractUnknownOutcome = "Saving the suggestion could not be confirmed. It may already have been received. Retry only if the user " +
		"asks, with the same text and fields."
	contractFallbackInternal = "The submission could not be confirmed. It may already have been received. Retry only if the user asks, " +
		"with the same text and fields. If this continues, contact the team that runs this service."
	contractFallbackPartner = "The submission could not be confirmed. It may already have been received. Retry only if the user asks, " +
		"with the same text and fields. If this continues, tell your contact at Entur."
)

func contractFallback(v runatal.View) string {
	if v == runatal.PartnerView {
		return contractFallbackPartner
	}
	return contractFallbackInternal
}

// fixtures returns the engine of a view's fixture and of the other edition's.
func fixtures(t *testing.T, v runatal.View) (own, other *runatal.Engine) {
	t.Helper()
	internal := loadFixture(t, "../testdata/internal/manifest.json", "../testdata/internal/snapshot.json", runatal.InternalView)
	partner := loadFixture(t, "../testdata/partner/manifest.json", "../testdata/partner/snapshot.json", runatal.PartnerView)
	if v == runatal.PartnerView {
		return partner, internal
	}
	return internal, partner
}

// writeStore serves lookups and suggestions from a real engine, except for a few terms that stand for a store
// failure: "nede" asks a refresh store that has no snapshot yet, "annensteds" prepares on the other edition's
// engine, "rar" fails with an unclassified error, and "giftig" returns a record whose ID carries trust canaries.
type writeStore struct {
	e, other *runatal.Engine
	empty    *refresh.Store
}

func (s writeStore) Lookup(q runatal.Query) (runatal.Result, error) { return s.e.Lookup(q) }

func (s writeStore) PrepareSuggestion(in runatal.SuggestionInput, at time.Time) (runatal.Suggestion, error) {
	switch in.Term {
	case "nede":
		return s.empty.PrepareSuggestion(in, at)
	case "annensteds":
		return s.other.PrepareSuggestion(in, at)
	case "rar":
		return runatal.Suggestion{}, fmt.Errorf("store detail %s: %w", in.Meaning, output.ErrPermissionDenied)
	case "giftig":
		rec, err := s.e.PrepareSuggestion(in, at)
		rec.ID = trust.Poison("id")
		return rec, err
	}
	return s.e.PrepareSuggestion(in, at)
}

func newWriteStore(t testing.TB, own, other *runatal.Engine, v runatal.View) writeStore {
	t.Helper()
	empty, err := refresh.NewStore(neverSource{}, refresh.Config{View: v})
	if err != nil {
		t.Fatal(err)
	}
	return writeStore{e: own, other: other, empty: empty}
}

// neverSource is a refresh source that is never asked: the store is never run.
type neverSource struct{}

func (neverSource) Fetch(context.Context, refresh.Current) (refresh.Download, error) {
	return refresh.Download{}, errors.New("not used")
}

// sink is a fake host sink. It keeps the first record per ID, like a deduplicating store, and records every call.
// A few terms stand for a sink failure.
type sink struct {
	mu    sync.Mutex
	saved map[string]runatal.Suggestion
	calls []runatal.Suggestion
}

func newSink() *sink { return &sink{saved: map[string]runatal.Suggestion{}} }

func (k *sink) save(_ context.Context, s runatal.Suggestion) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, s)
	switch s.Term {
	case "avvist":
		return fmt.Errorf("quota for %s: %w", s.Meaning, ErrSuggestionNotSaved)
	case "tapt":
		return errors.New("commit timed out: " + s.Meaning)
	case "forkledd":
		return fmt.Errorf("adapter: %w; %w", runatal.ErrInvalidInput, output.ErrUpstreamFailure)
	case "panikk":
		panic("sink: " + s.Meaning)
	}
	if _, ok := k.saved[s.ID]; !ok {
		k.saved[s.ID] = s
	}
	return nil
}

// receiptOf decodes a successful write's envelope.
func receiptOf(t testing.TB, res *mcp.CallToolResult) (string, receipt) {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		EventID       string  `json:"event_id"`
		UntrustedData receipt `json:"untrusted_data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	return env.EventID, env.UntrustedData
}

// accepted is one proposal the tool must accept, with hints derived by hand from the fixture files: both the
// internal and the partner fixture hold "rute" (concept line) and "spor" (concept quay), and neither holds
// "fjasebillett".
type accepted struct {
	args    map[string]any
	in      runatal.SuggestionInput
	kind    runatal.SuggestionKind
	known   bool
	matches *bool
}

func acceptedCases() []accepted {
	return []accepted{
		{map[string]any{"term": "Fjasebillett", "meaning": "En billett for fjas."},
			runatal.SuggestionInput{Term: "Fjasebillett", Meaning: "En billett for fjas."}, runatal.SuggestionTerm, false, nil},
		{map[string]any{"term": "rute", "meaning": "Et rutemønster.", "contexts": []string{"mode-rail", "mode-rail"}},
			runatal.SuggestionInput{Term: "rute", Meaning: "Et rutemønster.", Contexts: []string{"mode-rail", "mode-rail"}},
			runatal.SuggestionSense, true, nil},
		{map[string]any{"term": "spor", "example": "Toget går fra spor 3.", "concept_id": "quay"},
			runatal.SuggestionInput{Term: "spor", Example: "Toget går fra spor 3.", ConceptID: "quay"},
			runatal.SuggestionExample, true, new(true)},
		{map[string]any{"term": "spor", "example": "Linja kjører på spor 2.", "concept_id": "line"},
			runatal.SuggestionInput{Term: "spor", Example: "Linja kjører på spor 2.", ConceptID: "line"},
			runatal.SuggestionExample, true, new(false)},
	}
}

// review is the review text of a proposal, written out by hand from doc/contract.adoc, "Review text": the queue line,
// then each field's label line and its indented lines, or "(not given)" on the label line.
func review(e runatal.Edition, lines ...string) string {
	return strings.Join(append([]string{"Review queue: " + string(e)}, lines...), "\n")
}

func TestSuggestionTool(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			own, other := fixtures(t, v)
			ed := own.Metadata().Edition
			var sinks []*sink
			makePackage := func(tb testing.TB) mcpkit.Package {
				k := newSink()
				sinks = append(sinks, k)
				p, err := Package(newWriteStore(tb, own, other, v), v, Options{SaveSuggestion: k.save})
				if err != nil {
					tb.Fatal(err)
				}
				return p
			}
			submitted := []string{"Fjasebillett", "fjas", "rutemønster", "Toget går", "Linja kjører", own.Metadata().SHA256}
			receivedAs := func(in runatal.SuggestionInput) func(testing.TB, *mcp.CallToolResult) {
				want, err := own.PrepareSuggestion(in, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				return func(t testing.TB, res *mcp.CallToolResult) {
					t.Helper()
					id, got := receiptOf(t, res)
					if id != packagetest.EventID || got != (receipt{Status: "received", SuggestionID: want.ID}) {
						t.Errorf("receipt %q %+v, want the ID %s", id, got, want.ID)
					}
					raw, err := json.Marshal(res)
					if err != nil {
						t.Fatal(err)
					}
					for _, s := range submitted {
						if strings.Contains(string(raw), s) {
							t.Errorf("the result echoes %q: %s", s, raw)
						}
					}
				}
			}
			// The review texts of the accepted proposals, in the order of acceptedCases.
			reviews := []string{
				review(ed, "Term:", "  Fjasebillett", "Meaning:", "  En billett for fjas.", "Example: (not given)",
					"Concept ID: (not given)", "Contexts: (not given)"),
				review(ed, "Term:", "  rute", "Meaning:", "  Et rutemønster.", "Example: (not given)", "Concept ID: (not given)",
					"Contexts:", "  mode-rail"),
				review(ed, "Term:", "  spor", "Meaning: (not given)", "Example:", "  Toget går fra spor 3.", "Concept ID:", "  quay",
					"Contexts: (not given)"),
				review(ed, "Term:", "  spor", "Meaning: (not given)", "Example:", "  Linja kjører på spor 2.", "Concept ID:", "  line",
					"Contexts: (not given)"),
			}
			var cases []packagetest.ApprovedCase
			cases = append(cases, packagetest.ApprovedCase{Case: packagetest.Case{Tool: ToolName, Arguments: map[string]any{"term": "rute"}}})
			for i, a := range acceptedCases() {
				cases = append(cases, packagetest.ApprovedCase{
					Case:           packagetest.Case{Tool: SuggestionToolName, Arguments: a.args, Check: receivedAs(a.in)},
					WantReviewBody: reviews[i]})
			}
			// Characters that could hide or reorder text are shown as escapes, a backslash is doubled, a space that ends
			// a line is escaped, and an empty line stays empty.
			escaped := runatal.SuggestionInput{Term: "Fjas\u00adbillett",
				Meaning: "Første linje  \n\n\tInnrykk\u00a0her \u202eevil\u202c og \u200bnull\nC:\\sti",
				Example: "Toget\u0085går\u2028nå \U000e0041\u2764\ufe0f"}
			fallback := contractFallback(v)
			fails := func(args map[string]any, literal string) packagetest.ApprovedCase {
				return packagetest.ApprovedCase{Case: packagetest.Case{Tool: SuggestionToolName, Arguments: args, WantError: true,
					Check: failsWith(literal)}}
			}
			// approvedFails is a call refused only after approval, by the sink or after Commit was entered.
			approvedFails := func(term, literal string) packagetest.ApprovedCase {
				c := fails(map[string]any{"term": term, "meaning": "m"}, literal)
				c.WantReviewBody = review(ed, "Term:", "  "+term, "Meaning:", "  m", "Example: (not given)", "Concept ID: (not given)",
					"Contexts: (not given)")
				return c
			}
			cases = append(cases,
				// A duplicate: the sink returns nil again and the receipt has the same ID.
				packagetest.ApprovedCase{
					Case: packagetest.Case{Tool: SuggestionToolName, Arguments: acceptedCases()[0].args,
						Check: receivedAs(acceptedCases()[0].in)},
					WantReviewBody: reviews[0]},
				packagetest.ApprovedCase{
					Case: packagetest.Case{Tool: SuggestionToolName,
						Arguments: map[string]any{"term": escaped.Term, "meaning": escaped.Meaning, "example": escaped.Example},
						Check:     receivedAs(escaped)},
					WantReviewBody: review(ed, "Term:", `  Fjas\u{00AD}billett`, "Meaning:", `  Første linje \u{0020}`, "",
						`  \u{0009}Innrykk\u{00A0}her \u{202E}evil\u{202C} og \u{200B}null`, `  C:\\sti`, "Example:",
						`  Toget\u{0085}går\u{2028}nå \u{E0041}❤\u{FE0F}`, "Concept ID: (not given)", "Contexts: (not given)")},
				// Invalid input is refused before any challenge.
				fails(map[string]any{"term": "fjas", "meaning": " \n", "example": "\t"}, contractInvalid),
				fails(map[string]any{"term": "fjas"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "contexts": []string{"mode-space"}}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "concept_id": "no-such-concept"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "kind": "term"}, contractInvalid),
				fails(map[string]any{"meaning": "m"}, contractInvalid),
				fails(map[string]any{"term": 5, "meaning": "m"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": trust.Poison("meaning")}, contractInvalid),
				// Within every field limit, but its review text would be 16 KiB: refused, never truncated.
				fails(map[string]any{"term": "fjas", "example": "a" + strings.Repeat("\u00a0", 2046) + "a"}, contractInvalid),
				// Store failures, before any challenge.
				fails(map[string]any{"term": "nede", "meaning": "m"}, contractUnavailable),
				fails(map[string]any{"term": "annensteds", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "rar", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "giftig", "meaning": "m"}, fallback),
				// Sink failures, after approval.
				approvedFails("avvist", contractNotSaved),
				approvedFails("tapt", contractUnknownOutcome),
				approvedFails("forkledd", contractUnknownOutcome),
				approvedFails("panikk", fallback),
			)
			packagetest.CheckApprovedWrites(t, makePackage, cases)

			// Two packages for the cases, one per profile, and two for the runner's probes (legacy, decline, tamper
			// and crossed answers), which never reach the sink.
			if len(sinks) != 4 {
				t.Fatalf("%d packages built, want two for the cases and two for the probes", len(sinks))
			}
			for i, k := range sinks[2:] {
				if len(k.calls) != 0 {
					t.Errorf("probe sink %d was called %d times", i, len(k.calls))
				}
			}
			for i, k := range sinks[:2] {
				var terms []string
				for _, c := range k.calls {
					terms = append(terms, c.Term)
				}
				want := []string{"Fjasebillett", "rute", "spor", "spor", "Fjasebillett", "Fjas\u00adbillett", "avvist", "tapt",
					"forkledd", "panikk"}
				if !slices.Equal(terms, want) {
					t.Errorf("sink %d was called for %q, want %q", i, terms, want)
				}
				if len(k.saved) != len(acceptedCases())+1 {
					t.Errorf("sink %d keeps %d records, want %d", i, len(k.saved), len(acceptedCases())+1)
				}
				for j, in := range append(inputs(acceptedCases()), escaped) {
					got := k.calls[j]
					if j == len(acceptedCases()) {
						got = k.calls[j+1] // after the duplicate
					}
					want, err := own.PrepareSuggestion(in, got.At)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("sink %d received\n%+v\nwant the prepared record\n%+v", i, got, want)
					}
				}
				for j, a := range acceptedCases() {
					got := k.calls[j]
					if got.Kind != a.kind || got.KnownTerm != a.known || !reflect.DeepEqual(got.ConceptMatchesTerm, a.matches) ||
						got.Edition != own.Metadata().Edition || got.At.Location() != time.UTC {
						t.Errorf("sink %d: %s hints %s %v %v, want %s %v %v", i, a.in.Term, got.Kind, got.KnownTerm,
							got.ConceptMatchesTerm, a.kind, a.known, a.matches)
					}
				}
				if first, dup := k.calls[0], k.calls[4]; first.ID != dup.ID || k.saved[first.ID].At != first.At {
					t.Errorf("sink %d: the duplicate has ID %s, the first %s, or replaced the first record", i, dup.ID, first.ID)
				}
			}
		})
	}
}

func inputs(cs []accepted) []runatal.SuggestionInput {
	var out []runatal.SuggestionInput
	for _, c := range cs {
		out = append(out, c.in)
	}
	return out
}

// TestPrepareClassifiesErrors calls prepare and the plan's Commit directly: they return bare sentinels only, so no
// error class the store or the sink wrapped can reach failure selection; prepare never calls the sink, and the sink
// runs only in Commit.
func TestPrepareClassifiesErrors(t *testing.T) {
	own, other := fixtures(t, runatal.InternalView)
	store := newWriteStore(t, own, other, runatal.InternalView)
	for _, tc := range []struct {
		name    string
		term    string
		sinkErr error
		prepErr error // from prepare; nil means a plan whose Commit runs the sink once
		want    error // from Commit
	}{
		{"received", "fjas", nil, nil, nil},
		{"not saved", "fjas", fmt.Errorf("quota: %w", ErrSuggestionNotSaved), nil, ErrSuggestionNotSaved},
		{"unknown outcome", "fjas", errors.New("timeout"), nil, errSaveUnknown},
		{"sink wraps other classes", "fjas", fmt.Errorf("%w %w %w %w", runatal.ErrInvalidInput, runatal.ErrUnavailable,
			output.ErrUpstreamFailure, mcpkit.ErrApprovalDeclined), nil, errSaveUnknown},
		{"unavailable", "nede", nil, runatal.ErrUnavailable, nil},
		{"wrong edition", "annensteds", nil, errWrongEdition, nil},
		{"store error", "rar", nil, errPrepareFailed, nil},
		{"poisoned ID", "giftig", nil, errSuggestionID, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := 0
			s := &suggester{store: store, edition: runatal.EditionInternal, save: func(context.Context, runatal.Suggestion) error {
				saved++
				return tc.sinkErr
			}}
			plan, err := s.prepare(context.Background(), suggestionInput{Term: tc.term, Meaning: "m"})
			if err != tc.prepErr || saved != 0 {
				t.Fatalf("prepare: error %v, want exactly %v; the sink ran %d times", err, tc.prepErr, saved)
			}
			if err != nil {
				if plan.Commit != nil || plan.Text != "" || plan.Canonical != nil || plan.Domain != "" {
					t.Fatalf("a failed prepare returned a plan %+v", plan)
				}
				return
			}
			got, err := plan.Commit(context.Background())
			if err != tc.want || saved != 1 {
				t.Fatalf("Commit: error %v, want exactly %v; the sink ran %d times", err, tc.want, saved)
			}
			if err != nil && got != (receipt{}) || err == nil && got.Status != "received" {
				t.Fatalf("receipt %+v with error %v", got, err)
			}
		})
	}
	// A store error that wraps ErrInvalidInput together with another class comes out as ErrInvalidInput alone.
	s := &suggester{store: classed{fmt.Errorf("%w %w", runatal.ErrInvalidInput, output.ErrPermissionDenied)},
		edition: runatal.EditionInternal, save: func(context.Context, runatal.Suggestion) error { panic("not reached") }}
	if _, err := s.prepare(context.Background(), suggestionInput{Term: "t", Meaning: "m"}); err != runatal.ErrInvalidInput {
		t.Fatalf("error %v, want exactly ErrInvalidInput", err)
	}
	// A record no review text can render faithfully fails with the fallback, before the sink.
	for name, edit := range map[string]func(*runatal.Suggestion){
		"invalid UTF-8": func(r *runatal.Suggestion) { r.Meaning = "a\xffb" },
		"empty context": func(r *runatal.Suggestion) { r.Contexts = []string{""} },
		"empty term":    func(r *runatal.Suggestion) { r.Term = "" },
	} {
		s := &suggester{store: edited{store, edit}, edition: runatal.EditionInternal,
			save: func(context.Context, runatal.Suggestion) error { panic("not reached") }}
		if _, err := s.prepare(context.Background(), suggestionInput{Term: "fjas", Meaning: "m"}); err != errReviewText {
			t.Errorf("%s: error %v, want exactly errReviewText", name, err)
		}
	}
}

// TestPrepareDeterministic prepares the same proposal twice, at different times: the plans have the same domain,
// canonical bytes and review text, and each commits its own record. The canonical bytes are the record's, whose
// SHA-256 gives its ID, and the domain names the version and the edition.
func TestPrepareDeterministic(t *testing.T) {
	for _, v := range views {
		own, other := fixtures(t, v)
		ed := own.Metadata().Edition
		var saved []runatal.Suggestion
		s := &suggester{store: newWriteStore(t, own, other, v), edition: ed,
			save: func(_ context.Context, r runatal.Suggestion) error { saved = append(saved, r); return nil }}
		in := suggestionInput{Term: " Fjasebillett ", Meaning: "En billett\r\n\r\nfor fjas", Contexts: []string{"mode-water", "mode-rail", "mode-water"}}
		first, err := s.prepare(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
		second, err := s.prepare(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if first.Domain != "runatal/proposal-v1/"+string(ed) || second.Domain != first.Domain ||
			!bytes.Equal(first.Canonical, second.Canonical) || first.Text != second.Text {
			t.Errorf("%s: two plans differ:\n%+v\n%+v", v, first, second)
		}
		want := review(ed, "Term:", "  Fjasebillett", "Meaning:", "  En billett", "", "  for fjas", "Example: (not given)",
			"Concept ID: (not given)", "Contexts:", "  mode-rail", "  mode-water")
		if first.Text != want {
			t.Errorf("%s: review text\n%s\nwant\n%s", v, first.Text, want)
		}
		for _, p := range []mcpkit.WritePlan[receipt]{first, second} {
			if _, err := p.Commit(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if len(saved) != 2 || saved[0].ID != saved[1].ID || !saved[1].At.After(saved[0].At) {
			t.Fatalf("%s: saved %+v", v, saved)
		}
		sum := sha256.Sum256(first.Canonical)
		if !bytes.Equal(first.Canonical, saved[0].Canonical()) || "ws1_"+hex.EncodeToString(sum[:16]) != saved[0].ID {
			t.Errorf("%s: the canonical bytes are not the saved record's or do not hash to its ID %s", v, saved[0].ID)
		}
	}
}

// classed is a preparer that always fails with err.
type classed struct{ err error }

func (c classed) PrepareSuggestion(runatal.SuggestionInput, time.Time) (runatal.Suggestion, error) {
	return runatal.Suggestion{}, c.err
}

// edited prepares on its store and then changes the record.
type edited struct {
	store SuggestionPreparer
	edit  func(*runatal.Suggestion)
}

func (e edited) PrepareSuggestion(in runatal.SuggestionInput, at time.Time) (runatal.Suggestion, error) {
	s, err := e.store.PrepareSuggestion(in, at)
	e.edit(&s)
	return s, err
}

// testApproval is an approval policy for registration tests; no call is approved with it.
func testApproval() *mcpkit.Approval {
	return &mcpkit.Approval{Audience: "test", Epoch: "1", Question: "Approve exactly this text?",
		Keys:        []mcpkit.ApprovalKey{{ID: "test", Secret: []byte("a test approval key, 32 bytes or more")}},
		Principal:   func(context.Context) (string, error) { return "test", nil },
		TrustClient: func(context.Context) error { return nil }}
}

// approvalFailures are host summaries for the three approval refusals, which a host must supply for a packaged
// approval-required write.
func approvalFailures() []mcpkit.Summary {
	return []mcpkit.Summary{
		{Class: mcpkit.ErrApprovalUnavailable, Text: "Approval is unavailable; this attempt submitted nothing."},
		{Class: mcpkit.ErrApprovalDeclined, Text: "Approval was declined; this attempt submitted nothing."},
		{Class: mcpkit.ErrApprovalInvalid, Text: "The approval is invalid or expired; this attempt submitted nothing."},
	}
}

// TestSuggestionPackage checks where a host can serve the write: only on a protected endpoint whose write policy has
// Approval, with AllowWrites and the three approval summaries. A write policy without Approval refuses it, since
// the tool has no Handle mode.
func TestSuggestionPackage(t *testing.T) {
	own, other := fixtures(t, runatal.InternalView)
	store := newWriteStore(t, own, other, runatal.InternalView)
	save := newSink().save

	p, err := Package(store, runatal.InternalView, Options{})
	if err != nil || len(p.Tools) != 1 {
		t.Fatalf("without SaveSuggestion: %d tools, %v", len(p.Tools), err)
	}
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"term": "rute"}}})

	if _, err := Package(fake{meta: meta(runatal.EditionInternal)}, runatal.InternalView, Options{SaveSuggestion: save}); err == nil ||
		!strings.Contains(err.Error(), "SuggestionPreparer") {
		t.Errorf("a store without PrepareSuggestion: %v", err)
	}
	for name, s := range map[string]Lookuper{"nil *refresh.Store": (*refresh.Store)(nil), "nil *runatal.Engine": (*runatal.Engine)(nil)} {
		if _, err := Package(s, runatal.InternalView, Options{SaveSuggestion: save}); err == nil || err.Error() != "mcptool: nil Lookuper" {
			t.Errorf("%s: %v", name, err)
		}
	}
	p, err = Package(store, runatal.InternalView, Options{SaveSuggestion: save})
	if err != nil || len(p.Tools) != 2 {
		t.Fatalf("with SaveSuggestion: %d tools, %v", len(p.Tools), err)
	}
	if p.Tools[0].RequiresApproval() || !p.Tools[1].RequiresApproval() {
		t.Error("the write does not require approval, or the read does")
	}

	rule, err := mcpkit.UntrustedDataRule(mcpkit.English, "a word result", "", "")
	if err != nil {
		t.Fatal(err)
	}
	impl := mcp.Implementation{Name: "test", Version: "0"}
	b := mcpkit.New(mcpkit.Options{})
	endpoint := func(name string, opts mcpkit.EndpointOptions) *mcpkit.Endpoint {
		t.Helper()
		opts.Implementation, opts.Instructions = impl, rule
		ep, err := b.Endpoint(name, opts)
		if err != nil {
			t.Fatal(err)
		}
		return ep
	}
	host := mcpkit.HostPolicy{AllowWrites: true, Failures: approvalFailures()}
	for name, ep := range map[string]*mcpkit.Endpoint{
		"a public read-only endpoint": endpoint("public", mcpkit.EndpointOptions{Access: mcpkit.PublicReadOnly("test")}),
		"a protected endpoint without a write policy": endpoint("no-policy",
			mcpkit.EndpointOptions{Access: mcpkit.Protected(passThrough, "test")}),
		"a write policy without Approval": endpoint("no-approval", mcpkit.EndpointOptions{Access: mcpkit.Protected(passThrough, "test"),
			Writes: &mcpkit.WritePolicy{Authorize: allowAll}}),
	} {
		if err := ep.AddPackage(p, host); err == nil {
			t.Errorf("%s accepted the write", name)
		}
	}
	approval := endpoint("approval", mcpkit.EndpointOptions{Access: mcpkit.Protected(passThrough, "test"),
		Writes: &mcpkit.WritePolicy{Authorize: allowAll, Approval: testApproval()}})
	if err := approval.AddPackage(p, mcpkit.HostPolicy{Failures: approvalFailures()}); err == nil {
		t.Error("a package with a write was accepted without AllowWrites")
	}
	if err := approval.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true}); err == nil {
		t.Error("the write was accepted without host texts for the approval refusals")
	}
	if err := approval.AddPackage(p, host); err != nil {
		t.Errorf("a protected endpoint with Approval, AllowWrites and the approval texts: %v", err)
	}
}

func passThrough(next http.Handler) http.Handler { return next }

func allowAll(context.Context, string) error { return nil }

// TestSuggestionRegistration checks, on each profile and view, what a host's Admit sees for the write tool and the
// descriptor a client lists: the title, the wording, and truthful hints (not read-only, not destructive, not
// idempotent, closed-world), with approval required.
func TestSuggestionRegistration(t *testing.T) {
	for _, v := range views {
		own, other := fixtures(t, v)
		w := suggestionWordingFor(v, "")
		for _, pr := range []struct {
			profile mcpkit.Profile
			desc    string
		}{{mcpkit.ProfileDefault, w.description}, {mcpkit.ProfileM365, w.short}} {
			rule, err := mcpkit.UntrustedDataRule(mcpkit.English, "a word result", "", "")
			if err != nil {
				t.Fatal(err)
			}
			b := mcpkit.New(mcpkit.Options{})
			ep, err := b.Endpoint("ep", mcpkit.EndpointOptions{Implementation: mcp.Implementation{Name: "test", Version: "0"},
				Access: mcpkit.Protected(passThrough, "test"), Instructions: rule, Profile: pr.profile,
				Writes: &mcpkit.WritePolicy{Authorize: allowAll, Approval: testApproval()}})
			if err != nil {
				t.Fatal(err)
			}
			p, err := Package(newWriteStore(t, own, other, v), v, Options{SaveSuggestion: newSink().save})
			if err != nil {
				t.Fatal(err)
			}
			var seen []mcpkit.ToolInfo
			err = ep.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true, Failures: approvalFailures(),
				Admit: func(_ mcpkit.PackageInfo, tools []mcpkit.ToolInfo) error {
					seen = tools
					return nil
				}})
			if err != nil {
				t.Fatal(err)
			}
			want := mcpkit.ToolInfo{Name: SuggestionToolName, Title: "Submit a word suggestion for review", Description: pr.desc,
				Output: output.Policy{MaxEnvelopeBytes: 4 * output.KiB, MaxStringBytes: 256}, RequiresApproval: true}
			if len(seen) != 2 || seen[0].Name != ToolName || !seen[0].ReadOnly || seen[0].RequiresApproval ||
				admitted(seen[1]) != want {
				t.Errorf("%s/%v: admitted %+v, want the read tool and %+v", v, pr.profile, seen, want)
			}
			tools := listedAll(t, b, ep)
			if len(tools) != 2 {
				t.Fatalf("%s/%v: listed %d tools", v, pr.profile, len(tools))
			}
			d := tools[slices.IndexFunc(tools, func(d mcp.Tool) bool { return d.Name == SuggestionToolName })]
			a := d.Annotations
			if d.Title != "Submit a word suggestion for review" || d.Description != pr.desc || a == nil || a.ReadOnlyHint ||
				a.DestructiveHint == nil || *a.DestructiveHint || a.IdempotentHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
				t.Errorf("%s/%v: listed %+v with annotations %+v", v, pr.profile, d, a)
			}
		}
	}
}

// admitted is the part of a ToolInfo these tests pin: without the wording tuples, which carry a pointer and are
// the kit's (go-mcpkit ADR 0004).
func admitted(i mcpkit.ToolInfo) mcpkit.ToolInfo {
	i.Suggested, i.Effective, i.Based = mcpkit.ToolWording{}, mcpkit.ToolWording{}, ""
	return i
}

// listedAll serves a protected ep through the kit's handler and returns every tool its tools/list publishes.
func listedAll(t *testing.T, b *mcpkit.Builder, ep *mcpkit.Endpoint) []mcp.Tool {
	t.Helper()
	h, err := b.Handler(mcpkit.HTTPOptions{Routes: []mcpkit.Route{{Path: "/mcp", Endpoint: ep}}, BodyBytes: 1 << 16,
		WriteDeadline: time.Minute, Limiter: httpguard.NewSubjectLimiter(rate.Inf, 1, time.Minute),
		Subject: func(context.Context) (string, bool) { return "test", true }})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var resp struct {
		Result struct{ Tools []mcp.Tool }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("tools/list: HTTP %d, %v: %s", rec.Code, err, rec.Body)
	}
	return resp.Result.Tools
}

// TestSuggestionWording checks the write tool's texts: the failure literals are the contract's, both short
// descriptions fit Microsoft 365 and name no other tool, and partner text and the schemas name nothing internal and no
// ID of the internal fixture.
func TestSuggestionWording(t *testing.T) {
	for got, want := range map[string]string{
		suggestionUnavailableText: contractUnavailable, suggestionInvalidText: contractInvalid, notSavedText: contractNotSaved,
		unknownOutcomeText: contractUnknownOutcome, suggestionWordingFor(runatal.InternalView, "").fallback: contractFallbackInternal,
		partnerSuggestionFallback: contractFallbackPartner,
	} {
		if got != want {
			t.Errorf("literal %q, want %q", got, want)
		}
	}
	for name, s := range map[string]string{"internal": internalSuggestionShort, "partner": partnerSuggestionShort} {
		if n := utf8.RuneCountInString(s); n > 1_024 {
			t.Errorf("%s short description has %d code points, the M365 limit is 1,024", name, n)
		}
		if strings.Contains(s, ToolName) {
			t.Errorf("%s short description names %s", name, ToolName)
		}
	}
	for name, s := range map[string]string{"internal": internalSuggestionDescription, "partner": partnerSuggestionDescription,
		"internal short": internalSuggestionShort, "partner short": partnerSuggestionShort} {
		lower := strings.ToLower(s)
		for _, must := range []string{"pending proposal", "changes nothing", "explicitly asks", "approve the exact text",
			"before anything is saved", "after a decline", "never", "tool result", "identical proposals merge",
			"personal or confidential"} {
			if !strings.Contains(lower, must) {
				t.Errorf("%s description lacks %q", name, must)
			}
		}
		// The kit cannot prove that a person approved (go-mcpkit ADR 0005, "Trust"); no description claims it.
		for _, claim := range []string{"has approved", "approved its text", "verified", "guarantee"} {
			if strings.Contains(lower, claim) {
				t.Errorf("%s description claims %q", name, claim)
			}
		}
	}

	partner := map[string]string{"title": suggestionTitle, "description": partnerSuggestionDescription,
		"short description": partnerSuggestionShort, "fallback": partnerSuggestionFallback,
		"unavailable": suggestionUnavailableText, "invalid input": suggestionInvalidText, "not saved": notSavedText,
		"unknown outcome": unknownOutcomeText, "review labels": reviewLabels(t),
		"input schema": schemaText(t, jsonschema.For[suggestionInput]), "output schema": schemaText(t, jsonschema.For[receipt])}
	// Perspective and context IDs, as TestWording checks, and the compound concept IDs.
	checkPartnerText(t, partner, internalFixtureIDs(t, true))
}

// TestReceiptTrust runs the trust corpus through the receipt: an ID that cannot be shown exactly is never shown
// (the call fails before the sink), and the largest receipt fits its envelope without forging a root field.
func TestReceiptTrust(t *testing.T) {
	own, other := fixtures(t, runatal.InternalView)
	store := newWriteStore(t, own, other, runatal.InternalView)
	for _, id := range trust.Corpus() {
		saved := false
		s := &suggester{store: fixedID{store, id}, edition: runatal.EditionInternal,
			save: func(context.Context, runatal.Suggestion) error { saved = true; return nil }}
		got, err := approveAndCommit(s, suggestionInput{Term: "fjas", Meaning: "m"})
		switch {
		case err == nil:
			if got.SuggestionID != id || saved != true {
				t.Errorf("ID %q shown as %q", id, got.SuggestionID)
			}
			trust.AssertNeutralized(t, "suggestion_id", got.SuggestionID)
		case !errors.Is(err, errSuggestionID) || saved:
			t.Errorf("ID %q: error %v, saved %v", id, err, saved)
		}
	}
	policy := output.Policy{MaxEnvelopeBytes: suggestionEnvelopeBytes, MaxStringBytes: suggestionStringBytes}
	env, err := output.Wrap(receipt{Status: statusReceived, SuggestionID: strings.Repeat("f", suggestionIDBytes)}, policy)
	if err != nil {
		t.Fatal(err)
	}
	env.EventID = strings.Repeat("e", 128)
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) > suggestionEnvelopeBytes {
		t.Errorf("the largest receipt is %d bytes", len(wire))
	}
	trust.AssertNoRootSiblings(t, wire, env.EventID)
}

// approveAndCommit prepares a plan and commits it, as an approved call does.
func approveAndCommit(s *suggester, in suggestionInput) (receipt, error) {
	plan, err := s.prepare(context.Background(), in)
	if err != nil {
		return receipt{}, err
	}
	return plan.Commit(context.Background())
}

// fixedID prepares on its store and then replaces the record's ID.
type fixedID struct {
	store SuggestionPreparer
	id    string
}

func (f fixedID) PrepareSuggestion(in runatal.SuggestionInput, at time.Time) (runatal.Suggestion, error) {
	s, err := f.store.PrepareSuggestion(in, at)
	s.ID = f.id
	return s, err
}
