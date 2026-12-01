package mcptool

import (
	"context"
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

func TestSuggestionTool(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			own, other := fixtures(t, v)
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
			cases := []packagetest.Case{{Tool: ToolName, Arguments: map[string]any{"term": "rute"}}}
			for _, a := range acceptedCases() {
				cases = append(cases, packagetest.Case{Tool: SuggestionToolName, Arguments: a.args, Check: receivedAs(a.in)})
			}
			fallback := contractFallback(v)
			fails := func(args map[string]any, literal string) packagetest.Case {
				return packagetest.Case{Tool: SuggestionToolName, Arguments: args, WantError: true, Check: failsWith(literal)}
			}
			cases = append(cases,
				// A duplicate: the sink returns nil again and the receipt has the same ID.
				packagetest.Case{Tool: SuggestionToolName, Arguments: acceptedCases()[0].args, Check: receivedAs(acceptedCases()[0].in)},
				fails(map[string]any{"term": "fjas", "meaning": " \n", "example": "\t"}, contractInvalid),
				fails(map[string]any{"term": "fjas"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "contexts": []string{"mode-space"}}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "concept_id": "no-such-concept"}, contractInvalid),
				fails(map[string]any{"term": "fjas", "meaning": "m", "kind": "term"}, contractInvalid),
				fails(map[string]any{"meaning": "m"}, contractInvalid),
				fails(map[string]any{"term": 5, "meaning": "m"}, contractInvalid),
				fails(map[string]any{"term": "nede", "meaning": "m"}, contractUnavailable),
				fails(map[string]any{"term": "avvist", "meaning": "m"}, contractNotSaved),
				fails(map[string]any{"term": "tapt", "meaning": "m"}, contractUnknownOutcome),
				fails(map[string]any{"term": "forkledd", "meaning": "m"}, contractUnknownOutcome),
				fails(map[string]any{"term": "panikk", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "annensteds", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "rar", "meaning": "m"}, fallback),
				fails(map[string]any{"term": "giftig", "meaning": "m"}, fallback),
			)
			packagetest.CheckWrites(t, makePackage, cases)

			if len(sinks) != 2 {
				t.Fatalf("%d packages built, want one per profile", len(sinks))
			}
			for i, k := range sinks {
				var terms []string
				for _, c := range k.calls {
					terms = append(terms, c.Term)
				}
				want := []string{"Fjasebillett", "rute", "spor", "spor", "Fjasebillett", "avvist", "tapt", "forkledd", "panikk"}
				if !slices.Equal(terms, want) {
					t.Errorf("sink %d was called for %q, want %q", i, terms, want)
				}
				if len(k.saved) != len(acceptedCases()) {
					t.Errorf("sink %d keeps %d records, want %d", i, len(k.saved), len(acceptedCases()))
				}
				for j, a := range acceptedCases() {
					got := k.calls[j]
					want, err := own.PrepareSuggestion(a.in, got.At)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("sink %d received\n%+v\nwant the prepared record\n%+v", i, got, want)
					}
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

// TestSubmitClassifiesErrors calls the handler directly: it returns bare sentinels only, so no error class the
// store or the sink wrapped can reach failure selection, and the sink is never called after a store failure.
func TestSubmitClassifiesErrors(t *testing.T) {
	own, other := fixtures(t, runatal.InternalView)
	store := newWriteStore(t, own, other, runatal.InternalView)
	for _, tc := range []struct {
		name    string
		term    string
		sinkErr error
		want    error
		saves   bool
	}{
		{"received", "fjas", nil, nil, true},
		{"not saved", "fjas", fmt.Errorf("quota: %w", ErrSuggestionNotSaved), ErrSuggestionNotSaved, true},
		{"unknown outcome", "fjas", errors.New("timeout"), errSaveUnknown, true},
		{"sink wraps other classes", "fjas", fmt.Errorf("%w %w %w", runatal.ErrInvalidInput, runatal.ErrUnavailable,
			output.ErrUpstreamFailure), errSaveUnknown, true},
		{"unavailable", "nede", nil, runatal.ErrUnavailable, false},
		{"wrong edition", "annensteds", nil, errWrongEdition, false},
		{"store error", "rar", nil, errPrepareFailed, false},
		{"poisoned ID", "giftig", nil, errSuggestionID, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := 0
			s := &suggester{store: store, edition: runatal.EditionInternal, save: func(context.Context, runatal.Suggestion) error {
				saved++
				return tc.sinkErr
			}}
			got, err := s.submit(context.Background(), nil, suggestionInput{Term: tc.term, Meaning: "m"})
			if err != tc.want {
				t.Fatalf("error %v, want exactly %v", err, tc.want)
			}
			if (saved == 1) != tc.saves || saved > 1 {
				t.Fatalf("the sink ran %d times", saved)
			}
			if err != nil && got != (receipt{}) || err == nil && got.Status != "received" {
				t.Fatalf("receipt %+v with error %v", got, err)
			}
		})
	}
	// A store error that wraps ErrInvalidInput together with another class comes out as ErrInvalidInput alone.
	s := &suggester{store: classed{fmt.Errorf("%w %w", runatal.ErrInvalidInput, output.ErrPermissionDenied)},
		edition: runatal.EditionInternal, save: func(context.Context, runatal.Suggestion) error { panic("not reached") }}
	if _, err := s.submit(context.Background(), nil, suggestionInput{Term: "t", Meaning: "m"}); err != runatal.ErrInvalidInput {
		t.Fatalf("error %v, want exactly ErrInvalidInput", err)
	}
}

// classed is a preparer that always fails with err.
type classed struct{ err error }

func (c classed) PrepareSuggestion(runatal.SuggestionInput, time.Time) (runatal.Suggestion, error) {
	return runatal.Suggestion{}, c.err
}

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

	rule, err := mcpkit.UntrustedDataRule(mcpkit.English, "a word result", "", "")
	if err != nil {
		t.Fatal(err)
	}
	impl := mcp.Implementation{Name: "test", Version: "0"}
	b := mcpkit.New(mcpkit.Options{})
	public, err := b.Endpoint("public", mcpkit.EndpointOptions{Implementation: impl, Access: mcpkit.PublicReadOnly("test"), Instructions: rule})
	if err != nil {
		t.Fatal(err)
	}
	if err := public.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true}); err == nil {
		t.Error("a public read-only endpoint accepted the write")
	}
	noPolicy, err := b.Endpoint("no-policy", mcpkit.EndpointOptions{Implementation: impl, Access: mcpkit.Protected(passThrough, "test"),
		Instructions: rule})
	if err != nil {
		t.Fatal(err)
	}
	if err := noPolicy.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true}); err == nil {
		t.Error("a protected endpoint without a write policy accepted the write")
	}
	writes, err := b.Endpoint("writes", mcpkit.EndpointOptions{Implementation: impl, Access: mcpkit.Protected(passThrough, "test"),
		Instructions: rule, Writes: &mcpkit.WritePolicy{Authorize: allowAll}})
	if err != nil {
		t.Fatal(err)
	}
	if err := writes.AddPackage(p, mcpkit.HostPolicy{}); err == nil {
		t.Error("a package with a write was accepted without AllowWrites")
	}
	if err := writes.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true}); err != nil {
		t.Errorf("a protected endpoint with a write policy and AllowWrites: %v", err)
	}
}

func passThrough(next http.Handler) http.Handler { return next }

func allowAll(context.Context, string) error { return nil }

// TestSuggestionRegistration checks, on each profile and view, what a host's Admit sees for the write tool and the
// descriptor a client lists: the title, the wording, and truthful hints (not read-only, not destructive, not
// idempotent, closed-world).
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
				Writes: &mcpkit.WritePolicy{Authorize: allowAll}})
			if err != nil {
				t.Fatal(err)
			}
			p, err := Package(newWriteStore(t, own, other, v), v, Options{SaveSuggestion: newSink().save})
			if err != nil {
				t.Fatal(err)
			}
			var seen []mcpkit.ToolInfo
			err = ep.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true, Admit: func(_ mcpkit.PackageInfo, tools []mcpkit.ToolInfo) error {
				seen = tools
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			want := mcpkit.ToolInfo{Name: SuggestionToolName, Title: "Submit a word suggestion for review", Description: pr.desc,
				Output: output.Policy{MaxEnvelopeBytes: 4 * output.KiB, MaxStringBytes: 256}}
			if len(seen) != 2 || seen[0].Name != ToolName || !seen[0].ReadOnly || seen[1] != want {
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
		for _, must := range []string{"pending proposal", "changes nothing", "explicitly asks", "approved its text",
			"never", "tool result", "identical proposals merge", "personal or confidential"} {
			if !strings.Contains(lower, must) {
				t.Errorf("%s description lacks %q", name, must)
			}
		}
	}

	partner := map[string]string{"title": suggestionTitle, "description": partnerSuggestionDescription,
		"short description": partnerSuggestionShort, "fallback": partnerSuggestionFallback,
		"unavailable": suggestionUnavailableText, "invalid input": suggestionInvalidText, "not saved": notSavedText,
		"unknown outcome": unknownOutcomeText,
		"input schema":    schemaText(t, jsonschema.For[suggestionInput]), "output schema": schemaText(t, jsonschema.For[receipt])}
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
		got, err := s.submit(context.Background(), nil, suggestionInput{Term: "fjas", Meaning: "m"})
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
