package refresh

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/entur/go-runatal"
)

func TestJitterBounds(t *testing.T) {
	for _, d := range []time.Duration{DefaultPollInterval, DefaultRetryInterval, time.Second, 7*time.Second + 3} {
		lo, hi := d-d/10, d+d/10
		if got := jitter(d, func(int64) int64 { return 0 }); got != lo {
			t.Errorf("%v, lowest draw: %v, want %v", d, got, lo)
		}
		if got := jitter(d, func(n int64) int64 { return n - 1 }); got != hi {
			t.Errorf("%v, highest draw: %v, want %v", d, got, hi)
		}
		if got := jitter(d, exact); got != d {
			t.Errorf("%v, middle draw: %v", d, got)
		}
		distinct := map[time.Duration]bool{}
		for range 10_000 {
			got := jitter(d, randInt64N)
			if got < lo || got > hi {
				t.Fatalf("%v: %v outside [%v, %v]", d, got, lo, hi)
			}
			distinct[got] = true
		}
		if len(distinct) < 100 {
			t.Errorf("%v: only %d distinct waits in 10,000 draws", d, len(distinct))
		}
	}
	if got := jitter(5, randInt64N); got != 5 {
		t.Errorf("a wait too short to spread changed: %v", got)
	}
}

// TestPollSchedule observes the real jitter source on the bubble clock: the immediate first attempt, polls 5 min
// ± 10 % apart after successes and retries 1 min ± 10 % apart after failures.
func TestPollSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s, err := NewStore(src, Config{View: runatal.InternalView})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { src.checkClosed(t) })
		t0 := time.Now()
		run(t, s)
		if times := src.fetchTimes(); len(times) != 1 || !times[0].Equal(t0) {
			t.Fatalf("first attempt at %v", times)
		}
		check := func(name string, from int, lo, hi time.Duration) {
			t.Helper()
			times := src.fetchTimes()[from:]
			distinct := map[time.Duration]bool{}
			for i := 1; i < len(times); i++ {
				d := times[i].Sub(times[i-1])
				if d < lo || d > hi {
					t.Errorf("%s: wait %v outside [%v, %v]", name, d, lo, hi)
				}
				distinct[d] = true
			}
			if len(times) < 50 || len(distinct) < 10 {
				t.Errorf("%s: %d attempts, %d distinct waits", name, len(times), len(distinct))
			}
		}
		time.Sleep(10 * time.Hour)
		synctest.Wait()
		check("polls", 0, 270*time.Second, 330*time.Second)

		n := len(src.fetchTimes())
		src.fail(errSecret)
		time.Sleep(6 * time.Minute) // the next poll fails
		synctest.Wait()
		from := len(src.fetchTimes()) - 1
		if from < n {
			t.Fatal("no failed poll")
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		check("retries", from, 54*time.Second, 66*time.Second)
	})
}

// TestManualRefreshRestartsTheWait checks the deterministic schedule: a refresh restarts the poll wait, and custom
// intervals apply.
func TestManualRefreshRestartsTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		src.serve(publish(t, 1, time.Now(), "rute"))
		s := newStore(t, src, Config{PollInterval: 2 * time.Minute, RetryInterval: 30 * time.Second})
		t0 := time.Now()
		run(t, s)
		time.Sleep(90 * time.Second)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		src.fail(errSecret)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		time.Sleep(30 * time.Second)
		synctest.Wait()
		var got []time.Duration
		for _, at := range src.fetchTimes() {
			got = append(got, at.Sub(t0))
		}
		want := []time.Duration{0, 90 * time.Second, 210 * time.Second, 330 * time.Second, 360 * time.Second}
		if !slices.Equal(got, want) {
			t.Errorf("attempts at %v, want %v", got, want)
		}
	})
}

// TestLongestIntervals checks the 7-day maximum for PollInterval and RetryInterval: every jittered wait stays
// positive and within ±10 %, and the store waits exactly that long at the lowest and the highest draw.
func TestLongestIntervals(t *testing.T) {
	const week = 7 * 24 * time.Hour
	lo, hi := week-week/10, week+week/10
	if got := jitter(week, func(int64) int64 { return 0 }); got != lo || got <= 0 {
		t.Errorf("lowest draw: %v, want %v", got, lo)
	}
	if got := jitter(week, func(n int64) int64 { return n - 1 }); got != hi || got <= 0 {
		t.Errorf("highest draw: %v, want %v", got, hi)
	}
	for _, draw := range []struct {
		name string
		f    func(int64) int64
		want time.Duration
	}{{"lowest", func(int64) int64 { return 0 }, lo}, {"highest", func(n int64) int64 { return n - 1 }, hi}} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s draw, failing %v", draw.name, fail), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					src := &fake{}
					if fail {
						src.fail(errSecret)
					} else {
						src.serve(publish(t, 1, time.Now(), "rute"))
					}
					s := newStore(t, src, Config{PollInterval: week, RetryInterval: week})
					s.randN = draw.f
					t0 := time.Now()
					run(t, s)
					time.Sleep(draw.want - time.Nanosecond)
					synctest.Wait()
					if n := src.count(); n != 1 {
						t.Fatalf("%d attempts before %v", n, draw.want)
					}
					time.Sleep(time.Nanosecond)
					synctest.Wait()
					times := src.fetchTimes()
					if len(times) != 2 || times[1].Sub(t0) != draw.want {
						t.Errorf("attempts at %v, want the second at %v", times, draw.want)
					}
				})
			})
		}
	}
}
