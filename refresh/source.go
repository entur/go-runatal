package refresh

import (
	"context"
	"io"

	"github.com/entur/go-runatal"
)

// Source fetches the published snapshot of the store's edition. It is the transport boundary: an implementation
// reads a fixed manifest location (bounded, decoded with [runatal.DecodeManifest]) and opens the payload the
// manifest names. The store validates everything a Source returns, so a Source cannot install unvalidated data.
type Source interface {
	// Fetch returns the current publication. current identifies the installed snapshot (the zero value before any
	// install), so the Source may answer Unchanged instead of opening the payload again.
	//
	// ctx carries the store's lifetime and its fetch timeout. Fetch, and every read from the returned Body, must
	// end when ctx ends: the store enforces its timeout only through ctx.
	Fetch(ctx context.Context, current Current) (Download, error)
}

// Current identifies the installed snapshot by its manifest's edition, sequence and SHA-256. It is the zero value
// before any snapshot is installed.
type Current struct {
	Edition  runatal.Edition `json:"edition,omitempty"`
	Sequence int64           `json:"sequence,omitempty"`
	SHA256   string          `json:"sha256,omitempty"`
}

// Download is the outcome of one Fetch: either Unchanged with the installed manifest and no Body, or a manifest
// with the payload it names. Any other combination is rejected as [CategoryInvalidDownload].
type Download struct {
	// Manifest is the published manifest. With Unchanged it must equal the installed manifest exactly.
	Manifest runatal.Manifest
	// Body is the payload that Manifest names. The store closes a non-nil Body on every path, including when Fetch
	// also returns an error or Unchanged is set.
	Body io.ReadCloser
	// Unchanged reports that the published manifest is the installed one, so no payload was opened. It is invalid
	// before any snapshot is installed.
	Unchanged bool
}
