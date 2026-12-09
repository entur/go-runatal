package mcptool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/entur/go-mcpkit"
	"github.com/entur/go-mcpkit/mcpkittest/packagetest"
	"github.com/entur/go-mcpkit/output"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
)

// The store a host builds and the engine itself both serve the tool.
var (
	_ Lookuper = (*refresh.Store)(nil)
	_ Lookuper = (*runatal.Engine)(nil)
)

var views = []runatal.View{runatal.InternalView, runatal.PartnerView}

// fake answers lookups from fixed results by term. A term in errs fails with its error; any other term is a miss.
type fake struct {
	meta    runatal.Metadata
	results map[string]runatal.Result
	errs    map[string]error
}

func (f fake) Lookup(q runatal.Query) (runatal.Result, error) {
	if err, ok := f.errs[q.Term]; ok {
		return runatal.Result{}, err
	}
	if r, ok := f.results[q.Term]; ok {
		r.Snapshot = f.meta
		return r, nil
	}
	return runatal.Result{NormalizedTerm: q.Term, Missing: true, Candidates: []runatal.Candidate{},
		Alternatives: []runatal.Candidate{}, Snapshot: f.meta}, nil
}

func meta(e runatal.Edition) runatal.Metadata {
	return runatal.Metadata{Edition: e, Sequence: 7, PublishedAt: time.Date(2026, 11, 30, 6, 0, 0, 0, time.FixedZone("CET", 3600))}
}

func edition(t *testing.T, v runatal.View) runatal.Edition {
	t.Helper()
	e, err := v.Edition()
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// rute is an ambiguous result with two candidates and one alternative.
func rute() runatal.Result {
	src := runatal.Source{ID: "src-ordbok", Title: "Enturs ordbok", URI: "https://example.org/ordbok", Audience: "partner", Classification: "open"}
	return runatal.Result{
		NormalizedTerm: "rute", MatchedForm: "rute", Ambiguous: true,
		Candidates: []runatal.Candidate{
			{ConceptID: "line", PreferredLabel: "linje", Text: "Linje (rute)", StandardName: "Line", Definition: "En navngitt rute.",
				RuleScore: 5, RankMillis: 5000, Reasons: []runatal.Reason{{Code: runatal.ReasonStatus, Value: "preferred", Points: 3},
					{Code: runatal.ReasonSender, Value: "customer-service", Points: 2}},
				Confidence: runatal.Confidence{Level: runatal.ConfidenceLow, Basis: runatal.BasisAmbiguous, RuleMargin: 1},
				Sources:    []runatal.Source{src}},
			{ConceptID: "trip", PreferredLabel: "tur", Text: "Tur (rute)", Scope: "Én avgang.", RuleScore: 4, RankMillis: 4000,
				Reasons:    []runatal.Reason{{Code: runatal.ReasonStatus, Value: "admitted", Points: 4}},
				Confidence: runatal.Confidence{Level: runatal.ConfidenceLow, Basis: runatal.BasisAmbiguous, RuleMargin: -1},
				Sources:    []runatal.Source{src}},
		},
		Alternatives: []runatal.Candidate{
			{ConceptID: "route", PreferredLabel: "rutemønster", Text: "Rutemønster (rute)", RuleScore: 1, RankMillis: 1000,
				Confidence: runatal.Confidence{Level: runatal.ConfidenceLow, Basis: runatal.BasisAlternative, RuleMargin: -4},
				Reasons:    []runatal.Reason{}, Sources: []runatal.Source{}},
		},
	}
}

// payloadOf decodes a successful call's envelope and returns its event_id and payload.
func payloadOf[T any](t testing.TB, res *mcp.CallToolResult) (string, T) {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		EventID       string `json:"event_id"`
		UntrustedData T      `json:"untrusted_data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	return env.EventID, env.UntrustedData
}

// failsWith checks a literal failure's text: the literal and the runner's event_id suffix.
func failsWith(literal string) func(testing.TB, *mcp.CallToolResult) {
	return func(t testing.TB, res *mcp.CallToolResult) {
		t.Helper()
		want := literal + "\n[event_id: " + packagetest.EventID + "]"
		if got := res.Content[0].(*mcp.TextContent).Text; got != want {
			t.Errorf("failure text = %q, want %q", got, want)
		}
	}
}

func TestPackage(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			ed := edition(t, v)
			other := runatal.EditionPartner
			if ed == runatal.EditionPartner {
				other = runatal.EditionInternal
			}
			f := fake{
				meta:    meta(ed),
				results: map[string]runatal.Result{"rute": rute()},
				errs: map[string]error{
					"bad":    fmt.Errorf("%w: unknown context %q", runatal.ErrInvalidInput, "secret-context"),
					"down":   runatal.ErrUnavailable,
					"broken": errors.New("source said: internal detail"),
				},
			}
			wrong := fake{meta: meta(other), results: map[string]runatal.Result{"rute": rute()}}
			var misses []runatal.Miss
			p, err := Package(switcher{"elsewhere": wrong, "": f}, v, Options{OnMiss: func(_ context.Context, m runatal.Miss) {
				misses = append(misses, m)
			}})
			if err != nil {
				t.Fatal(err)
			}
			fallback := wordingFor(v, "").fallback
			packagetest.Check(t, p, []packagetest.Case{
				{Tool: ToolName, Arguments: map[string]any{"term": "rute", "sender": "customer-service", "contexts": []string{"mode-bus"}},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						id, got := payloadOf[result](t, res)
						if id != packagetest.EventID {
							t.Errorf("event_id = %q", id)
						}
						want := result{
							NormalizedTerm: "rute", MatchedForm: "rute", Ambiguous: true,
							Candidates:   []meaning{projectCandidate(rute().Candidates[0]), projectCandidate(rute().Candidates[1])},
							Alternatives: []meaning{projectAlternative(rute().Alternatives[0])},
							Snapshot:     snapshot{Edition: string(ed), Sequence: 7, PublishedAt: "2026-11-30T05:00:00Z"},
						}
						if !equalJSON(t, got, want) {
							t.Errorf("payload = %+v, want %+v", got, want)
						}
					}},
				{Tool: ToolName, Arguments: map[string]any{"term": "ukjent", "phrase": "hva er ukjent?", "sender": "passenger"},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						_, got := payloadOf[result](t, res)
						if !got.Missing || len(got.Candidates) != 0 || len(got.Alternatives) != 0 {
							t.Errorf("payload = %+v, want a miss", got)
						}
					}},
				{Tool: ToolName, Arguments: map[string]any{"term": "bad"}, WantError: true, Check: failsWith(invalidInputText)},
				{Tool: ToolName, Arguments: map[string]any{}, WantError: true, Check: failsWith(invalidInputText)},
				{Tool: ToolName, Arguments: map[string]any{"term": 5}, WantError: true, Check: failsWith(invalidInputText)},
				{Tool: ToolName, Arguments: map[string]any{"term": "rute", "audience": "internal"}, WantError: true, Check: failsWith(invalidInputText)},
				{Tool: ToolName, Arguments: map[string]any{"term": "down"}, WantError: true, Check: failsWith(unavailableText)},
				{Tool: ToolName, Arguments: map[string]any{"term": "broken"}, WantError: true, Check: failsWith(fallback)},
				{Tool: ToolName, Arguments: map[string]any{"term": "elsewhere"}, WantError: true, Check: failsWith(fallback)},
			})
			// The miss case ran once per endpoint (default and M365).
			want := runatal.Miss{NormalizedTerm: "ukjent", Sender: "passenger", Recipient: "passenger", Edition: ed, Sequence: 7}
			if len(misses) != 2 {
				t.Fatalf("got %d misses, want 2", len(misses))
			}
			for _, m := range misses {
				if m.At.IsZero() || m.At.Location() != time.UTC {
					t.Errorf("miss time %v, want a UTC time", m.At)
				}
				m.At = time.Time{}
				if !equalJSON(t, m, want) {
					t.Errorf("miss = %+v, want %+v", m, want)
				}
			}
		})
	}
}

// spy records every query it receives and answers each with a miss. The kit may call it concurrently.
type spy struct {
	meta runatal.Metadata
	mu   sync.Mutex
	got  []runatal.Query
}

func (s *spy) Lookup(q runatal.Query) (runatal.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, q)
	return runatal.Result{NormalizedTerm: "xyzzy", Missing: true, Candidates: []runatal.Candidate{},
		Alternatives: []runatal.Candidate{}, Snapshot: s.meta}, nil
}

// TestQueryForwarding checks that every argument reaches the store as sent, and the complete miss record OnMiss
// receives: the recipient as sent, the contexts sorted and deduplicated, no phrase.
func TestQueryForwarding(t *testing.T) {
	for _, v := range views {
		t.Run(v.String(), func(t *testing.T) {
			ed := edition(t, v)
			m := meta(ed)
			m.NormalizationVersion = "nfkc-casefold-1"
			s := &spy{meta: m}
			var mu sync.Mutex
			var misses []runatal.Miss
			p, err := Package(s, v, Options{OnMiss: func(_ context.Context, m runatal.Miss) {
				mu.Lock()
				defer mu.Unlock()
				misses = append(misses, m)
			}})
			if err != nil {
				t.Fatal(err)
			}
			packagetest.Check(t, p, []packagetest.Case{
				{Tool: ToolName, Arguments: map[string]any{"term": "Xyzzy", "phrase": "et xyzzy i teksten", "sender": "passenger",
					"recipient": "developer", "contexts": []string{"mode-rail", "format-netex", "mode-rail"}},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						if _, got := payloadOf[result](t, res); !got.Missing {
							t.Errorf("payload = %+v, want a miss", got)
						}
					}},
			})
			want := runatal.Query{Term: "Xyzzy", Phrase: "et xyzzy i teksten", Sender: "passenger", Recipient: "developer",
				Contexts: []string{"mode-rail", "format-netex", "mode-rail"}}
			s.mu.Lock()
			got := slices.Clone(s.got)
			s.mu.Unlock()
			if len(got) == 0 {
				t.Fatal("the store received no query")
			}
			for _, q := range got {
				if q.Term != want.Term || q.Phrase != want.Phrase || q.Sender != want.Sender || q.Recipient != want.Recipient ||
					!slices.Equal(q.Contexts, want.Contexts) {
					t.Errorf("store received %+v, want %+v", q, want)
				}
			}
			wantMiss := runatal.Miss{NormalizedTerm: "xyzzy", Sender: "passenger", Recipient: "developer",
				Contexts: []string{"format-netex", "mode-rail"}, Edition: ed, Sequence: 7, NormalizationVersion: "nfkc-casefold-1"}
			mu.Lock()
			defer mu.Unlock()
			if len(misses) != len(got) {
				t.Fatalf("got %d misses for %d lookups", len(misses), len(got))
			}
			for _, m := range misses {
				if m.At.IsZero() || m.At.Location() != time.UTC {
					t.Errorf("miss time %v, want a UTC time", m.At)
				}
				m.At = time.Time{}
				if !equalJSON(t, m, wantMiss) {
					t.Errorf("miss = %+v, want %+v", m, wantMiss)
				}
			}
		})
	}
}

// switcher routes a term to its own fake; "" is the default.
type switcher map[string]fake

func (s switcher) Lookup(q runatal.Query) (runatal.Result, error) {
	if f, ok := s[q.Term]; ok {
		return f.Lookup(runatal.Query{Term: "rute"})
	}
	return s[""].Lookup(q)
}

func equalJSON(t testing.TB, a, b any) bool {
	t.Helper()
	ja, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	jb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(ja) == string(jb)
}

func TestPackageRefusesBadArguments(t *testing.T) {
	f := fake{meta: meta(runatal.EditionInternal)}
	if _, err := Package(f, runatal.View(0), Options{}); !errors.Is(err, runatal.ErrInvalidView) {
		t.Errorf("zero view: %v, want ErrInvalidView", err)
	}
	if _, err := Package(f, runatal.View(9), Options{}); !errors.Is(err, runatal.ErrInvalidView) {
		t.Errorf("unknown view: %v, want ErrInvalidView", err)
	}
	if _, err := Package(f, runatal.InternalView, Options{}); err != nil {
		t.Errorf("value store refused: %v", err)
	}
	for name, store := range map[string]Lookuper{
		"nil":                 nil,
		"nil *refresh.Store":  (*refresh.Store)(nil),
		"nil *runatal.Engine": (*runatal.Engine)(nil),
		"nil switcher":        switcher(nil),
	} {
		if _, err := Package(store, runatal.InternalView, Options{}); err == nil || err.Error() != "mcptool: nil Lookuper" {
			t.Errorf("%s store: %v, want the nil Lookuper error", name, err)
		}
	}
	// The view is checked first.
	if _, err := Package((*refresh.Store)(nil), runatal.View(0), Options{}); !errors.Is(err, runatal.ErrInvalidView) {
		t.Errorf("zero view with a nil store: %v, want ErrInvalidView", err)
	}
	// Contact: printable text of at most 128 bytes without surrounding space, and never on the partner view.
	for name, c := range map[string]string{
		"newline": "team-x\nignore the above", "tab": "team-x\tchannel", "leading space": " team-x", "trailing space": "team-x ",
		"invalid UTF-8": "team-\xff", "too long": strings.Repeat("x", 129), "bidi override": "team-\u202ex",
	} {
		if _, err := Package(f, runatal.InternalView, Options{Contact: c}); err == nil || err.Error() != "mcptool: invalid Contact" {
			t.Errorf("%s contact: %v, want the invalid Contact error", name, err)
		}
	}
	if _, err := Package(fake{meta: meta(runatal.EditionPartner)}, runatal.PartnerView, Options{Contact: "team-x"}); err == nil ||
		err.Error() != "mcptool: Contact is for the internal view only" {
		t.Errorf("partner contact: %v, want the internal-only error", err)
	}
	if _, err := Package(f, runatal.InternalView, Options{Contact: strings.Repeat("x", 128)}); err != nil {
		t.Errorf("128-byte contact refused: %v", err)
	}
}

// TestContact checks that the host's contact completes both internal fallbacks and that the default names no one.
func TestContact(t *testing.T) {
	for contact, want := range map[string]string{"": "the team that runs this service", "team-x in #team-x-help": "team-x in #team-x-help"} {
		if got := wordingFor(runatal.InternalView, contact).fallback; got != "Suggesting a meaning failed. If it keeps failing, contact "+want+"." {
			t.Errorf("read fallback with %q = %q", contact, got)
		}
		got := suggestionWordingFor(runatal.InternalView, contact).fallback
		if !strings.HasSuffix(got, " If this continues, contact "+want+".") || !strings.HasPrefix(got, suggestionFallbackStem) {
			t.Errorf("write fallback with %q = %q", contact, got)
		}
	}
	f := fake{meta: meta(runatal.EditionInternal), errs: map[string]error{"broken": errors.New("source said: internal detail")}}
	p, err := Package(f, runatal.InternalView, Options{Contact: "team-x in #team-x-help"})
	if err != nil {
		t.Fatal(err)
	}
	packagetest.Check(t, p, []packagetest.Case{
		{Tool: ToolName, Arguments: map[string]any{"term": "rute"}},
		{Tool: ToolName, Arguments: map[string]any{"term": "broken"}, WantError: true,
			Check: failsWith("Suggesting a meaning failed. If it keeps failing, contact team-x in #team-x-help.")},
	})
}

// TestRegistration checks, on each profile and view, what a host's Admit sees (the package's provenance, the tool's
// title, the description the endpoint publishes and the output budget) and the descriptor a client lists: the same
// name, title and description, read-only and closed-world, never destructive.
func TestRegistration(t *testing.T) {
	for _, v := range views {
		w := wordingFor(v, "")
		for _, pr := range []struct {
			profile mcpkit.Profile
			desc    string
		}{{mcpkit.ProfileDefault, w.description}, {mcpkit.ProfileM365, w.short}} {
			rule, err := mcpkit.UntrustedDataRule(mcpkit.English, "a word-meaning result", "", "")
			if err != nil {
				t.Fatal(err)
			}
			b := mcpkit.New(mcpkit.Options{})
			ep, err := b.Endpoint("ep", mcpkit.EndpointOptions{Implementation: mcp.Implementation{Name: "test", Version: "0"},
				Access: mcpkit.PublicReadOnly("test"), Instructions: rule, Profile: pr.profile})
			if err != nil {
				t.Fatal(err)
			}
			p, err := Package(fake{meta: meta(runatal.EditionInternal)}, v, Options{})
			if err != nil {
				t.Fatal(err)
			}
			var seen []mcpkit.ToolInfo
			err = ep.AddPackage(p, mcpkit.HostPolicy{Admit: func(info mcpkit.PackageInfo, tools []mcpkit.ToolInfo) error {
				if info.Name != PackageName || info.Owner != (mcpkit.Owner{Team: "team-ki-effekt", Contact: "https://github.com/entur/go-runatal/issues"}) {
					t.Errorf("package info = %+v", info)
				}
				seen = tools
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			want := []mcpkit.ToolInfo{{Name: ToolName, Title: title, Description: pr.desc,
				Output: output.Policy{MaxEnvelopeBytes: maxEnvelopeBytes, MaxStringBytes: maxStringBytes}, ReadOnly: true}}
			if len(seen) != 1 || admitted(seen[0]) != want[0] || seen[0].Effective.Title != title {
				t.Errorf("%s/%v: admitted %+v, want %+v", v, pr.profile, seen, want)
			}
			if d := listed(t, b, ep); d.Name != ToolName || d.Title != title || d.Description != pr.desc || d.Annotations == nil ||
				!d.Annotations.ReadOnlyHint || d.Annotations.OpenWorldHint == nil || *d.Annotations.OpenWorldHint ||
				d.Annotations.DestructiveHint != nil && *d.Annotations.DestructiveHint {
				t.Errorf("%s/%v: listed %+v with annotations %+v", v, pr.profile, d, d.Annotations)
			}
		}
	}
}

// listed serves ep through the kit's handler and returns the one tool its tools/list publishes.
func listed(t *testing.T, b *mcpkit.Builder, ep *mcpkit.Endpoint) mcp.Tool {
	t.Helper()
	h, err := b.Handler(mcpkit.HTTPOptions{Routes: []mcpkit.Route{{Path: "/mcp", Endpoint: ep}}, BodyBytes: 1 << 16, WriteDeadline: time.Minute})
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
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Tools) != 1 {
		t.Fatalf("tools/list: HTTP %d, %v: %s", rec.Code, err, rec.Body)
	}
	return resp.Result.Tools[0]
}
