package refresh

import (
	"errors"
	"time"

	"github.com/entur/go-runatal"
)

// Lifecycle and configuration errors.
var (
	// ErrInvalidConfig reports a Config that NewStore cannot accept, or a nil Source.
	ErrInvalidConfig = errors.New("runatal/refresh: invalid config")
	// ErrAlreadyRunning reports a call to Run while another Run of the same store is active.
	ErrAlreadyRunning = errors.New("runatal/refresh: store is already running")
	// ErrNotRunning reports a Refresh while Run is not active, or one whose Run stopped before the attempt ended.
	ErrNotRunning = errors.New("runatal/refresh: store is not running")
)

// Category classifies the outcome of an attempt. The set is fixed, so a value is safe as a metric label.
type Category string

// Categories.
const (
	// CategoryNone: the last attempt succeeded, or none has completed.
	CategoryNone Category = "none"
	// CategoryFetch: the Source returned an error, or the payload could not be read.
	CategoryFetch Category = "fetch"
	// CategoryTimeout: the attempt's FetchTimeout ended before it completed, whatever the Source or the read
	// reported, even when the download was valid. The previous engine is kept.
	CategoryTimeout Category = "timeout"
	// CategoryInvalidDownload: the Source broke the Download contract: Unchanged before any install, Unchanged
	// naming another manifest, Unchanged with a Body, or a manifest without a Body.
	CategoryInvalidDownload Category = "invalid-download"
	// CategoryInvalidSnapshot: the manifest or payload violates the snapshot contract ([runatal.ErrInvalidSnapshot]),
	// including a partner payload with a fact whose provenance is not permitted ([runatal.ErrPartnerProvenance]).
	CategoryInvalidSnapshot Category = "invalid-snapshot"
	// CategoryUnsupportedVersion: an unknown schema major, required capability or profile
	// ([runatal.ErrUnsupportedVersion]).
	CategoryUnsupportedVersion Category = "unsupported-version"
	// CategoryEditionMismatch: the snapshot's edition does not match the view ([runatal.ErrEditionMismatch]).
	CategoryEditionMismatch Category = "edition-mismatch"
	// CategoryRollback: a manifest of the installed edition and schema major with a lower sequence, or with the
	// installed sequence and a different manifest (digest or any other field).
	CategoryRollback Category = "rollback"
)

// Error is a failed attempt as Refresh reports it. It names only the attempt's Category: no Source error text,
// payload excerpt or source metadata.
type Error struct {
	Category Category
}

// Error returns a fixed message naming the category.
func (e *Error) Error() string { return "runatal/refresh: attempt failed: " + string(e.Category) }

// Unwrap returns the runatal sentinel error that matches the category, if any, so that
// errors.Is(err, runatal.ErrInvalidSnapshot) and the like work. It never returns the underlying error.
func (e *Error) Unwrap() error {
	switch e.Category {
	case CategoryInvalidSnapshot:
		return runatal.ErrInvalidSnapshot
	case CategoryUnsupportedVersion:
		return runatal.ErrUnsupportedVersion
	case CategoryEditionMismatch:
		return runatal.ErrEditionMismatch
	default:
		return nil
	}
}

// Status describes the installed snapshot and the most recent attempts. It holds no error text.
type Status struct {
	// Current identifies the installed snapshot; the zero value before any install.
	Current Current `json:"current"`
	// PublishedAt is the installed payload's publication time; zero before any install. An unchanged check never
	// advances it.
	PublishedAt time.Time `json:"publishedAt,omitzero"`
	// LastSuccess is when the last successful check ended: an install or a verified unchanged manifest. Zero until
	// the first one. Config.Initial does not count as a check.
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	// LastAttempt is when the last completed attempt ended, successful or not. Zero until the first one.
	LastAttempt time.Time `json:"lastAttempt,omitzero"`
	// LastError is the last completed attempt's category: CategoryNone after a success or before any attempt.
	LastError Category `json:"lastError"`
	// ConsecutiveFailures counts the failed attempts since the last success.
	ConsecutiveFailures int `json:"consecutiveFailures"`
	// Stale reports that the installed payload was published more than StaleAfter before the Status was taken.
	// It is false before any install. A stale snapshot is still served.
	Stale bool `json:"stale"`
}
