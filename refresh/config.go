package refresh

import (
	"fmt"
	"time"

	"github.com/entur/go-runatal"
)

// Defaults for the zero duration fields of [Config] (doc/contract.adoc, "Refresh").
const (
	DefaultPollInterval  = 5 * time.Minute
	DefaultRetryInterval = time.Minute
	DefaultFetchTimeout  = 10 * time.Second
	DefaultStaleAfter    = 24 * time.Hour
)

// Bounds for the nonzero Config durations. minDuration catches a bare integer (nanoseconds) written where seconds
// or minutes were meant. maxInterval keeps every jittered wait (at most 110 % of its interval) positive and far from
// time.Duration's limit; it also bounds FetchTimeout. StaleAfter is a reporting threshold only, so it may be longer.
const (
	minDuration   = time.Second
	maxInterval   = 7 * 24 * time.Hour
	maxStaleAfter = 30 * 24 * time.Hour
)

// Config configures a [Store]. View is required. Every duration is either zero, which selects its documented
// default, or between one second and its maximum, inclusive: 7 days for PollInterval, RetryInterval and
// FetchTimeout, 30 days for StaleAfter. NewStore rejects any other value.
type Config struct {
	// View is the view the store builds engines for, as in [runatal.LoadOptions]. Required.
	View runatal.View
	// PollInterval is the wait after a successful check before the next attempt. Default 5 minutes; 1 second to
	// 7 days.
	PollInterval time.Duration
	// RetryInterval is the wait after a failed attempt before the next one. Default 1 minute; 1 second to 7 days.
	RetryInterval time.Duration
	// FetchTimeout bounds one attempt: the fetch, the payload read and the build. The context given to
	// [Source.Fetch] ends after it, and an attempt that has not completed by then fails with CategoryTimeout, even
	// when the download was valid. Default 10 seconds; 1 second to 7 days.
	FetchTimeout time.Duration
	// StaleAfter is the payload age, measured from its publishedAt, after which [Status] reports Stale. Staleness
	// is a flag only; nothing is evicted. Default 24 hours; 1 second to 30 days.
	StaleAfter time.Duration
	// Initial, when set, is served from the start, before any fetch, as the installed snapshot. It must come from
	// [runatal.Load] with this View. A newer valid snapshot replaces it; an older one is a rollback.
	Initial *runatal.Engine
	// OnStatus, when set, is called with the new Status after every completed attempt (not after one cut short
	// because Run stopped). It runs on Run's goroutine with no lock held; it should return promptly and must not
	// wait for Refresh, which would wait for Run.
	OnStatus func(Status)
}

// validated returns c with its defaults applied, or an error wrapping ErrInvalidConfig.
func (c *Config) validated() (Config, error) {
	out := *c
	edition, err := c.View.Edition()
	if err != nil {
		return Config{}, fmt.Errorf("%w: view: %w", ErrInvalidConfig, err)
	}
	for _, d := range []struct {
		name string
		val  *time.Duration
		def  time.Duration
		max  time.Duration
	}{
		{"PollInterval", &out.PollInterval, DefaultPollInterval, maxInterval},
		{"RetryInterval", &out.RetryInterval, DefaultRetryInterval, maxInterval},
		{"FetchTimeout", &out.FetchTimeout, DefaultFetchTimeout, maxInterval},
		{"StaleAfter", &out.StaleAfter, DefaultStaleAfter, maxStaleAfter},
	} {
		switch {
		case *d.val == 0:
			*d.val = d.def
		case *d.val < minDuration || *d.val > d.max:
			return Config{}, fmt.Errorf("%w: %s is %v; use zero for the default or %v to %v",
				ErrInvalidConfig, d.name, *d.val, minDuration, d.max)
		}
	}
	if c.Initial != nil {
		if m := c.Initial.Metadata(); m.View != c.View || m.Edition != edition {
			return Config{}, fmt.Errorf("%w: Initial engine was not loaded for view %s", ErrInvalidConfig, c.View)
		}
	}
	return out, nil
}
