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
	"github.com/google/jsonschema-go/jsonschema"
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
			ten := slices.Repeat([]string{"rute"}, 10)
			eleven := slices.Repeat([]string{"rute"}, 11)
			invalid := func(args map[string]any) packagetest.Case {
				return packagetest.Case{Tool: ToolName, Arguments: args, WantError: true, Check: failsWith(invalidInputText)}
			}
			packagetest.Check(t, p, []packagetest.Case{
				// A short row: the leading candidate only, by hand from rute().
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}, "sender": "customer-service", "contexts": []string{"mode-bus"}},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						id, got := payloadOf[answer](t, res)
						if id != packagetest.EventID {
							t.Errorf("event_id = %q", id)
						}
						src := source{ID: "src-ordbok", Title: "Enturs ordbok", URI: "https://example.org/ordbok"}
						want := answer{Results: []result{{
							NormalizedTerm: "rute", MatchedForm: "rute", Ambiguous: true,
							Candidates: []meaning{{ConceptID: "line", Text: "Linje (rute)", Definition: "En navngitt rute.",
								Confidence: confidence{Level: "low", Basis: "ambiguous", RuleMargin: 1}, Sources: []source{src}}},
							Alternatives: []meaning{}, CandidatesOmitted: 1, AlternativesOmitted: 1,
							Snapshot: snapshot{Edition: string(ed), Sequence: 7, PublishedAt: "2026-11-30T05:00:00Z"},
						}}}
						if !equalJSON(t, got, want) {
							t.Errorf("payload = %+v, want %+v", got, want)
						}
					}},
				// The full row is the full record of ADRs 0004 and 0005.
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}, "full": true, "sender": "customer-service"},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						_, got := payloadOf[answer](t, res)
						want := answer{Results: []result{{
							NormalizedTerm: "rute", MatchedForm: "rute", Ambiguous: true,
							Candidates:   []meaning{projectCandidate(rute().Candidates[0]), projectCandidate(rute().Candidates[1])},
							Alternatives: []meaning{projectAlternative(rute().Alternatives[0])},
							Snapshot:     snapshot{Edition: string(ed), Sequence: 7, PublishedAt: "2026-11-30T05:00:00Z"},
						}}}
						if !equalJSON(t, got, want) {
							t.Errorf("payload = %+v, want %+v", got, want)
						}
					}},
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"ukjent"}, "phrase": "hva er ukjent?", "sender": "passenger"},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						_, got := payloadOf[answer](t, res)
						if len(got.Results) != 1 || !got.Results[0].Missing || len(got.Results[0].Candidates) != 0 || len(got.Results[0].Alternatives) != 0 {
							t.Errorf("payload = %+v, want a miss", got)
						}
					}},
				// One and ten terms give the same shape.
				{Tool: ToolName, Arguments: map[string]any{"terms": ten}, Check: func(t testing.TB, res *mcp.CallToolResult) {
					if _, got := payloadOf[answer](t, res); len(got.Results) != 10 {
						t.Errorf("got %d rows, want 10", len(got.Results))
					}
				}},
				invalid(map[string]any{"terms": []string{"rute", "bad"}}),
				invalid(map[string]any{"terms": []string{"bad"}}),
				invalid(map[string]any{}),
				invalid(map[string]any{"terms": nil}),
				invalid(map[string]any{"terms": []string{}}),
				invalid(map[string]any{"terms": eleven}),
				invalid(map[string]any{"terms": []string{"rute", "rute"}, "full": true}),
				invalid(map[string]any{"term": "rute"}),
				invalid(map[string]any{"terms": []string{"rute"}, "term": "rute"}),
				invalid(map[string]any{"terms": "rute"}),
				invalid(map[string]any{"terms": []string{"rute"}, "audience": "internal"}),
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"down"}}, WantError: true, Check: failsWith(unavailableText)},
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"broken"}}, WantError: true, Check: failsWith(fallback)},
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"elsewhere"}}, WantError: true, Check: failsWith(fallback)},
			})
			// The miss case ran once per endpoint (default and M365); nothing else missed.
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
				{Tool: ToolName, Arguments: map[string]any{"terms": []string{"Xyzzy"}, "phrase": "et xyzzy i teksten", "sender": "passenger",
					"recipient": "developer", "contexts": []string{"mode-rail", "format-netex", "mode-rail"}},
					Check: func(t testing.TB, res *mcp.CallToolResult) {
						if _, got := payloadOf[answer](t, res); len(got.Results) != 1 || !got.Results[0].Missing {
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
		{Tool: ToolName, Arguments: map[string]any{"terms": []string{"rute"}}},
		{Tool: ToolName, Arguments: map[string]any{"terms": []string{"broken"}}, WantError: true,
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
			d := listed(t, b, ep)
			if d.Name != ToolName || d.Title != title || d.Description != pr.desc || d.Annotations == nil ||
				!d.Annotations.ReadOnlyHint || d.Annotations.OpenWorldHint == nil || *d.Annotations.OpenWorldHint ||
				d.Annotations.DestructiveHint != nil && *d.Annotations.DestructiveHint {
				t.Errorf("%s/%v: listed %+v with annotations %+v", v, pr.profile, d, d.Annotations)
			}
			if pr.profile == mcpkit.ProfileDefault { // the Microsoft 365 profile publishes no output schema
				checkPublishedSchema(t, d)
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

// script is a store for the batch tests. It answers a term from results, or with a miss named after it, reports
// errs and answers the terms in other from the other edition. Each answer carries a snapshot of its own: the
// sequence counts the lookups, as a store that refreshes between two lookups would. The tests call the handler
// directly, on one goroutine, so that they can count lookups; packagetest runs each case on two endpoints.
type script struct {
	edition runatal.Edition
	results map[string]runatal.Result
	errs    map[string]error
	other   map[string]bool
	got     []runatal.Query
}

func (s *script) Lookup(q runatal.Query) (runatal.Result, error) {
	s.got = append(s.got, q)
	if err, ok := s.errs[q.Term]; ok {
		return runatal.Result{}, err
	}
	r, ok := s.results[q.Term]
	if !ok {
		r = runatal.Result{NormalizedTerm: q.Term, Missing: true, Candidates: []runatal.Candidate{}, Alternatives: []runatal.Candidate{}}
	}
	r.Snapshot = runatal.Metadata{Edition: s.edition, Sequence: int64(len(s.got)), PublishedAt: time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)}
	if s.other[q.Term] {
		r.Snapshot.Edition = runatal.EditionInternal
		if s.edition == runatal.EditionInternal {
			r.Snapshot.Edition = runatal.EditionPartner
		}
	}
	return r, nil
}

// batch runs the handler on a script store and returns the answer, the error and the misses handed to OnMiss.
func batch(t *testing.T, s *script, in input) (answer, []runatal.Miss, error) {
	t.Helper()
	var misses []runatal.Miss
	h := &tool{store: s, edition: s.edition, onMiss: func(_ context.Context, m runatal.Miss) { misses = append(misses, m) }}
	out, err := h.lookup(t.Context(), nil, in)
	return out, misses, err
}

// TestBatch: one and ten terms give the same shape, one row per term in input order, duplicates included, with
// the shared fields applied to every lookup, and one miss per missed occurrence in the same order.
func TestBatch(t *testing.T) {
	shared := input{Phrase: "en setning", Sender: "passenger", Recipient: "developer", Contexts: []string{"mode-rail"}}
	for _, terms := range [][]string{{"a"}, {"a", "b", "a", "c", "d", "e", "f", "g", "h", "a"}} {
		s := &script{edition: runatal.EditionPartner}
		in := shared
		in.Terms = terms
		out, misses, err := batch(t, s, in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Results) != len(terms) || len(s.got) != len(terms) || len(misses) != len(terms) {
			t.Fatalf("%d terms: %d rows, %d lookups, %d misses", len(terms), len(out.Results), len(s.got), len(misses))
		}
		for i, term := range terms {
			row := out.Results[i]
			if row.NormalizedTerm != term || !row.Missing || row.Snapshot.Sequence != int64(i+1) {
				t.Errorf("row %d = %+v, want a miss for %q with sequence %d", i, out.Results[i], term, i+1)
			}
			q := s.got[i]
			if q.Term != term || q.Phrase != shared.Phrase || q.Sender != shared.Sender || q.Recipient != shared.Recipient ||
				!slices.Equal(q.Contexts, shared.Contexts) {
				t.Errorf("lookup %d = %+v", i, q)
			}
			if m := misses[i]; m.NormalizedTerm != term || m.Sequence != int64(i+1) {
				t.Errorf("miss %d = %+v", i, m)
			}
		}
	}
}

// TestBatchRefusals: a call with no terms, null terms, eleven terms, or full with two terms is invalid before any
// lookup.
func TestBatchRefusals(t *testing.T) {
	for name, in := range map[string]input{
		"absent": {}, "empty": {Terms: []string{}}, "eleven": {Terms: slices.Repeat([]string{"a"}, 11)},
		"full with two": {Terms: []string{"a", "b"}, Full: true},
	} {
		s := &script{edition: runatal.EditionPartner}
		if _, misses, err := batch(t, s, in); !errors.Is(err, runatal.ErrInvalidInput) || len(s.got) != 0 || len(misses) != 0 {
			t.Errorf("%s: error %v, %d lookups, %d misses", name, err, len(s.got), len(misses))
		}
	}
}

// TestBatchFailures: a failure after a miss withholds every row and every miss, and stops the lookups there.
func TestBatchFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		s    *script
		want error
	}{
		"invalid term":  {&script{errs: map[string]error{"bad": fmt.Errorf("%w: term", runatal.ErrInvalidInput)}}, runatal.ErrInvalidInput},
		"unavailable":   {&script{errs: map[string]error{"bad": runatal.ErrUnavailable}}, runatal.ErrUnavailable},
		"wrong edition": {&script{other: map[string]bool{"bad": true}}, errWrongEdition},
	} {
		tc.s.edition = runatal.EditionPartner
		out, misses, err := batch(t, tc.s, input{Terms: []string{"ukjent", "bad", "never"}})
		if !errors.Is(err, tc.want) || len(out.Results) != 0 || len(misses) != 0 || len(tc.s.got) != 2 {
			t.Errorf("%s: error %v, %d rows, %d misses, %d lookups; want %v, none, none, 2", name, err, len(out.Results), len(misses),
				len(tc.s.got), tc.want)
		}
	}
}

// TestBatchMixed: a miss, an ambiguous hit and a documentation pointer in one call. Each row carries its own
// snapshot, the ambiguous hit shows one candidate and says it left the rest out, the documentation link is exact and
// is not a miss, and OnMiss runs once per missed occurrence, in order, without the phrase.
func TestBatchMixed(t *testing.T) {
	const docs = "https://example.org/netex/JourneyPattern?view=class&lang=en"
	src := runatal.Source{ID: "netex", Title: "NeTEx", URI: "https://example.org/netex"}
	pointer := runatal.Result{NormalizedTerm: "journeypattern", Candidates: []runatal.Candidate{}, Alternatives: []runatal.Candidate{},
		StandardPointers: []runatal.StandardPointer{
			{Standard: runatal.Standard{Scheme: "NeTEx", Name: "JourneyPattern", Documentation: docs}, Sources: []runatal.Source{src, src}},
			{Standard: runatal.Standard{Scheme: "Transmodel", Name: "JourneyPattern"}}}}
	s := &script{edition: runatal.EditionInternal, results: map[string]runatal.Result{"rute": rute(), "JourneyPattern": pointer}}
	out, misses, err := batch(t, s, input{Terms: []string{"ukjent", "rute", "JourneyPattern", "ukjent"}, Phrase: "hemmelig setning"})
	if err != nil {
		t.Fatal(err)
	}
	snap := func(n int64) snapshot {
		return snapshot{Edition: "internal", Sequence: n, PublishedAt: "2026-11-30T05:00:00Z"}
	}
	got := out.Results
	if len(got) != 4 || !got[0].Missing || got[0].Snapshot != snap(1) || !got[3].Missing || got[3].Snapshot != snap(4) {
		t.Fatalf("rows = %+v", got)
	}
	if r := got[1]; r.Missing || !r.Ambiguous || len(r.Candidates) != 1 || r.Candidates[0].ConceptID != "line" || r.CandidatesOmitted != 1 ||
		r.AlternativesOmitted != 1 || len(r.Alternatives) != 0 || r.Snapshot != snap(2) {
		t.Errorf("ambiguous row = %+v", r)
	}
	r := got[2]
	if r.Missing || r.Ambiguous || len(r.Candidates) != 0 || len(r.StandardPointers) != 1 || r.PointersOmitted != 1 || r.Snapshot != snap(3) ||
		r.StandardPointers[0].Standard.Documentation != docs || len(r.StandardPointers[0].Sources) != 1 || r.StandardPointers[0].SourcesOmitted != 1 {
		t.Errorf("pointer row = %+v", r)
	}
	if len(misses) != 2 || misses[0].Sequence != 1 || misses[1].Sequence != 4 || misses[0].NormalizedTerm != "ukjent" {
		t.Fatalf("misses = %+v, want the two missed occurrences in order", misses)
	}
	if raw, _ := json.Marshal(misses); strings.Contains(string(raw), "hemmelig") {
		t.Errorf("a miss holds the phrase: %s", raw)
	}
}

// checkPublishedSchema validates payloads against the output schema that tools/list publishes: a short row, and a full
// row at its zero values (an empty preferred_label, zero scores, four empty arrays) pass; a row that is not an object
// does not, and the schema names the candidate's concept_id.
func checkPublishedSchema(t *testing.T, d mcp.Tool) {
	t.Helper()
	raw, err := json.Marshal(d.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(payload any) error {
		raw, err := json.Marshal(map[string]any{"schema_version": 2, "event_id": "e", "untrusted_data": payload})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return resolved.Validate(v)
	}
	zero, err := project(runatal.Result{NormalizedTerm: "x", Candidates: []runatal.Candidate{{ConceptID: "c", Text: "t"}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(zero)
	for _, member := range []string{`"preferred_label":""`, `"rule_score":0`, `"observed":0`, `"editorial":0`, `"rank_millis":0`,
		`"reasons":[]`, `"labels":[]`, `"related":[]`, `"detail_sources":[]`} {
		if !strings.Contains(string(raw), member) {
			t.Errorf("a full row at its zero values lacks %s: %s", member, raw)
		}
	}
	for name, row := range map[string]result{"short": projectShort(rute()), "full": zero} {
		if err := valid(answer{Results: []result{row}}); err != nil {
			t.Errorf("a %s row fails the published schema: %v", name, err)
		}
	}
	if err := valid(map[string]any{"results": []any{"not a row"}}); err == nil {
		t.Error("the published schema accepts a row that is not an object")
	}
	rows := schema.Properties["untrusted_data"].Properties["results"].Items
	if rows == nil || rows.Properties["candidates"] == nil || rows.Properties["candidates"].Items.Properties["concept_id"] == nil {
		t.Error("the published schema does not describe the rows' candidates")
	}
}

// TestBatchCompound: a compound fallback (missing false, basis compound-head) is a wanted word. A call with it twice, a
// true miss and a direct hit gives one callback per fallback or miss occurrence, in input order, without the phrase; a
// failure later in the call withholds them all.
func TestBatchCompound(t *testing.T) {
	head := runatal.Candidate{ConceptID: "departure", Text: "Avgang", Reasons: []runatal.Reason{}, Sources: []runatal.Source{},
		Confidence: runatal.Confidence{Level: runatal.ConfidenceLow, Basis: runatal.BasisCompoundHead}}
	compound := runatal.Result{NormalizedTerm: "togavgang", MatchedForm: "avgang", Candidates: []runatal.Candidate{head},
		Alternatives: []runatal.Candidate{}}
	results := map[string]runatal.Result{"togavgang": compound, "rute": rute()}
	s := &script{edition: runatal.EditionInternal, results: results}
	out, misses, err := batch(t, s, input{Terms: []string{"togavgang", "ukjent", "rute", "togavgang"}, Phrase: "hemmelig setning"})
	if err != nil || len(out.Results) != 4 || out.Results[0].Missing || out.Results[0].MatchedForm != "avgang" {
		t.Fatalf("%v, %+v", err, out.Results)
	}
	var got []string
	for _, m := range misses {
		got = append(got, fmt.Sprint(m.NormalizedTerm, " ", m.Sequence))
	}
	if !slices.Equal(got, []string{"togavgang 1", "ukjent 2", "togavgang 4"}) {
		t.Errorf("misses = %v", got)
	}
	if raw, _ := json.Marshal(misses); strings.Contains(string(raw), "hemmelig") {
		t.Errorf("a record holds the phrase: %s", raw)
	}
	s = &script{edition: runatal.EditionInternal, results: results, errs: map[string]error{"bad": runatal.ErrUnavailable}}
	if _, misses, err := batch(t, s, input{Terms: []string{"togavgang", "bad"}}); !errors.Is(err, runatal.ErrUnavailable) || len(misses) != 0 {
		t.Errorf("failure: %v, %d misses", err, len(misses))
	}
}
