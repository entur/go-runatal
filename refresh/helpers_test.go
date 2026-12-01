package refresh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/entur/go-runatal"
)

type (
	obj = map[string]any
	arr = []any
)

// snap is one publication: a manifest and the exact payload bytes it names.
type snap struct {
	m    runatal.Manifest
	body []byte
}

// payload returns a valid internal payload for sequence seq published at at. Each word gets two concepts, so a
// lookup of it is ambiguous and returns both; every concept's definition names the revision ("revisjon <seq>"),
// so a result shows which snapshot each part came from.
func payload(seq int64, at time.Time, words ...string) obj {
	concepts := arr{}
	for _, w := range words {
		for _, side := range []string{"a", "b"} {
			id := "c-" + w + "-" + side
			concepts = append(concepts, obj{
				"id": id, "scheme": "s", "sourceIDs": arr{"src"}, "renderingMode": "preferredTerm",
				"preferredLabels": arr{obj{"id": id + "-nb", "form": w, "language": "nb"}},
				"definitions":     arr{obj{"language": "nb", "text": revision(seq)}},
			})
		}
	}
	return obj{
		"schemaMajor":          1,
		"schemaMinor":          0,
		"requiredCapabilities": arr{},
		"edition":              "internal",
		"sequence":             seq,
		"publishedAt":          at.UTC().Format(time.RFC3339Nano),
		"rulesVersion":         "prototype-v1",
		"normalizationVersion": "nfc-casefold-v1",
		"weightPolicyVersion":  "tiebreak-v1",
		"sources":              arr{obj{"id": "src", "title": "Kilde"}},
		"schemes":              arr{obj{"id": "s"}},
		"concepts":             concepts,
	}
}

func revision(seq int64) string { return fmt.Sprintf("revisjon %d", seq) }

// publish returns a valid internal publication with the given sequence, publication time and words.
func publish(t testing.TB, seq int64, at time.Time, words ...string) snap {
	t.Helper()
	return snapOf(t, payload(seq, at, words...))
}

// snapOf marshals p and returns it with a manifest that matches its header, size and digest.
func snapOf(t testing.TB, p obj) snap {
	t.Helper()
	body, err := json.Marshal(p, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, p["publishedAt"].(string))
	if err != nil {
		t.Fatal(err)
	}
	seq := p["sequence"].(int64)
	sum := sha256.Sum256(body)
	return snap{body: body, m: runatal.Manifest{
		SchemaMajor:          1,
		RequiredCapabilities: []string{},
		Edition:              runatal.Edition(p["edition"].(string)),
		Sequence:             seq,
		Object:               fmt.Sprintf("%s/v1/snapshots/%d.json", p["edition"], seq),
		Bytes:                int64(len(body)),
		SHA256:               hex.EncodeToString(sum[:]),
		PublishedAt:          at,
	}}
}

// current is the identity the store passes to Fetch once sn is installed.
func (sn snap) current() Current {
	return Current{Edition: sn.m.Edition, Sequence: sn.m.Sequence, SHA256: sn.m.SHA256}
}

func (sn snap) engine(t testing.TB) *runatal.Engine {
	t.Helper()
	e, err := runatal.Load(bytes.NewReader(sn.body), sn.m, runatal.LoadOptions{View: runatal.InternalView})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// fetchFunc is one scripted Fetch behaviour.
type fetchFunc func(ctx context.Context, cur Current) (Download, error)

// fake is a scripted Source. It records every call and every body it hands out, so a test can check that the store
// closed them all.
type fake struct {
	mu     sync.Mutex
	next   fetchFunc
	calls  []Current
	times  []time.Time
	bodies []*body
}

func (f *fake) Fetch(ctx context.Context, cur Current) (Download, error) {
	f.mu.Lock()
	next := f.next
	f.calls = append(f.calls, cur)
	f.times = append(f.times, time.Now())
	f.mu.Unlock()
	if next == nil {
		return Download{}, errors.New("no publication")
	}
	return next(ctx, cur)
}

func (f *fake) set(next fetchFunc) {
	f.mu.Lock()
	f.next = next
	f.mu.Unlock()
}

// body returns a tracked payload body over data.
func (f *fake) body(data []byte) *body {
	b := &body{r: bytes.NewReader(data)}
	f.mu.Lock()
	f.bodies = append(f.bodies, b)
	f.mu.Unlock()
	return b
}

// serve makes every fetch return sn with a fresh body.
func (f *fake) serve(sn snap) {
	f.set(func(context.Context, Current) (Download, error) {
		return Download{Manifest: sn.m, Body: f.body(sn.body)}, nil
	})
}

// fail makes every fetch fail with err.
func (f *fake) fail(err error) {
	f.set(func(context.Context, Current) (Download, error) { return Download{}, err })
}

func (f *fake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fake) allCalls() []Current {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Current(nil), f.calls...)
}

func (f *fake) allBodies() []*body {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*body(nil), f.bodies...)
}

func (f *fake) lastCall() Current {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fake) fetchTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.times...)
}

func (f *fake) lastBody() *body {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[len(f.bodies)-1]
}

// checkClosed fails unless every body handed out was closed exactly once.
func (f *fake) checkClosed(t testing.TB) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, b := range f.bodies {
		if n := b.closes.Load(); n != 1 {
			t.Errorf("body %d closed %d times", i, n)
		}
	}
}

// body is a tracked payload. The optional fields make it misbehave:
//   - block: Read waits for that context to end and then fails, like a stalled transfer;
//   - wake: the first Read waits for that context to end and then succeeds, so the whole payload and EOF arrive
//     just as the attempt's deadline passes;
//   - fail: Read fails at once, like a broken connection;
//   - holdClose: Close waits for that context to end, like a transport that drains on close.
type body struct {
	r         *bytes.Reader
	block     context.Context
	wake      context.Context
	fail      error
	holdClose context.Context
	read      atomic.Int64
	closes    atomic.Int32
}

func (b *body) Read(p []byte) (int, error) {
	if b.wake != nil {
		<-b.wake.Done()
		b.wake = nil
	}
	if b.block != nil {
		<-b.block.Done()
		return 0, fmt.Errorf("stalled read: %w", b.block.Err())
	}
	if b.fail != nil {
		return 0, b.fail
	}
	n, err := b.r.Read(p)
	b.read.Add(int64(n))
	return n, err
}

func (b *body) Close() error {
	if b.holdClose != nil {
		<-b.holdClose.Done()
	}
	b.closes.Add(1)
	return nil
}

var _ io.ReadCloser = (*body)(nil)

// exact draws the midpoint, so every wait is exactly its interval.
func exact(n int64) int64 { return n / 2 }

// newStore returns a store over src with exact waits, failing the test on a config error. The fake's bodies are
// checked at cleanup.
func newStore(t *testing.T, src *fake, cfg Config) *Store {
	t.Helper()
	if cfg.View == 0 {
		cfg.View = runatal.InternalView
	}
	s, err := NewStore(src, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.randN = exact
	t.Cleanup(func() { src.checkClosed(t) })
	return s
}

// run starts s.Run in the bubble and waits until its first attempt has ended or blocked. The returned stop ends
// the run and waits for Run to return; it also runs at cleanup.
func run(t *testing.T, s *Store) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	synctest.Wait()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("Run returned %v", err)
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// refresh calls s.Refresh and waits until Run is idle again, so the callback has run too.
func refresh(t *testing.T, s *Store) error {
	t.Helper()
	err := s.Refresh(context.Background())
	synctest.Wait()
	return err
}

// lookup returns the revisions in a lookup of word: the snapshot sequence and each candidate's definition.
func lookup(t *testing.T, s *Store, word string) (int64, []string) {
	t.Helper()
	res, err := s.Lookup(runatal.Query{Term: word})
	if err != nil {
		t.Fatalf("Lookup(%q): %v", word, err)
	}
	defs := make([]string, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		defs = append(defs, c.Definition)
	}
	return res.Snapshot.Sequence, defs
}

// wantCategory fails unless err is an *Error of category c.
func wantCategory(t *testing.T, err error, c Category) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Category != c {
		t.Fatalf("error = %v, want category %s", err, c)
	}
}

// wantStatus compares the fields of a status that tests set exactly.
func wantStatus(t *testing.T, got, want Status) {
	t.Helper()
	if got.Current != want.Current || !got.PublishedAt.Equal(want.PublishedAt) ||
		!got.LastSuccess.Equal(want.LastSuccess) || !got.LastAttempt.Equal(want.LastAttempt) ||
		got.LastError != want.LastError || got.ConsecutiveFailures != want.ConsecutiveFailures ||
		got.Stale != want.Stale {
		t.Fatalf("status\n got %+v\nwant %+v", got, want)
	}
}
