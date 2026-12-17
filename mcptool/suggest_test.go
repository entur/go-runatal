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

// The fallback with Options.StageSuggestion (doc/contract.adoc, "Approval in a host page").
const (
	contractStagingFallbackInternal = "No approval link could be given. Nothing is submitted until the user approves the exact text in " +
		"the browser. Retry only if the user asks. If this continues, contact the team that runs this service."
	contractStagingFallbackPartner = "No approval link could be given. Nothing is submitted until the user approves the exact text in " +
		"the browser. Retry only if the user asks. If this continues, tell your contact at Entur."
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

// writeStore serves lookups and suggestions from a real engine, except for a few terms that stand for a host's store
// outcome in TestSuggestionTool: "nede" asks a refresh store that has no snapshot yet, "annensteds" prepares on the
// other edition's engine, "ugyldig" and "tomrom" return records no review text can render (a meaning that is not
// valid UTF-8, an empty context), and "utenterm" and "utentekst" return records without a required field (no term;
// neither meaning nor example), with the ID recomputed so that only the missing field is wrong.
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
	}
	rec, err := s.e.PrepareSuggestion(in, at)
	switch in.Term {
	case "ugyldig":
		rec.Meaning = "a\xffb"
	case "tomrom":
		rec.Contexts = []string{""}
	case "utenterm":
		rec.Term = ""
		rec.ID = idOf(rec)
	case "utentekst":
		rec.Meaning, rec.Example = "", ""
		rec.ID = idOf(rec)
	}
	return rec, err
}

// idOf is the proposal-v1 ID of rec's canonical encoding.
func idOf(rec runatal.Suggestion) string {
	sum := sha256.Sum256(rec.Canonical())
	return "ws1_" + hex.EncodeToString(sum[:16])
}

func newWriteStore(t testing.TB, own, other *runatal.Engine, v runatal.View) writeStore {
	t.Helper()
	return writeStore{e: own, other: other, empty: emptyStore(t, v)}
}

// emptyStore is a refresh store that has no snapshot yet: it answers ErrUnavailable.
func emptyStore(t testing.TB, v runatal.View) *refresh.Store {
	t.Helper()
	empty, err := refresh.NewStore(neverSource{}, refresh.Config{View: v})
	if err != nil {
		t.Fatal(err)
	}
	return empty
}

// neverSource is a refresh source that is never asked: the store is never run.
type neverSource struct{}

func (neverSource) Fetch(context.Context, refresh.Current) (refresh.Download, error) {
	return refresh.Download{}, errors.New("not used")
}

// sink is a fake host sink that records every call. "avvist" stands for a refused attempt and "tapt" for an unknown
// outcome.
type sink struct {
	mu    sync.Mutex
	calls []runatal.Suggestion
}

func (k *sink) save(_ context.Context, s runatal.Suggestion) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, s)
	switch s.Term {
	case "avvist":
		return fmt.Errorf("quota for %s: %w", s.Meaning, ErrSuggestionNotSaved)
	case "tapt":
		return errors.New("commit timed out: " + s.Meaning)
	}
	return nil
}

// review is the review text of a proposal, written out by hand from doc/contract.adoc, "Review text": the queue line,
// then each field's label line and its indented lines, or "(not given)" on the label line.
func review(e runatal.Edition, lines ...string) string {
	return strings.Join(append([]string{"Review queue: " + string(e)}, lines...), "\n")
}

// TestSuggestionTool serves the package with go-mcpkit's approval runner, which drives both rounds and probes legacy,
// declined, tampered and crossed answers. It pins the review text of each challenge, the literal of each failure, and
// that the sink receives exactly the prepared record of an approved proposal and nothing else. That nothing is written
// before approval is prepare's part (TestPrepareClassifiesErrors) and the kit's.
func TestSuggestionTool(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			own, other := fixtures(t, v)
			ed := own.Metadata().Edition
			k := &sink{} // shared by every package the runner builds
			makePackage := func(tb testing.TB) mcpkit.Package {
				p, err := Package(newWriteStore(tb, own, other, v), v, Options{SaveSuggestion: k.save})
				if err != nil {
					tb.Fatal(err)
				}
				return p
			}
			// committed holds the inputs whose records may reach the sink, by ID.
			committed := map[string]runatal.SuggestionInput{}
			prepared := func(in runatal.SuggestionInput) runatal.Suggestion {
				rec, err := own.PrepareSuggestion(in, time.Time{})
				if err != nil {
					t.Fatal(err)
				}
				committed[rec.ID] = in
				return rec
			}
			submitted := []string{"Fjasebillett", "fjas", "rutemønster", "Toget går", "Linja kjører", own.Metadata().SHA256}
			received := func(in runatal.SuggestionInput) func(testing.TB, *mcp.CallToolResult) {
				want := prepared(in).ID
				return func(t testing.TB, res *mcp.CallToolResult) {
					t.Helper()
					id, got := payloadOf[receipt](t, res)
					if id != packagetest.EventID || got != (receipt{Status: "received", SuggestionID: want}) {
						t.Errorf("receipt %q %+v, want the ID %s", id, got, want)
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
			approved := func(args map[string]any, in runatal.SuggestionInput, review string) packagetest.ApprovedCase {
				return packagetest.ApprovedCase{
					Case:           packagetest.Case{Tool: SuggestionToolName, Arguments: args, Check: received(in)},
					WantReviewBody: review}
			}
			// Characters that could hide or reorder text are shown as escapes, but the sink receives them unchanged.
			escaped := runatal.SuggestionInput{Term: "Fjas\u00adbillett",
				Meaning: "Første linje  \n\n\tInnrykk\u00a0her \u202eevil\u202c og \u200bnull\nC:\\sti",
				Example: "Toget\u0085går\u2028nå \U000e0041\u2764\ufe0f"}
			fallback := contractFallback(v)
			fails := func(args map[string]any, literal string) packagetest.ApprovedCase {
				return packagetest.ApprovedCase{Case: packagetest.Case{Tool: SuggestionToolName, Arguments: args, WantError: true,
					Check: failsWith(literal)}}
			}
			// sinkFails is a call refused by the sink, after approval.
			sinkFails := func(term, literal string) packagetest.ApprovedCase {
				prepared(runatal.SuggestionInput{Term: term, Meaning: "m"})
				c := fails(map[string]any{"term": term, "meaning": "m"}, literal)
				c.WantReviewBody = review(ed, "Term:", "  "+term, "Meaning:", "  m", "Example: (not given)", "Concept ID: (not given)",
					"Contexts: (not given)")
				return c
			}
			cases := []packagetest.ApprovedCase{
				{Case: packagetest.Case{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}}}},
				// Hand-derived from the fixtures: both hold "rute" (concept line) and "spor" (concept quay).
				approved(map[string]any{"term": "Fjasebillett", "meaning": "En billett for fjas."},
					runatal.SuggestionInput{Term: "Fjasebillett", Meaning: "En billett for fjas."},
					review(ed, "Term:", "  Fjasebillett", "Meaning:", "  En billett for fjas.", "Example: (not given)",
						"Concept ID: (not given)", "Contexts: (not given)")),
				approved(map[string]any{"term": "rute", "meaning": "Et rutemønster.", "contexts": []string{"mode-rail", "mode-rail"}},
					runatal.SuggestionInput{Term: "rute", Meaning: "Et rutemønster.", Contexts: []string{"mode-rail", "mode-rail"}},
					review(ed, "Term:", "  rute", "Meaning:", "  Et rutemønster.", "Example: (not given)", "Concept ID: (not given)",
						"Contexts:", "  mode-rail")),
				approved(map[string]any{"term": "spor", "example": "Toget går fra spor 3.", "concept_id": "quay"},
					runatal.SuggestionInput{Term: "spor", Example: "Toget går fra spor 3.", ConceptID: "quay"},
					review(ed, "Term:", "  spor", "Meaning: (not given)", "Example:", "  Toget går fra spor 3.", "Concept ID:", "  quay",
						"Contexts: (not given)")),
				approved(map[string]any{"term": escaped.Term, "meaning": escaped.Meaning, "example": escaped.Example}, escaped,
					review(ed, "Term:", `  Fjas\u{00AD}billett`, "Meaning:", `  Første linje \u{0020}`, "",
						`  \u{0009}Innrykk\u{00A0}her \u{202E}evil\u{202C} og \u{200B}null`, `  C:\\sti`, "Example:",
						`  Toget\u{0085}går\u{2028}nå \u{E0041}❤\u{FE0F}`, "Concept ID: (not given)", "Contexts: (not given)")),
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
				// The host's store, before any challenge.
				fails(map[string]any{"term": "nede", "meaning": "m"}, contractUnavailable),
				fails(map[string]any{"term": "annensteds", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "ugyldig", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "tomrom", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "utenterm", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "utentekst", "meaning": "m"}, fallback),
				// The sink, after approval.
				sinkFails("avvist", contractNotSaved),
				sinkFails("tapt", contractUnknownOutcome),
			}
			packagetest.CheckApprovedWrites(t, makePackage, cases)

			saved := map[string]bool{}
			for _, got := range k.calls {
				in, ok := committed[got.ID]
				if !ok {
					t.Errorf("the sink received a record of no approved proposal: %+v", got)
					continue
				}
				saved[got.ID] = true
				if want, err := own.PrepareSuggestion(in, got.At); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("the sink received\n%+v\nwant the prepared record\n%+v (%v)", got, want, err)
				}
			}
			if len(saved) != len(committed) {
				t.Errorf("the sink received %d of the %d approved proposals", len(saved), len(committed))
			}
		})
	}
}

// TestPrepareClassifiesErrors calls prepare and the plan's Commit directly: they return bare sentinels only, so no
// error class the store or the sink wrapped can reach failure selection. prepare never calls the sink: the sink runs
// only in Commit, which the kit enters only after approval.
func TestPrepareClassifiesErrors(t *testing.T) {
	own, other := fixtures(t, runatal.InternalView)
	for _, tc := range []struct {
		name    string
		store   SuggestionPreparer
		sinkErr error
		prepErr error // from prepare; nil means a plan whose Commit runs the sink once
		want    error // from Commit
	}{
		{"received", own, nil, nil, nil},
		{"not saved", own, fmt.Errorf("quota: %w", ErrSuggestionNotSaved), nil, ErrSuggestionNotSaved},
		{"unknown outcome", own, errors.New("timeout"), nil, errSaveUnknown},
		{"sink wraps other classes", own, fmt.Errorf("%w %w %w %w", runatal.ErrInvalidInput, runatal.ErrUnavailable,
			output.ErrUpstreamFailure, mcpkit.ErrApprovalDeclined), nil, errSaveUnknown},
		{"unavailable", emptyStore(t, runatal.InternalView), nil, runatal.ErrUnavailable, nil},
		{"wrong edition", other, nil, errWrongEdition, nil},
		{"store error", classed{fmt.Errorf("store detail: %w", output.ErrPermissionDenied)}, nil, errPrepareFailed, nil},
		{"invalid input with another class", classed{fmt.Errorf("%w %w", runatal.ErrInvalidInput, output.ErrPermissionDenied)},
			nil, runatal.ErrInvalidInput, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := 0
			s := &suggester{store: tc.store, edition: runatal.EditionInternal, save: func(context.Context, runatal.Suggestion) error {
				saved++
				return tc.sinkErr
			}}
			plan, err := s.prepare(context.Background(), suggestionInput{Term: "fjas", Meaning: "m"})
			if err != tc.prepErr || saved != 0 {
				t.Fatalf("prepare: error %v, want exactly %v; the sink ran %d times", err, tc.prepErr, saved)
			}
			if err != nil {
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
}

// TestPrepareDeterministic prepares the same proposal twice, at different times: the approval binds Domain,
// Canonical and Text, so they must be identical. Canonical is the committed record's, and Text renders the canonical
// proposal, not the raw input.
func TestPrepareDeterministic(t *testing.T) {
	own, _ := fixtures(t, runatal.PartnerView)
	var saved runatal.Suggestion
	s := &suggester{store: own, edition: runatal.EditionPartner,
		save: func(_ context.Context, r runatal.Suggestion) error { saved = r; return nil }}
	in := suggestionInput{Term: " Fjasebillett ", Meaning: "En billett\r\n\r\nfor fjas", Contexts: []string{"mode-water", "mode-rail"}}
	first, err := s.prepare(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	second, err := s.prepare(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if first.Domain != "runatal/proposal-v1/partner" || second.Domain != first.Domain ||
		!bytes.Equal(first.Canonical, second.Canonical) || first.Text != second.Text {
		t.Errorf("two plans differ:\n%+v\n%+v", first, second)
	}
	want := review(runatal.EditionPartner, "Term:", "  Fjasebillett", "Meaning:", "  En billett", "", "  for fjas",
		"Example: (not given)", "Concept ID: (not given)", "Contexts:", "  mode-rail", "  mode-water")
	if first.Text != want {
		t.Errorf("review text\n%s\nwant\n%s", first.Text, want)
	}
	if _, err := second.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(second.Canonical, saved.Canonical()) {
		t.Errorf("Canonical is not the committed record's")
	}
	if text, err := ReviewText(saved); err != nil || text != first.Text {
		t.Errorf("ReviewText of the committed record is %q (%v), want the approved text", text, err)
	}
}

// classed is a preparer that always fails with err.
type classed struct{ err error }

func (c classed) PrepareSuggestion(runatal.SuggestionInput, time.Time) (runatal.Suggestion, error) {
	return runatal.Suggestion{}, c.err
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

// TestSuggestionPackage checks when Package declares the write.
func TestSuggestionPackage(t *testing.T) {
	own, _ := fixtures(t, runatal.InternalView)
	save := (&sink{}).save

	p, err := Package(own, runatal.InternalView, Options{})
	if err != nil || len(p.Tools) != 1 {
		t.Fatalf("without SaveSuggestion: %d tools, %v", len(p.Tools), err)
	}
	packagetest.Check(t, p, []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}}}})

	if _, err := Package(fake{meta: meta(runatal.EditionInternal)}, runatal.InternalView, Options{SaveSuggestion: save}); err == nil ||
		!strings.Contains(err.Error(), "SuggestionPreparer") {
		t.Errorf("a store without PrepareSuggestion: %v", err)
	}
	for name, s := range map[string]Lookuper{"nil *refresh.Store": (*refresh.Store)(nil), "nil *runatal.Engine": (*runatal.Engine)(nil)} {
		if _, err := Package(s, runatal.InternalView, Options{SaveSuggestion: save}); err == nil || err.Error() != "mcptool: nil Lookuper" {
			t.Errorf("%s: %v", name, err)
		}
	}
	p, err = Package(own, runatal.InternalView, Options{SaveSuggestion: save})
	if err != nil || len(p.Tools) != 2 {
		t.Fatalf("with SaveSuggestion: %d tools, %v", len(p.Tools), err)
	}
	if _, err := Package(own, runatal.InternalView, Options{SaveSuggestion: save, StageSuggestion: (&stager{}).stage}); err == nil {
		t.Error("SaveSuggestion and StageSuggestion together: no error")
	}
}

func passThrough(next http.Handler) http.Handler { return next }

func allowAll(context.Context, string) error { return nil }

// TestSuggestionRegistration checks, on each profile and view, what a host's Admit sees for the write tool and the
// descriptor a client lists: the title, the wording, and truthful hints (not read-only, not destructive, not
// idempotent, closed-world), with approval required.
func TestSuggestionRegistration(t *testing.T) {
	for _, v := range views {
		own, _ := fixtures(t, v)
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
			p, err := Package(own, v, Options{SaveSuggestion: (&sink{}).save})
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
	for name, s := range map[string]string{"internal": internalSuggestionShort, "partner": partnerSuggestionShort,
		"internal staging": internalStagingShort, "partner staging": partnerStagingShort} {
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
	}
	for name, s := range map[string]string{"internal": internalSuggestionDescription, "partner": partnerSuggestionDescription,
		"internal short": internalSuggestionShort, "partner short": partnerSuggestionShort,
		"internal staging": internalStagingDescription, "partner staging": partnerStagingDescription,
		"internal staging short": internalStagingShort, "partner staging short": partnerStagingShort} {
		for _, must := range []string{"not a free combination of known words", "For a new abbreviation, give the concept_id",
			"write the full form in meaning", "For an example only, give the concept_id and leave meaning empty"} {
			if !strings.Contains(s, must) {
				t.Errorf("%s description lacks %q", name, must)
			}
		}
	}

	partner := map[string]string{"title": suggestionTitle, "description": partnerSuggestionDescription,
		"short description": partnerSuggestionShort, "fallback": partnerSuggestionFallback,
		"unavailable": suggestionUnavailableText, "invalid input": suggestionInvalidText, "not saved": notSavedText,
		"unknown outcome": unknownOutcomeText, "review labels": reviewLabels(t),
		"staging description": partnerStagingDescription, "staging short description": partnerStagingShort,
		"staging fallback": partnerStagingFallback, "staging output schema": schemaText(t, jsonschema.For[approval]),
		"input schema": schemaText(t, jsonschema.For[suggestionInput]), "output schema": schemaText(t, jsonschema.For[receipt])}
	// Perspective and context IDs, as TestWording checks, and the compound concept IDs.
	checkPartnerText(t, partner, internalFixtureIDs(t, true))
}

// TestReceiptTrust runs the trust corpus through the receipt: an ID that cannot be shown exactly is never shown
// (the call fails before the sink), and the largest receipt fits its envelope without forging a root field.
func TestReceiptTrust(t *testing.T) {
	own, _ := fixtures(t, runatal.InternalView)
	for _, id := range trust.Corpus() {
		saved := false
		s := &suggester{store: fixedID{own, id}, edition: runatal.EditionInternal,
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

// stager is a fake host draft store that records every record. "feil" stands for a staging error that wraps a class
// the package also summarises; any other term is staged.
type stager struct {
	mu    sync.Mutex
	calls []runatal.Suggestion
}

func (g *stager) stage(_ context.Context, s runatal.Suggestion) (string, time.Time, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, s)
	if s.Term == "feil" {
		return "", time.Time{}, fmt.Errorf("draft store for %s: %w", s.Meaning, runatal.ErrUnavailable)
	}
	return "https://approve.example/d/abc?x=1&y=2", time.Date(2099, 12, 3, 14, 15, 0, 0, time.FixedZone("CET", 3600)), nil
}

// TestStagingTool serves the package with StageSuggestion through go-mcpkit's write runner, on both profiles: a staged
// proposal answers exactly the host's link and expiry, the draft store receives exactly the prepared record, and each
// failure is the contract's literal, a staging error included.
func TestStagingTool(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			own, other := fixtures(t, v)
			g := &stager{} // shared by every package the runner builds
			makePackage := func(tb testing.TB) mcpkit.Package {
				p, err := Package(newWriteStore(tb, own, other, v), v, Options{StageSuggestion: g.stage})
				if err != nil {
					tb.Fatal(err)
				}
				return p
			}
			staged := func(t testing.TB, res *mcp.CallToolResult) {
				t.Helper()
				id, got := payloadOf[approval](t, res)
				want := approval{Status: "approval_required", ApprovalURL: "https://approve.example/d/abc?x=1&y=2",
					ExpiresAt: "2099-12-03T14:15:00+01:00"}
				if id != packagetest.EventID || got != want {
					t.Errorf("result %q %+v, want %+v", id, got, want)
				}
				if raw, err := json.Marshal(res); err != nil || strings.Contains(string(raw), "fjas") {
					t.Errorf("the result echoes the proposal (%v): %s", err, raw)
				}
			}
			fails := func(args map[string]any, literal string) packagetest.Case {
				return packagetest.Case{Tool: SuggestionToolName, Arguments: args, WantError: true, Check: failsWith(literal)}
			}
			fallback := map[runatal.View]string{runatal.InternalView: contractStagingFallbackInternal,
				runatal.PartnerView: contractStagingFallbackPartner}[v]
			packagetest.CheckWrites(t, makePackage, []packagetest.Case{
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}}},
				{Tool: SuggestionToolName, Arguments: map[string]any{"term": "Fjasebillett", "meaning": "En billett for fjas."}, Check: staged},
				fails(map[string]any{"term": "fjas"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "kind": "term"}, contractInvalid),
				fails(map[string]any{"term": "nede", "meaning": "m"}, contractUnavailable),
				fails(map[string]any{"term": "annensteds", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "tomrom", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "utentekst", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "feil", "meaning": "m"}, fallback),
			})

			inputs := map[string]runatal.SuggestionInput{"Fjasebillett": {Term: "Fjasebillett", Meaning: "En billett for fjas."},
				"feil": {Term: "feil", Meaning: "m"}}
			for _, got := range g.calls {
				want, err := own.PrepareSuggestion(inputs[got.Term], got.At)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("the draft store received\n%+v\nwant the prepared record\n%+v (%v)", got, want, err)
				}
			}
			if !slices.ContainsFunc(g.calls, func(s runatal.Suggestion) bool { return s.Term == "Fjasebillett" }) {
				t.Error("the draft store received no staged proposal")
			}
		})
	}
}

// TestStagingLink calls the handler with the links and expiries a host may return: only an absolute https URL with a
// hostname and no white space, of at most 512 bytes that go-mcpkit's opaque rule leaves unchanged, with a future expiry
// that RFC 3339 can encode, is shown; anything else fails with the fallback text. A staging error keeps its class for a
// host summary and selects no package text.
func TestStagingLink(t *testing.T) {
	own, _ := fixtures(t, runatal.InternalView)
	const base = "https://approve.example/"
	future := time.Date(2099, 12, 3, 14, 15, 0, 0, time.FixedZone("CET", 3600))
	stage := func(link string, expires time.Time, err error) *suggester {
		return &suggester{store: own, edition: runatal.EditionInternal,
			stage: func(context.Context, runatal.Suggestion) (string, time.Time, error) { return link, expires, err }}
	}
	for link, ok := range map[string]bool{
		base + strings.Repeat("a", 512-len(base)): true,
		base + strings.Repeat("a", 513-len(base)): false,
		"http://approve.example/d":                false,
		"/d/abc":                                  false,
		"https:///d":                              false,
		"https:approve.example":                   false,
		base + "d\u202egpj.exe":                   false,
		"https://:443/d":                          false,
		base + "d e":                              false,
		base + "d\u00a0e":                         false,
		"":                                        false,
	} {
		got, err := stage(link, future, nil).handle(t.Context(), nil, suggestionInput{Term: "fjas", Meaning: "m"})
		if ok && (err != nil || got.ApprovalURL != link) || !ok && err != errStaging {
			t.Errorf("link %q: result %+v, error %v", link, got, err)
		}
	}
	for _, expires := range []time.Time{{}, time.Now().Add(-time.Minute), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)} {
		if got, err := stage(base+"d", expires, nil).handle(t.Context(), nil, suggestionInput{Term: "fjas", Meaning: "m"}); err != errStaging {
			t.Errorf("expiry %v: result %+v, error %v", expires, got, err)
		}
	}
	host := errors.New("host refusal")
	_, err := stage("", future, fmt.Errorf("%w %w", host, runatal.ErrInvalidInput)).handle(t.Context(), nil,
		suggestionInput{Term: "fjas", Meaning: "m"})
	if !errors.Is(err, errStaging) || !errors.Is(err, host) {
		t.Errorf("staging error %v, want errStaging and the host's class", err)
	}
}
