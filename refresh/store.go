package refresh

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/entur/go-runatal"
)

// jitterDivisor spreads every wait uniformly over ±1/jitterDivisor of its interval (±10 %).
const jitterDivisor = 10

// Store serves lookups from the installed snapshot and, while Run is active, keeps it current from a Source. It is
// safe for concurrent use. Create it with NewStore.
type Store struct {
	source Source
	cfg    Config            // validated, with defaults
	randN  func(int64) int64 // the jitter draw, uniform in [0, n); tests replace it

	// state is what the store serves and reports. Only Run's goroutine replaces it, whole.
	state atomic.Pointer[state]

	mu      sync.Mutex
	running bool
	flight  *flight       // the requested or running attempt; nil when there is none
	wake    chan struct{} // capacity 1; holds a token while a requested flight waits for Run
}

// state is one immutable view of the store: the installed engine and the outcome of the recent attempts.
type state struct {
	engine      *runatal.Engine // nil before the first install
	lastSuccess time.Time
	lastAttempt time.Time
	lastError   Category
	failures    int
}

// flight is one attempt that Refresh callers wait for.
type flight struct {
	done chan struct{} // closed when the attempt has ended
	err  error         // the attempt's result; written before done is closed
}

func newFlight() *flight { return &flight{done: make(chan struct{})} }

// finish records the result and releases the waiters. The caller holds Store.mu.
func (f *flight) finish(err error) {
	f.err = err
	close(f.done)
}

// NewStore validates cfg and returns a store for src. It starts nothing: no goroutine and no fetch. Until Run's
// first successful install, Lookup returns runatal.ErrUnavailable, unless cfg.Initial supplies an engine.
func NewStore(src Source, cfg Config) (*Store, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: nil Source", ErrInvalidConfig)
	}
	c, err := cfg.validated()
	if err != nil {
		return nil, err
	}
	s := &Store{source: src, cfg: c, randN: randInt64N, wake: make(chan struct{}, 1)}
	s.state.Store(&state{engine: c.Initial, lastError: CategoryNone})
	return s, nil
}

// randInt64N draws the jitter. Spreading polls needs no cryptographic randomness.
func randInt64N(n int64) int64 {
	return rand.Int64N(n) //nolint:gosec // jitter only spreads polls; it guards nothing
}

// Run keeps the store current until ctx ends. It makes an attempt at once, then waits PollInterval after a success
// or RetryInterval after a failure, each spread by ±10 % jitter, before the next one; Refresh asks for an attempt
// early. Every attempt runs on the calling goroutine, with a context derived from ctx that ends after FetchTimeout.
//
// Only one Run can be active: another call returns ErrAlreadyRunning at once. When ctx ends, Run cancels the
// attempt in progress, waits for the Source to return, installs nothing more and returns nil. Run can be called
// again after it has returned. The installed engine stays readable after Run returns.
func (s *Store) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}
	s.running = true
	s.mu.Unlock()
	defer s.stop()
	for ctx.Err() == nil {
		ok := s.attempt(ctx)
		t := time.NewTimer(s.wait(ok))
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-s.wake:
		}
		t.Stop()
	}
	return nil
}

// stop ends a run: Refresh is refused again and a requested attempt that never started reports ErrNotRunning.
func (s *Store) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	select {
	case <-s.wake:
	default:
	}
	if f := s.flight; f != nil {
		s.flight = nil
		f.finish(ErrNotRunning)
	}
}

// wait returns the jittered wait before the next attempt.
func (s *Store) wait(succeeded bool) time.Duration {
	if succeeded {
		return jitter(s.cfg.PollInterval, s.randN)
	}
	return jitter(s.cfg.RetryInterval, s.randN)
}

// jitter spreads d uniformly over [d - d/10, d + d/10] with draws from randN.
func jitter(d time.Duration, randN func(int64) int64) time.Duration {
	spread := int64(d / jitterDivisor)
	if spread <= 0 {
		return d
	}
	return d - time.Duration(spread) + time.Duration(randN(2*spread+1))
}

// attempt runs the requested flight, or a new one, publishes its outcome and reports whether it succeeded.
func (s *Store) attempt(ctx context.Context) bool {
	s.mu.Lock()
	f := s.flight
	if f == nil {
		f = newFlight()
		s.flight = f
	}
	select {
	case <-s.wake:
	default:
	}
	s.mu.Unlock()

	next, err := s.check(ctx)
	if next != nil {
		s.state.Store(next)
	}
	s.mu.Lock()
	s.flight = nil
	f.finish(err)
	s.mu.Unlock()
	if next != nil && s.cfg.OnStatus != nil {
		s.cfg.OnStatus(s.status(next))
	}
	return err == nil
}

// check runs one attempt under the run lifetime runCtx. It returns the state to publish and the result for Refresh
// callers; when the run ends first, it returns no state and ErrNotRunning. An attempt that completes, install or
// unchanged check, only after its FetchTimeout has passed is a timeout: nothing is published but the failure.
func (s *Store) check(runCtx context.Context) (*state, error) {
	if runCtx.Err() != nil {
		return nil, ErrNotRunning
	}
	old := s.state.Load()
	ctx, cancel := context.WithTimeout(runCtx, s.cfg.FetchTimeout)
	defer cancel()
	engine, category := s.fetch(ctx, old.engine)
	if runCtx.Err() != nil {
		return nil, ErrNotRunning
	}
	if category == CategoryNone {
		// fetch has returned and closed the body. A success must also have finished within the deadline: a read
		// can return the whole payload and EOF as its context ends, and the build takes time too.
		category = failure(ctx, CategoryNone)
	}
	next := *old
	next.lastAttempt = time.Now()
	if category != CategoryNone {
		next.lastError = category
		next.failures++
		return &next, &Error{Category: category}
	}
	if engine != nil {
		next.engine = engine
	}
	next.lastSuccess = next.lastAttempt
	next.lastError = CategoryNone
	next.failures = 0
	return &next, nil
}

// fetch fetches and validates one download against the installed engine (nil before any install). It returns a new
// engine to install, no engine for a verified unchanged check, or the failure's category. It closes the Body on
// every path, unread unless the payload is loaded.
func (s *Store) fetch(ctx context.Context, installed *runatal.Engine) (*runatal.Engine, Category) {
	var current Current
	var meta runatal.Metadata
	if installed != nil {
		meta = installed.Metadata()
		current = Current{Edition: meta.Edition, Sequence: meta.Sequence, SHA256: meta.SHA256}
	}
	d, err := s.source.Fetch(ctx, current)
	if d.Body != nil {
		defer func() { _ = d.Body.Close() }()
	}
	if err != nil || ctx.Err() != nil {
		// A download that arrives after the attempt's context ended is discarded unread.
		return nil, failure(ctx, CategoryFetch)
	}
	m := &d.Manifest
	switch {
	case d.Unchanged:
		if d.Body != nil || installed == nil || !sameManifest(m, &meta) {
			return nil, CategoryInvalidDownload
		}
		return nil, CategoryNone
	case d.Body == nil:
		return nil, CategoryInvalidDownload
	case installed != nil && sameManifest(m, &meta):
		return nil, CategoryNone
	case installed != nil && m.Edition == meta.Edition && m.SchemaMajor == meta.SchemaMajor &&
		m.Sequence <= meta.Sequence:
		return nil, CategoryRollback
	}
	engine, err := runatal.Load(d.Body, d.Manifest, runatal.LoadOptions{View: s.cfg.View})
	if err != nil {
		return nil, failure(ctx, loadCategory(err))
	}
	return engine, CategoryNone
}

// sameManifest reports whether m is exactly the manifest the installed engine was loaded from. Schema 1.x defines
// no capabilities, so a loaded engine required none.
func sameManifest(m *runatal.Manifest, installed *runatal.Metadata) bool {
	return len(m.RequiredCapabilities) == 0 &&
		m.SchemaMajor == installed.SchemaMajor &&
		m.SchemaMinor == installed.SchemaMinor &&
		m.Edition == installed.Edition &&
		m.Sequence == installed.Sequence &&
		m.Object == installed.Object &&
		m.Bytes == installed.Bytes &&
		m.SHA256 == installed.SHA256 &&
		m.PublishedAt.Equal(installed.PublishedAt)
}

// failure returns c, or CategoryTimeout when the attempt's deadline has passed: a fetch or read cut short by the
// timeout can surface as any error, including a short, invalid payload.
func failure(ctx context.Context, c Category) Category {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return CategoryTimeout
	}
	return c
}

// loadCategory maps a runatal.Load error to its category. An error without a contract sentinel is a payload read
// failure.
func loadCategory(err error) Category {
	switch {
	case errors.Is(err, runatal.ErrEditionMismatch):
		return CategoryEditionMismatch
	case errors.Is(err, runatal.ErrUnsupportedVersion):
		return CategoryUnsupportedVersion
	case errors.Is(err, runatal.ErrInvalidSnapshot):
		return CategoryInvalidSnapshot
	default:
		return CategoryFetch
	}
}

// Refresh asks the running store for an attempt and waits for its result. When an attempt is already requested or
// in progress, Refresh joins it rather than starting another. It returns nil after a successful check (an install
// or a verified unchanged manifest), an *Error naming the failure's category, ErrNotRunning when Run is not active
// or stops before the attempt ends, or ctx's error when ctx ends first. Ending ctx ends only this wait: the attempt
// runs under Run's context and FetchTimeout.
//
// Refresh is meant for operators and tests. Do not call it from a lookup path: a missing term must not cause a
// fetch.
func (s *Store) Refresh(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return ErrNotRunning
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	f := s.flight
	if f == nil {
		f = newFlight()
		s.flight = f
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Lookup answers q from the installed engine, or returns runatal.ErrUnavailable before the first install. It never
// waits for I/O or for a lock: it loads one immutable state and uses its engine for the whole call, so a result
// comes wholly from one snapshot.
func (s *Store) Lookup(q runatal.Query) (runatal.Result, error) {
	st := s.state.Load()
	if st == nil || st.engine == nil {
		return runatal.Result{}, runatal.ErrUnavailable
	}
	return st.engine.Lookup(q)
}

// PrepareSuggestion validates, canonicalises and classifies a word suggestion against the installed engine, or
// returns runatal.ErrUnavailable before the first install. Like Lookup it loads one immutable state and
// uses its engine for the whole call, so validation, hints and snapshot metadata come from one snapshot. It never
// fetches or waits.
func (s *Store) PrepareSuggestion(in runatal.SuggestionInput, at time.Time) (runatal.Suggestion, error) {
	st := s.state.Load()
	if st == nil || st.engine == nil {
		return runatal.Suggestion{}, runatal.ErrUnavailable
	}
	return st.engine.PrepareSuggestion(in, at)
}

// Status returns the installed snapshot's identity and the outcome of the recent attempts. Stale is computed at
// the time of the call.
func (s *Store) Status() Status {
	st := s.state.Load()
	if st == nil {
		return Status{LastError: CategoryNone}
	}
	return s.status(st)
}

func (s *Store) status(st *state) Status {
	out := Status{
		LastSuccess:         st.lastSuccess,
		LastAttempt:         st.lastAttempt,
		LastError:           st.lastError,
		ConsecutiveFailures: st.failures,
	}
	if st.engine != nil {
		m := st.engine.Metadata()
		out.Current = Current{Edition: m.Edition, Sequence: m.Sequence, SHA256: m.SHA256}
		out.PublishedAt = m.PublishedAt
		out.Stale = time.Since(m.PublishedAt) > s.cfg.StaleAfter
	}
	return out
}
