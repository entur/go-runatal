package refresh

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/entur/go-runatal"
)

// secret stands for source error text and metadata that must never reach errors or status.
const secret = "gs://secret-bucket/internal/v1/manifest.json: token abc123"

var errSecret = errors.New(secret)

func TestNewStoreConfig(t *testing.T) {
	src := &fake{}
	t.Run("defaults", func(t *testing.T) {
		s, err := NewStore(src, Config{View: runatal.InternalView})
		if err != nil {
			t.Fatal(err)
		}
		c := s.cfg
		if c.PollInterval != 5*time.Minute || c.RetryInterval != time.Minute || c.FetchTimeout != 10*time.Second ||
			c.StaleAfter != 24*time.Hour {
			t.Errorf("defaults %+v", c)
		}
	})
	t.Run("explicit durations are kept", func(t *testing.T) {
		s, err := NewStore(src, Config{View: runatal.InternalView, PollInterval: time.Hour, RetryInterval: time.Second,
			FetchTimeout: 3 * time.Second, StaleAfter: 2 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		c := s.cfg
		if c.PollInterval != time.Hour || c.RetryInterval != time.Second || c.FetchTimeout != 3*time.Second ||
			c.StaleAfter != 2*time.Hour {
			t.Errorf("config %+v", c)
		}
	})
	t.Run("nil source", func(t *testing.T) {
		if _, err := NewStore(nil, Config{View: runatal.InternalView}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("views", func(t *testing.T) {
		for _, v := range []runatal.View{0, runatal.View(9)} {
			_, err := NewStore(src, Config{View: v})
			if !errors.Is(err, ErrInvalidConfig) || !errors.Is(err, runatal.ErrInvalidView) {
				t.Errorf("%s: error = %v", v, err)
			}
		}
		for _, v := range []runatal.View{runatal.InternalView, runatal.PartnerView} {
			if _, err := NewStore(src, Config{View: v}); err != nil {
				t.Errorf("%s: %v", v, err)
			}
		}
	})
	t.Run("durations", func(t *testing.T) {
		const week, month = 7 * 24 * time.Hour, 30 * 24 * time.Hour
		fields := map[string]struct {
			set func(*Config, time.Duration)
			max time.Duration
		}{
			"PollInterval":  {func(c *Config, d time.Duration) { c.PollInterval = d }, week},
			"RetryInterval": {func(c *Config, d time.Duration) { c.RetryInterval = d }, week},
			"FetchTimeout":  {func(c *Config, d time.Duration) { c.FetchTimeout = d }, week},
			"StaleAfter":    {func(c *Config, d time.Duration) { c.StaleAfter = d }, month},
		}
		for name, f := range fields {
			set := f.set
			for _, d := range []time.Duration{-time.Minute, -1, 1, 5, time.Second - 1, f.max + 1, f.max + time.Hour,
				math.MaxInt64} {
				c := Config{View: runatal.InternalView}
				set(&c, d)
				_, err := NewStore(src, c)
				if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), name) {
					t.Errorf("%s = %v: error = %v", name, d, err)
				}
			}
			for _, d := range []time.Duration{time.Second, f.max} {
				c := Config{View: runatal.InternalView}
				set(&c, d)
				if _, err := NewStore(src, c); err != nil {
					t.Errorf("%s = %v: %v", name, d, err)
				}
			}
		}
	})
	t.Run("initial engine of another view", func(t *testing.T) {
		_, err := NewStore(src, Config{View: runatal.InternalView, Initial: new(runatal.Engine)})
		if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("error = %v", err)
		}
	})
	if n := src.count(); n != 0 {
		t.Errorf("NewStore fetched %d times", n)
	}
}

// TestNewStoreStartsNothing returns from the bubble without Run: a goroutine started by NewStore would be reported
// as a leak or deadlock by synctest.
func TestNewStoreStartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		sn := publish(t, 3, time.Now(), "rute")
		src.serve(sn)
		s := newStore(t, src, Config{Initial: sn.engine(t)})
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := src.count(); n != 0 {
			t.Errorf("%d fetches without Run", n)
		}
		if seq, _ := lookup(t, s, "rute"); seq != 3 {
			t.Errorf("initial engine: sequence %d", seq)
		}
	})
}

func TestFirstFetchFailureThenRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.fail(errSecret)
		s := newStore(t, src, Config{})
		t0 := time.Now()

		if _, err := s.Lookup(runatal.Query{Term: "rute"}); !errors.Is(err, runatal.ErrUnavailable) {
			t.Fatalf("before Run: %v", err)
		}
		if err := s.Refresh(context.Background()); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Refresh before Run: %v", err)
		}
		wantStatus(t, s.Status(), Status{LastError: CategoryNone})

		run(t, s)
		wantStatus(t, s.Status(), Status{LastAttempt: t0, LastError: CategoryFetch, ConsecutiveFailures: 1})
		if _, err := s.Lookup(runatal.Query{Term: "rute"}); !errors.Is(err, runatal.ErrUnavailable) {
			t.Fatalf("after a failed first fetch: %v", err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		wantStatus(t, s.Status(), Status{LastAttempt: t0.Add(time.Minute), LastError: CategoryFetch,
			ConsecutiveFailures: 2})

		sn := publish(t, 1, t0, "rute")
		src.serve(sn)
		time.Sleep(time.Minute)
		synctest.Wait()
		t2 := t0.Add(2 * time.Minute)
		wantStatus(t, s.Status(), Status{Current: sn.current(), PublishedAt: t0, LastSuccess: t2, LastAttempt: t2,
			LastError: CategoryNone})
		if seq, defs := lookup(t, s, "rute"); seq != 1 || !slices.Equal(defs, []string{"revisjon 1", "revisjon 1"}) {
			t.Fatalf("after recovery: %d %q", seq, defs)
		}
		if n := src.count(); n != 3 {
			t.Fatalf("%d fetches", n)
		}
		for i, c := range src.allCalls() {
			if c != (Current{}) {
				t.Errorf("call %d before any install passed %+v", i, c)
			}
		}

		time.Sleep(5*time.Minute - time.Nanosecond)
		synctest.Wait()
		if n := src.count(); n != 3 {
			t.Fatalf("polled before 5 minutes: %d fetches", n)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if n, cur := src.count(), src.lastCall(); n != 4 || cur != sn.current() {
			t.Fatalf("poll: %d fetches, current %+v", n, cur)
		}
	})
}

func TestValidReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		s1 := publish(t, 1, time.Now(), "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		run(t, s)
		if seq, _ := lookup(t, s, "rute"); seq != 1 {
			t.Fatalf("sequence %d", seq)
		}
		if _, defs := lookup(t, s, "linje"); len(defs) != 0 {
			t.Fatalf("linje before replacement: %q", defs)
		}

		time.Sleep(time.Minute)
		s2 := publish(t, 2, time.Now(), "rute", "linje")
		src.serve(s2)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if cur := src.lastCall(); cur != s1.current() {
			t.Errorf("Fetch got %+v, want the installed identity", cur)
		}
		for _, w := range []string{"rute", "linje"} {
			if seq, defs := lookup(t, s, w); seq != 2 || !slices.Equal(defs, []string{"revisjon 2", "revisjon 2"}) {
				t.Errorf("%s: %d %q", w, seq, defs)
			}
		}
		now := time.Now()
		wantStatus(t, s.Status(), Status{Current: s2.current(), PublishedAt: now, LastSuccess: now, LastAttempt: now,
			LastError: CategoryNone})
	})
}

func TestUnchangedRevision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s1 := publish(t, 1, t0, "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		run(t, s)
		installed := s.state.Load().engine

		// The source keeps returning the installed manifest with a body: an unchanged check, body unread.
		time.Sleep(time.Hour)
		synctest.Wait()
		now := time.Now()
		wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: now, LastAttempt: now,
			LastError: CategoryNone})
		if n := src.count(); n != 13 {
			t.Errorf("%d fetches in an hour", n)
		}
		for i, b := range src.allBodies()[1:] {
			if b.read.Load() != 0 {
				t.Errorf("unchanged body %d was read", i+1)
			}
		}

		// The Unchanged signal with the installed manifest (capabilities nil rather than empty).
		m := s1.m
		m.RequiredCapabilities = nil
		src.set(func(_ context.Context, cur Current) (Download, error) {
			if cur != s1.current() {
				return Download{}, errors.New("wrong current")
			}
			return Download{Manifest: m, Unchanged: true}, nil
		})
		time.Sleep(time.Minute)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		now = time.Now()
		wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: now, LastAttempt: now,
			LastError: CategoryNone})
		if s.state.Load().engine != installed {
			t.Error("an unchanged check replaced the engine")
		}

		// Unchanged checks never advance the publication time, so the snapshot still goes stale.
		time.Sleep(24*time.Hour - time.Minute - time.Hour + time.Second)
		synctest.Wait()
		st := s.Status()
		if !st.Stale || !st.PublishedAt.Equal(t0) || time.Since(st.LastSuccess) > 5*time.Minute {
			t.Errorf("after 24 h of unchanged checks: %+v", st)
		}
	})
}

func TestRepeatedOutagesKeepLastGood(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s1 := publish(t, 1, t0, "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		run(t, s)

		src.fail(errSecret)
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		// The poll at 5 minutes fails; retries follow every minute: 5, 6, ..., 30.
		wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: t0,
			LastAttempt: t0.Add(30 * time.Minute), LastError: CategoryFetch, ConsecutiveFailures: 26})
		if seq, defs := lookup(t, s, "rute"); seq != 1 || len(defs) != 2 {
			t.Fatalf("during the outage: %d %q", seq, defs)
		}

		s2 := publish(t, 2, time.Now(), "rute")
		src.serve(s2)
		time.Sleep(time.Minute)
		synctest.Wait()
		now := time.Now()
		wantStatus(t, s.Status(), Status{Current: s2.current(), PublishedAt: s2.m.PublishedAt, LastSuccess: now,
			LastAttempt: now, LastError: CategoryNone})
	})
}

func TestCorruptNextSnapshotKeepsLastGood(t *testing.T) {
	type variant func(t *testing.T, at time.Time) snap
	cases := []struct {
		name     string
		next     variant
		category Category
		sentinel error
	}{
		{"flipped byte", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.body = slices.Clone(sn.body)
			sn.body[len(sn.body)/2] ^= 1
			return sn
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"short payload", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.body = sn.body[:len(sn.body)-1]
			return sn
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"long payload", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.body = append(slices.Clone(sn.body), ' ')
			return sn
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"duplicate concept", func(t *testing.T, at time.Time) snap {
			p := payload(2, at, "rute")
			cs := p["concepts"].(arr)
			p["concepts"] = append(cs, cs[0])
			return snapOf(t, p)
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"header mismatch", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.m.Sequence = 3
			return sn
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"malformed digest", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.m.SHA256 = strings.ToUpper(sn.m.SHA256)
			return sn
		}, CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot},
		{"schema major 2", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.m.SchemaMajor = 2
			return sn
		}, CategoryUnsupportedVersion, runatal.ErrUnsupportedVersion},
		{"unknown capability", func(t *testing.T, at time.Time) snap {
			sn := publish(t, 2, at, "rute")
			sn.m.RequiredCapabilities = []string{"partner-provenance"}
			return sn
		}, CategoryUnsupportedVersion, runatal.ErrUnsupportedVersion},
		{"unknown rules profile", func(t *testing.T, at time.Time) snap {
			p := payload(2, at, "rute")
			p["rulesVersion"] = "prototype-v2"
			return snapOf(t, p)
		}, CategoryUnsupportedVersion, runatal.ErrUnsupportedVersion},
		{"partner edition", func(t *testing.T, at time.Time) snap {
			p := payload(2, at, "rute")
			p["edition"] = "partner"
			return snapOf(t, p)
		}, CategoryEditionMismatch, runatal.ErrEditionMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src := &fake{}
				t0 := time.Now()
				s1 := publish(t, 1, t0, "rute")
				src.serve(s1)
				s := newStore(t, src, Config{})
				run(t, s)

				time.Sleep(time.Minute)
				src.serve(tc.next(t, time.Now()))
				err := refresh(t, s)
				wantCategory(t, err, tc.category)
				if !errors.Is(err, tc.sentinel) {
					t.Errorf("errors.Is(%v, %v) = false", err, tc.sentinel)
				}
				now := time.Now()
				wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: t0,
					LastAttempt: now, LastError: tc.category, ConsecutiveFailures: 1})
				if seq, defs := lookup(t, s, "rute"); seq != 1 || len(defs) != 2 {
					t.Errorf("last good: %d %q", seq, defs)
				}
				if c := src.lastBody().closes.Load(); c != 1 {
					t.Errorf("rejected body closed %d times", c)
				}
			})
		})
	}
}

func TestLongStalenessKeepsServing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s1 := publish(t, 1, t0, "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		run(t, s)
		if s.Status().Stale {
			t.Fatal("stale at publication")
		}

		src.fail(errSecret)
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if st := s.Status(); st.Stale {
			t.Errorf("stale at exactly 24 h: %+v", st)
		}
		time.Sleep(time.Second)
		if st := s.Status(); !st.Stale || st.Current != s1.current() {
			t.Errorf("not stale after 24 h: %+v", st)
		}
		time.Sleep(7 * 24 * time.Hour)
		synctest.Wait()
		st := s.Status()
		if !st.Stale || st.Current != s1.current() || !st.LastSuccess.Equal(t0) || st.ConsecutiveFailures < 8*24*60-10 {
			t.Errorf("after 8 days: %+v", st)
		}
		if seq, defs := lookup(t, s, "rute"); seq != 1 || len(defs) != 2 {
			t.Errorf("evicted after 8 days: %d %q", seq, defs)
		}

		src.serve(publish(t, 2, time.Now(), "rute"))
		time.Sleep(time.Minute)
		synctest.Wait()
		if st := s.Status(); st.Stale || st.Current.Sequence != 2 {
			t.Errorf("after a fresh install: %+v", st)
		}
	})
}

func TestStaleAfterIsConfigurable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now().Add(-2*time.Hour), "rute"))
		s := newStore(t, src, Config{StaleAfter: time.Hour})
		run(t, s)
		if !s.Status().Stale {
			t.Error("a 2-hour-old payload with StaleAfter 1 h is not stale")
		}
		if seq, _ := lookup(t, s, "rute"); seq != 1 {
			t.Error("a stale first payload was not installed")
		}
	})
}

func TestEmptyValidReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s := newStore(t, src, Config{})
		run(t, s)

		p := payload(2, time.Now())
		delete(p, "sources")
		delete(p, "schemes")
		delete(p, "concepts")
		empty := snapOf(t, p)
		src.serve(empty)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		res, err := s.Lookup(runatal.Query{Term: "rute"})
		if err != nil || res.Snapshot.Sequence != 2 || len(res.Candidates) != 0 || len(res.Alternatives) != 0 ||
			res.Ambiguous {
			t.Errorf("after an empty replacement: %+v, %v", res, err)
		}
		if st := s.Status(); st.Current != empty.current() {
			t.Errorf("status %+v", st)
		}
	})
}

func TestRollbackRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s5 := publish(t, 5, t0, "rute")
		src.serve(s5)
		s := newStore(t, src, Config{})
		run(t, s)

		otherObject := s5
		otherObject.m.Object = "internal/v1/snapshots/5-again.json"
		otherTime := s5
		otherTime.m.PublishedAt = t0.Add(time.Second)
		cases := []struct {
			name string
			next snap
		}{
			{"lower sequence", publish(t, 4, t0.Add(time.Hour), "rute")},
			{"lowest sequence", publish(t, 1, t0, "rute")},
			{"equal sequence, other digest", publish(t, 5, t0, "rute", "linje")},
			{"equal sequence and digest, other object", otherObject},
			{"equal sequence and digest, other publication time", otherTime},
		}
		for i, tc := range cases {
			src.serve(tc.next)
			wantCategory(t, refresh(t, s), CategoryRollback)
			b := src.lastBody()
			if b.read.Load() != 0 || b.closes.Load() != 1 {
				t.Errorf("%s: body read %d bytes, closed %d times", tc.name, b.read.Load(), b.closes.Load())
			}
			if st := s.Status(); st.Current != s5.current() || st.LastError != CategoryRollback ||
				st.ConsecutiveFailures != i+1 {
				t.Errorf("%s: status %+v", tc.name, st)
			}
			if seq, defs := lookup(t, s, "rute"); seq != 5 || len(defs) != 2 {
				t.Errorf("%s: %d %q", tc.name, seq, defs)
			}
		}

		// A lower sequence of another edition or schema major is not in the installed stream: it is rejected for
		// what it is.
		p := payload(1, t0, "rute")
		p["edition"] = "partner"
		src.serve(snapOf(t, p))
		wantCategory(t, refresh(t, s), CategoryEditionMismatch)
		major := publish(t, 1, t0, "rute")
		major.m.SchemaMajor = 2
		src.serve(major)
		wantCategory(t, refresh(t, s), CategoryUnsupportedVersion)

		s6 := publish(t, 6, time.Now(), "rute")
		src.serve(s6)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if st := s.Status(); st.Current != s6.current() || st.ConsecutiveFailures != 0 {
			t.Errorf("after a newer sequence: %+v", st)
		}
	})
}

func TestUnchangedBeforeInstallRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		s1 := publish(t, 1, time.Now(), "rute")
		src.set(func(context.Context, Current) (Download, error) {
			return Download{Manifest: s1.m, Unchanged: true}, nil
		})
		s := newStore(t, src, Config{})
		run(t, s)
		if st := s.Status(); st.LastError != CategoryInvalidDownload || st.ConsecutiveFailures != 1 ||
			st.Current != (Current{}) {
			t.Errorf("status %+v", st)
		}
		if _, err := s.Lookup(runatal.Query{Term: "rute"}); !errors.Is(err, runatal.ErrUnavailable) {
			t.Errorf("Lookup: %v", err)
		}
		src.set(func(context.Context, Current) (Download, error) { return Download{Unchanged: true}, nil })
		wantCategory(t, refresh(t, s), CategoryInvalidDownload)
		if src.lastCall() != (Current{}) {
			t.Errorf("Fetch got %+v before any install", src.lastCall())
		}
	})
}

func TestLookupsNeverWaitForAFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s := newStore(t, src, Config{})
		run(t, s)

		s2 := publish(t, 2, time.Now(), "rute")
		release := make(chan struct{})
		src.set(func(ctx context.Context, _ Current) (Download, error) {
			select {
			case <-release:
			case <-ctx.Done():
				return Download{}, ctx.Err()
			}
			return Download{Manifest: s2.m, Body: src.body(s2.body)}, nil
		})
		done := make(chan error, 1)
		go func() { done <- s.Refresh(context.Background()) }()
		synctest.Wait() // Run is blocked in Fetch

		began := time.Now()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 50 {
					res, err := s.Lookup(runatal.Query{Term: "rute"})
					if err != nil || res.Snapshot.Sequence != 1 || len(res.Candidates) != 2 {
						t.Errorf("during a blocked fetch: %d candidates of %d, %v", len(res.Candidates),
							res.Snapshot.Sequence, err)
						return
					}
					if st := s.Status(); st.Current.Sequence != 1 {
						t.Errorf("status during a blocked fetch: %+v", st)
						return
					}
				}
			})
		}
		wg.Wait()
		if d := time.Since(began); d != 0 {
			t.Errorf("lookups took %v of bubble time", d)
		}
		select {
		case err := <-done:
			t.Fatalf("Refresh returned %v while the fetch was blocked", err)
		default:
		}

		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if seq, _ := lookup(t, s, "rute"); seq != 2 {
			t.Errorf("after the fetch: sequence %d", seq)
		}
	})
}

func TestDuplicateRunRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.fail(errSecret)
		s := newStore(t, src, Config{})
		stop := run(t, s)
		began := time.Now()
		if err := s.Run(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("second Run: %v", err)
		}
		if time.Since(began) != 0 || src.count() != 1 {
			t.Errorf("second Run waited or fetched: %d fetches", src.count())
		}
		stop()

		// A store can run again after Run returned; the new run attempts at once.
		run(t, s)
		if n := src.count(); n != 2 {
			t.Errorf("restart: %d fetches", n)
		}
	})
}

func TestSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s := newStore(t, src, Config{})
		run(t, s)

		block := func(result func() (Download, error)) chan struct{} {
			release := make(chan struct{})
			src.set(func(ctx context.Context, _ Current) (Download, error) {
				select {
				case <-release:
					return result()
				case <-ctx.Done():
					return Download{}, ctx.Err()
				}
			})
			return release
		}
		join := func(n int) chan error {
			errs := make(chan error, n)
			for range n {
				go func() { errs <- s.Refresh(context.Background()) }()
			}
			return errs
		}

		s2 := publish(t, 2, time.Now(), "rute")
		release := block(func() (Download, error) { return Download{Manifest: s2.m, Body: src.body(s2.body)}, nil })
		errs := join(10)
		synctest.Wait()
		if n := src.count(); n != 2 {
			t.Fatalf("10 concurrent refreshes started %d fetches", n-1)
		}
		close(release)
		for range 10 {
			if err := <-errs; err != nil {
				t.Errorf("joined refresh: %v", err)
			}
		}
		synctest.Wait()
		if n := src.count(); n != 2 {
			t.Fatalf("%d fetches after the joined refreshes", n)
		}

		// Callers that join a failing attempt all get its category.
		release = block(func() (Download, error) { return Download{}, errSecret })
		errs = join(5)
		synctest.Wait()
		close(release)
		for range 5 {
			wantCategory(t, <-errs, CategoryFetch)
		}
		synctest.Wait()
		if n := src.count(); n != 3 {
			t.Fatalf("%d fetches", n)
		}

		// A refresh during the scheduled poll joins it instead of starting another.
		src.serve(s2)
		time.Sleep(time.Minute) // the retry after the failure
		synctest.Wait()
		s3 := publish(t, 3, time.Now(), "rute")
		release = block(func() (Download, error) { return Download{Manifest: s3.m, Body: src.body(s3.body)}, nil })
		time.Sleep(5 * time.Minute) // the poll after that success starts and blocks
		synctest.Wait()
		n := src.count()
		errs = join(3)
		synctest.Wait()
		close(release)
		for range 3 {
			if err := <-errs; err != nil {
				t.Errorf("refresh joined to the poll: %v", err)
			}
		}
		synctest.Wait()
		if got := src.count(); got != n {
			t.Errorf("refreshes during the poll added %d fetches", got-n)
		}
		if seq, _ := lookup(t, s, "rute"); seq != 3 {
			t.Errorf("sequence %d", seq)
		}
	})
}

func TestFetchTimeout(t *testing.T) {
	s2 := func(t *testing.T) snap { return publish(t, 2, time.Now(), "rute") }
	cases := []struct {
		name    string
		timeout time.Duration
		fetch   func(t *testing.T, src *fake) fetchFunc
	}{
		{"source honours the deadline", 0, func(*testing.T, *fake) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				<-ctx.Done()
				return Download{}, fmt.Errorf("%s: %w", secret, ctx.Err())
			}
		}},
		{"source hides the deadline error", 0, func(*testing.T, *fake) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				<-ctx.Done()
				return Download{}, errSecret
			}
		}},
		{"payload read stalls", 0, func(t *testing.T, src *fake) fetchFunc {
			sn := s2(t)
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(sn.body)
				b.block = ctx
				return Download{Manifest: sn.m, Body: b}, nil
			}
		}},
		{"configured timeout", 3 * time.Second, func(*testing.T, *fake) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				<-ctx.Done()
				return Download{}, ctx.Err()
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src := &fake{}
				t0 := time.Now()
				s1 := publish(t, 1, t0, "rute")
				src.serve(s1)
				s := newStore(t, src, Config{FetchTimeout: tc.timeout})
				run(t, s)
				timeout := cmpOr(tc.timeout, DefaultFetchTimeout)

				time.Sleep(time.Minute)
				src.set(tc.fetch(t, src))
				began := time.Now()
				err := s.Refresh(context.Background())
				if d := time.Since(began); d != timeout {
					t.Errorf("refresh took %v, want %v", d, timeout)
				}
				wantCategory(t, err, CategoryTimeout)
				if strings.Contains(err.Error(), "secret") {
					t.Errorf("error leaks source text: %v", err)
				}
				synctest.Wait()
				now := time.Now()
				wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: t0,
					LastAttempt: now, LastError: CategoryTimeout, ConsecutiveFailures: 1})
				if seq, _ := lookup(t, s, "rute"); seq != 1 {
					t.Errorf("sequence %d", seq)
				}
				// The retry follows a minute after the timed-out attempt ended.
				n := src.count()
				time.Sleep(time.Minute - time.Nanosecond)
				synctest.Wait()
				if src.count() != n {
					t.Error("retried early")
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if src.count() != n+1 {
					t.Error("no retry a minute after the timeout")
				}
			})
		})
	}
}

func cmpOr(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}

func TestWaiterAndLifetimeCancellation(t *testing.T) {
	t.Run("waiter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			src := &fake{}
			src.serve(publish(t, 1, time.Now(), "rute"))
			s := newStore(t, src, Config{})
			run(t, s)

			s2 := publish(t, 2, time.Now(), "rute")
			release := make(chan struct{})
			src.set(func(ctx context.Context, _ Current) (Download, error) {
				select {
				case <-release:
				case <-ctx.Done():
					return Download{}, ctx.Err()
				}
				return Download{Manifest: s2.m, Body: src.body(s2.body)}, nil
			})
			waitCtx, cancelWait := context.WithCancel(context.Background())
			waiter := make(chan error, 1)
			go func() { waiter <- s.Refresh(waitCtx) }()
			other := make(chan error, 1)
			go func() { other <- s.Refresh(context.Background()) }()
			synctest.Wait()

			cancelWait()
			if err := <-waiter; !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled waiter: %v", err)
			}
			deadline, cancelDeadline := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelDeadline()
			began := time.Now()
			if err := s.Refresh(deadline); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) != 2*time.Second {
				t.Fatalf("waiter with a deadline: %v after %v", err, time.Since(began))
			}
			synctest.Wait()
			select {
			case err := <-other:
				t.Fatalf("the fetch ended with the waiters: %v", err)
			default:
			}
			if seq, _ := lookup(t, s, "rute"); seq != 1 {
				t.Fatalf("sequence %d", seq)
			}

			close(release)
			if err := <-other; err != nil {
				t.Fatal(err)
			}
			if seq, _ := lookup(t, s, "rute"); seq != 2 || src.count() != 2 {
				t.Errorf("after the fetch: sequence %d, %d fetches", seq, src.count())
			}
			if err := s.Refresh(waitCtx); !errors.Is(err, context.Canceled) || src.count() != 2 {
				t.Errorf("Refresh with a done context: %v, %d fetches", err, src.count())
			}
		})
	})

	t.Run("lifetime", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			src := &fake{}
			var statuses atomic.Int32
			src.serve(publish(t, 1, time.Now(), "rute"))
			s := newStore(t, src, Config{OnStatus: func(Status) { statuses.Add(1) }})
			stop := run(t, s)

			s2 := publish(t, 2, time.Now(), "rute")
			src.set(func(ctx context.Context, _ Current) (Download, error) {
				<-ctx.Done()
				return Download{Manifest: s2.m, Body: src.body(s2.body)}, ctx.Err()
			})
			waiter := make(chan error, 1)
			go func() { waiter <- s.Refresh(context.Background()) }()
			synctest.Wait()
			before := s.Status()
			stop()
			if err := <-waiter; !errors.Is(err, ErrNotRunning) {
				t.Fatalf("waiter after the lifetime ended: %v", err)
			}
			wantStatus(t, s.Status(), before)
			if statuses.Load() != 1 {
				t.Errorf("OnStatus called %d times; a cancelled attempt must not report", statuses.Load())
			}
			if seq, _ := lookup(t, s, "rute"); seq != 1 {
				t.Errorf("after stop: sequence %d", seq)
			}
			if err := s.Refresh(context.Background()); !errors.Is(err, ErrNotRunning) {
				t.Errorf("Refresh after stop: %v", err)
			}
			n := src.count()
			time.Sleep(time.Hour)
			synctest.Wait()
			if src.count() != n {
				t.Error("fetched after the lifetime ended")
			}
		})
	})

	t.Run("lifetime ends while the source ignores it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			src := &fake{}
			src.serve(publish(t, 1, time.Now(), "rute"))
			s := newStore(t, src, Config{})
			stop := run(t, s)

			s2 := publish(t, 2, time.Now(), "rute")
			release := make(chan struct{})
			src.set(func(context.Context, Current) (Download, error) {
				<-release
				return Download{Manifest: s2.m, Body: src.body(s2.body)}, nil
			})
			waiter := make(chan error, 1)
			go func() { waiter <- s.Refresh(context.Background()) }()
			synctest.Wait()
			stopped := make(chan struct{})
			go func() { stop(); close(stopped) }()
			synctest.Wait()
			close(release)
			<-stopped
			if err := <-waiter; !errors.Is(err, ErrNotRunning) {
				t.Fatalf("waiter: %v", err)
			}
			if seq, _ := lookup(t, s, "rute"); seq != 1 {
				t.Errorf("installed after the lifetime ended: sequence %d", seq)
			}
			if b := src.lastBody(); b.read.Load() != 0 || b.closes.Load() != 1 {
				t.Errorf("late body read %d bytes, closed %d times", b.read.Load(), b.closes.Load())
			}
		})
	})

	// Whether Run starts a requested attempt before its lifetime ends is a race the host cannot observe; both
	// outcomes are driven here directly. A requested attempt that never started, and one that starts after the
	// lifetime ended, report ErrNotRunning without fetching.
	t.Run("lifetime ends with a refresh requested", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			src := &fake{}
			src.serve(publish(t, 1, time.Now(), "rute"))
			s := newStore(t, src, Config{})
			s.mu.Lock()
			s.running = true
			s.mu.Unlock()

			waiter := make(chan error, 1)
			go func() { waiter <- s.Refresh(context.Background()) }()
			synctest.Wait()
			s.stop()
			if err := <-waiter; !errors.Is(err, ErrNotRunning) {
				t.Fatalf("requested attempt that never started: %v", err)
			}
			if err := s.Refresh(context.Background()); !errors.Is(err, ErrNotRunning) {
				t.Fatalf("Refresh after stop: %v", err)
			}

			s.mu.Lock()
			s.running = true
			s.mu.Unlock()
			go func() { waiter <- s.Refresh(context.Background()) }()
			synctest.Wait()
			ended, cancel := context.WithCancel(context.Background())
			cancel()
			if s.attempt(ended) {
				t.Error("an attempt after the lifetime ended succeeded")
			}
			if err := <-waiter; !errors.Is(err, ErrNotRunning) {
				t.Fatalf("attempt started after the lifetime ended: %v", err)
			}
			s.stop()
			if n := src.count(); n != 0 {
				t.Errorf("%d fetches", n)
			}
			wantStatus(t, s.Status(), Status{LastError: CategoryNone})
		})
	})
}

func TestErrorCategories(t *testing.T) {
	newer := func(t *testing.T) snap { return publish(t, 8, time.Now(), "rute") }
	cases := []struct {
		name     string
		category Category
		sentinel error
		fetch    func(t *testing.T, src *fake, installed snap) fetchFunc
	}{
		{"source error", CategoryFetch, nil, func(*testing.T, *fake, snap) fetchFunc {
			return func(context.Context, Current) (Download, error) { return Download{}, errSecret }
		}},
		{"payload read error", CategoryFetch, nil, func(t *testing.T, src *fake, _ snap) fetchFunc {
			sn := newer(t)
			return func(context.Context, Current) (Download, error) {
				b := src.body(sn.body)
				b.fail = errSecret
				return Download{Manifest: sn.m, Body: b}, nil
			}
		}},
		{"timeout", CategoryTimeout, nil, func(*testing.T, *fake, snap) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				<-ctx.Done()
				return Download{}, errSecret
			}
		}},
		{"manifest without a body", CategoryInvalidDownload, nil, func(t *testing.T, _ *fake, _ snap) fetchFunc {
			sn := newer(t)
			return func(context.Context, Current) (Download, error) { return Download{Manifest: sn.m}, nil }
		}},
		{"unchanged naming another manifest", CategoryInvalidDownload, nil, func(t *testing.T, _ *fake, _ snap) fetchFunc {
			sn := newer(t)
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: sn.m, Unchanged: true}, nil
			}
		}},
		{"unchanged with another object key", CategoryInvalidDownload, nil, func(_ *testing.T, _ *fake, in snap) fetchFunc {
			m := in.m
			m.Object = "internal/v1/snapshots/elsewhere.json"
			return func(context.Context, Current) (Download, error) { return Download{Manifest: m, Unchanged: true}, nil }
		}},
		{"unchanged with a capability", CategoryInvalidDownload, nil, func(_ *testing.T, _ *fake, in snap) fetchFunc {
			m := in.m
			m.RequiredCapabilities = []string{"x"}
			return func(context.Context, Current) (Download, error) { return Download{Manifest: m, Unchanged: true}, nil }
		}},
		{"unchanged with a body", CategoryInvalidDownload, nil, func(_ *testing.T, src *fake, in snap) fetchFunc {
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: in.m, Body: src.body(in.body), Unchanged: true}, nil
			}
		}},
		{"invalid snapshot", CategoryInvalidSnapshot, runatal.ErrInvalidSnapshot, func(t *testing.T, src *fake, _ snap) fetchFunc {
			sn := newer(t)
			sn.m.Bytes++
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: sn.m, Body: src.body(sn.body)}, nil
			}
		}},
		{"unsupported version", CategoryUnsupportedVersion, runatal.ErrUnsupportedVersion, func(t *testing.T, src *fake, _ snap) fetchFunc {
			p := payload(8, time.Now(), "rute")
			p["normalizationVersion"] = "nfkc-v9"
			sn := snapOf(t, p)
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: sn.m, Body: src.body(sn.body)}, nil
			}
		}},
		{"edition mismatch", CategoryEditionMismatch, runatal.ErrEditionMismatch, func(t *testing.T, src *fake, _ snap) fetchFunc {
			sn := newer(t)
			sn.m.Edition = runatal.EditionPartner
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: sn.m, Body: src.body(sn.body)}, nil
			}
		}},
		{"rollback", CategoryRollback, nil, func(t *testing.T, src *fake, in snap) fetchFunc {
			sn := publish(t, in.m.Sequence-1, time.Now(), "rute")
			return func(context.Context, Current) (Download, error) {
				return Download{Manifest: sn.m, Body: src.body(sn.body)}, nil
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src := &fake{}
				installed := publish(t, 7, time.Now(), "rute")
				src.serve(installed)
				s := newStore(t, src, Config{})
				run(t, s)

				src.set(tc.fetch(t, src, installed))
				err := s.Refresh(context.Background())
				synctest.Wait()
				wantCategory(t, err, tc.category)
				if tc.sentinel != nil && !errors.Is(err, tc.sentinel) {
					t.Errorf("errors.Is(%v, %v) = false", err, tc.sentinel)
				}
				for _, sentinel := range []error{runatal.ErrInvalidSnapshot, runatal.ErrUnsupportedVersion,
					runatal.ErrEditionMismatch, errSecret, context.DeadlineExceeded} {
					if sentinel != tc.sentinel && errors.Is(err, sentinel) {
						t.Errorf("error also matches %v", sentinel)
					}
				}
				st := s.Status()
				if st.LastError != tc.category || st.ConsecutiveFailures != 1 || st.Current != installed.current() {
					t.Errorf("status %+v", st)
				}
				text := fmt.Sprintf("%v %+v %#v", err, st, st)
				for _, leak := range []string{"secret", "gs://", "token", "rute", "revisjon", "snapshots/"} {
					if strings.Contains(text, leak) {
						t.Errorf("error or status contains %q: %s", leak, text)
					}
				}
				if want := "runatal/refresh: attempt failed: " + string(tc.category); err.Error() != want {
					t.Errorf("error text %q, want %q", err.Error(), want)
				}
			})
		})
	}
}

func TestBodyAlwaysClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s1 := publish(t, 1, t0, "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		run(t, s)

		s2 := publish(t, 2, time.Now(), "rute")
		partner := payload(3, t0, "rute")
		partner["edition"] = "partner"
		major := publish(t, 3, t0, "rute")
		major.m.SchemaMajor = 2
		corrupt := publish(t, 3, t0, "rute")
		corrupt.body = slices.Clone(corrupt.body)
		corrupt.body[0] = '['
		with := func(sn snap, edit func(*body, context.Context), unchanged bool, err error) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(sn.body)
				if edit != nil {
					edit(b, ctx)
				}
				return Download{Manifest: sn.m, Body: b, Unchanged: unchanged}, err
			}
		}
		paths := []struct {
			name     string
			fetch    fetchFunc
			category Category
			read     bool
		}{
			{"fetch error with a body", with(s2, nil, false, errSecret), CategoryFetch, false},
			{"unchanged with a body", with(s1, nil, true, nil), CategoryInvalidDownload, false},
			{"identical manifest", with(s1, nil, false, nil), CategoryNone, false},
			{"rollback", with(publish(t, 1, t0, "linje"), nil, false, nil), CategoryRollback, false},
			{"edition mismatch", with(snapOf(t, partner), nil, false, nil), CategoryEditionMismatch, false},
			{"unsupported version", with(major, nil, false, nil), CategoryUnsupportedVersion, false},
			{"invalid payload", with(corrupt, nil, false, nil), CategoryInvalidSnapshot, true},
			{"read error", with(s2, func(b *body, _ context.Context) { b.fail = errSecret }, false, nil), CategoryFetch, false},
			{"stalled read", with(s2, func(b *body, ctx context.Context) { b.block = ctx }, false, nil), CategoryTimeout, false},
			{"install", with(s2, nil, false, nil), CategoryNone, true},
		}
		for _, p := range paths {
			src.set(p.fetch)
			err := refresh(t, s)
			if p.category == CategoryNone {
				if err != nil {
					t.Errorf("%s: %v", p.name, err)
				}
			} else {
				wantCategory(t, err, p.category)
			}
			b := src.lastBody()
			if c := b.closes.Load(); c != 1 {
				t.Errorf("%s: body closed %d times", p.name, c)
			}
			if read := b.read.Load() > 0; read != p.read {
				t.Errorf("%s: body read = %v, want %v", p.name, read, p.read)
			}
		}
		if st := s.Status(); st.Current != s2.current() {
			t.Errorf("status %+v", st)
		}
	})
}

func TestCallbackOutsideLocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.fail(errSecret)
		var (
			s   *Store
			mu  sync.Mutex
			got []Status
		)
		onStatus := func(st Status) {
			if !s.mu.TryLock() {
				t.Error("OnStatus called with the store lock held")
				return // the calls below would deadlock on the held lock
			}
			s.mu.Unlock()
			if err := s.Run(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
				t.Errorf("Run from OnStatus: %v", err)
			}
			if now := s.Status(); now != st {
				t.Errorf("OnStatus got %+v, Status is %+v", st, now)
			}
			_, _ = s.Lookup(runatal.Query{Term: "rute"})
			mu.Lock()
			got = append(got, st)
			mu.Unlock()
		}
		s = newStore(t, src, Config{OnStatus: onStatus})
		stop := run(t, s)

		s1 := publish(t, 1, time.Now(), "rute")
		src.serve(s1)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if err := refresh(t, s); err != nil { // unchanged
			t.Fatal(err)
		}
		stop()
		mu.Lock()
		defer mu.Unlock()
		want := []Category{CategoryFetch, CategoryNone, CategoryNone}
		if len(got) != len(want) {
			t.Fatalf("OnStatus called %d times: %+v", len(got), got)
		}
		for i, st := range got {
			if st.LastError != want[i] {
				t.Errorf("call %d: %+v", i, st)
			}
		}
		if got[1].Current != s1.current() || got[0].Current != (Current{}) {
			t.Errorf("statuses %+v", got)
		}
	})
}

func TestInitialEngine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		t0 := time.Now()
		s5 := publish(t, 5, t0, "rute")
		s := newStore(t, src, Config{Initial: s5.engine(t)})
		if seq, _ := lookup(t, s, "rute"); seq != 5 {
			t.Fatalf("initial engine before Run: sequence %d", seq)
		}
		wantStatus(t, s.Status(), Status{Current: s5.current(), PublishedAt: t0, LastError: CategoryNone})

		m := s5.m
		m.RequiredCapabilities = nil
		src.set(func(context.Context, Current) (Download, error) { return Download{Manifest: m, Unchanged: true}, nil })
		run(t, s)
		if cur := src.lastCall(); cur != s5.current() {
			t.Errorf("first Fetch got %+v, want the initial identity", cur)
		}
		wantStatus(t, s.Status(), Status{Current: s5.current(), PublishedAt: t0, LastSuccess: t0, LastAttempt: t0,
			LastError: CategoryNone})

		src.serve(publish(t, 4, time.Now(), "rute"))
		wantCategory(t, refresh(t, s), CategoryRollback)
		src.serve(publish(t, 6, time.Now(), "rute"))
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if seq, _ := lookup(t, s, "rute"); seq != 6 {
			t.Errorf("sequence %d", seq)
		}
	})
}

func TestEveryResultFromOneRevision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s := newStore(t, src, Config{})
		run(t, s)

		var done atomic.Bool
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for !done.Load() {
					res, err := s.Lookup(runatal.Query{Term: "rute"})
					if err != nil {
						t.Errorf("Lookup: %v", err)
						return
					}
					want := revision(res.Snapshot.Sequence)
					for _, c := range slices.Concat(res.Candidates, res.Alternatives) {
						if c.Definition != want {
							t.Errorf("snapshot %d returned %q", res.Snapshot.Sequence, c.Definition)
							return
						}
					}
					if len(res.Candidates) != 2 {
						t.Errorf("snapshot %d: %d candidates", res.Snapshot.Sequence, len(res.Candidates))
						return
					}
				}
			})
		}
		for seq := int64(2); seq <= 40; seq++ {
			src.serve(publish(t, seq, time.Now(), "rute"))
			if err := s.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		done.Store(true)
		wg.Wait()
		if seq, _ := lookup(t, s, "rute"); seq != 40 {
			t.Errorf("final sequence %d", seq)
		}
	})
}

// TestSuccessAfterDeadlineIsTimeout covers an attempt that would succeed but completes only as its deadline passes:
// every read and close returns promptly when the context ends, yet the result arrives too late. It must fail with
// CategoryTimeout, keep the previous engine and successful-check time, and retry after RetryInterval.
func TestSuccessAfterDeadlineIsTimeout(t *testing.T) {
	cases := []struct {
		name string
		// next returns the late download; installed is the snapshot already in the store.
		next     func(src *fake, installed, newer snap) fetchFunc
		read     bool // the body is read (in full)
		timedOut bool
	}{
		{"replacement read in full at the deadline", func(src *fake, _, newer snap) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(newer.body)
				b.wake = ctx
				return Download{Manifest: newer.m, Body: b}, nil
			}
		}, true, true},
		{"replacement whose close ends at the deadline", func(src *fake, _, newer snap) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(newer.body)
				b.holdClose = ctx
				return Download{Manifest: newer.m, Body: b}, nil
			}
		}, true, true},
		{"unchanged whose close ends at the deadline", func(src *fake, installed, _ snap) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(installed.body)
				b.holdClose = ctx
				return Download{Manifest: installed.m, Body: b}, nil
			}
		}, false, true},
		// Control: an unchanged check never reads the body, so the late reader cannot delay it.
		{"unchanged with the late reader", func(src *fake, installed, _ snap) fetchFunc {
			return func(ctx context.Context, _ Current) (Download, error) {
				b := src.body(installed.body)
				b.wake = ctx
				return Download{Manifest: installed.m, Body: b}, nil
			}
		}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src := &fake{}
				t0 := time.Now()
				s1 := publish(t, 1, t0, "rute")
				s2 := publish(t, 2, t0, "rute")
				var (
					mu   sync.Mutex
					last Status
				)
				s := newStore(t, src, Config{FetchTimeout: time.Second, OnStatus: func(st Status) {
					mu.Lock()
					last = st
					mu.Unlock()
				}})
				src.serve(s1)
				run(t, s)
				installed := s.state.Load().engine

				time.Sleep(time.Minute)
				src.set(tc.next(src, s1, s2))
				began := time.Now()
				err := refresh(t, s)
				took := time.Since(began)
				b := src.lastBody()
				if c := b.closes.Load(); c != 1 {
					t.Errorf("body closed %d times", c)
				}
				want := int64(0)
				if tc.read {
					want = b.r.Size()
				}
				if read := b.read.Load(); read != want {
					t.Errorf("body read %d bytes, want %d", read, want)
				}
				if !tc.timedOut {
					if err != nil || took != 0 {
						t.Fatalf("control: %v after %v", err, took)
					}
					return
				}
				if took != time.Second {
					t.Errorf("attempt took %v, want the 1 s timeout", took)
				}
				wantCategory(t, err, CategoryTimeout)
				end := time.Now()
				wantStatus(t, s.Status(), Status{Current: s1.current(), PublishedAt: t0, LastSuccess: t0,
					LastAttempt: end, LastError: CategoryTimeout, ConsecutiveFailures: 1})
				if s.state.Load().engine != installed {
					t.Error("the late attempt replaced the engine")
				}
				mu.Lock()
				if last.LastError != CategoryTimeout {
					t.Errorf("OnStatus reported %+v", last)
				}
				mu.Unlock()

				// The retry interval, not the poll interval, follows the timeout.
				src.serve(s2)
				n := src.count()
				time.Sleep(time.Minute - time.Nanosecond)
				synctest.Wait()
				if src.count() != n {
					t.Fatal("retried before RetryInterval")
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if st := s.Status(); src.count() != n+1 || st.Current != s2.current() || !st.LastSuccess.Equal(end.Add(time.Minute)) {
					t.Errorf("retry at +1 min: %d fetches, status %+v", src.count()-n, st)
				}
			})
		})
	}
}
