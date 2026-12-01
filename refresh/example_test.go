package refresh_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
)

// payload is a tiny internal-edition snapshot: one concept, «linje», that customer service also calls «rute».
const payload = `{
  "schemaMajor": 1, "schemaMinor": 0, "requiredCapabilities": [], "edition": "internal", "sequence": 42,
  "publishedAt": "2026-11-30T06:00:00Z",
  "rulesVersion": "prototype-v1", "normalizationVersion": "nfc-casefold-v1", "weightPolicyVersion": "tiebreak-v1",
  "sources": [{"id": "src-ordbok", "title": "Enturs ordbok"}],
  "perspectives": [{"id": "customer-service", "addressWith": "preferredTerm"}],
  "schemes": [{"id": "pt"}],
  "concepts": [{
    "id": "line", "scheme": "pt", "sourceIDs": ["src-ordbok"], "renderingMode": "preferredTerm",
    "preferredLabels": [{"id": "line-nb", "form": "linje", "language": "nb"}],
    "labels": [{"id": "line-rute", "form": "rute", "language": "nb", "kind": "alternative",
                "perspectives": ["customer-service"]}],
    "definitions": [{"language": "nb", "text": "En navngitt rute som avganger kjører etter."}]
  }]
}`

// bucket stands in for a host's transport adapter. A real one reads the manifest object with the host's own
// authenticated storage client, bounded, decodes it with runatal.DecodeManifest, and opens the payload object it
// names with the same context.
type bucket struct {
	manifest []byte
	payload  []byte
}

func newBucket() bucket {
	sum := sha256.Sum256([]byte(payload))
	manifest := fmt.Sprintf(`{"schemaMajor": 1, "schemaMinor": 0, "requiredCapabilities": [], "edition": "internal",
		"sequence": 42, "object": "internal/v1/snapshots/42.json", "bytes": %d, "sha256": %q,
		"publishedAt": "2026-11-30T06:00:00Z"}`, len(payload), hex.EncodeToString(sum[:]))
	return bucket{manifest: []byte(manifest), payload: []byte(payload)}
}

func (b bucket) Fetch(_ context.Context, current refresh.Current) (refresh.Download, error) {
	m, err := runatal.DecodeManifest(bytes.NewReader(b.manifest))
	if err != nil {
		return refresh.Download{}, err
	}
	if m.Edition == current.Edition && m.Sequence == current.Sequence && m.SHA256 == current.SHA256 {
		return refresh.Download{Manifest: m, Unchanged: true}, nil
	}
	return refresh.Download{Manifest: m, Body: io.NopCloser(bytes.NewReader(b.payload))}, nil
}

// Example wires a store to a source the way an internal host would: create it at startup, run it for the
// server's lifetime, and answer lookups from it.
func Example() {
	attempts := make(chan refresh.Status, 1)
	store, err := refresh.NewStore(newBucket(), refresh.Config{
		View: runatal.InternalView,
		OnStatus: func(st refresh.Status) {
			// A host logs the category and exports metrics here. This example only waits for the first attempt.
			select {
			case attempts <- st:
			default:
			}
		},
	})
	if err != nil {
		fmt.Println(err)
		return
	}

	query := runatal.Query{Term: "rute", Sender: "customer-service"}
	_, err = store.Lookup(query)
	fmt.Println("before the first fetch, unavailable:", errors.Is(err, runatal.ErrUnavailable))

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- store.Run(ctx) }()
	st := <-attempts
	fmt.Println("installed sequence", st.Current.Sequence, "last error:", st.LastError)

	res, err := store.Lookup(query)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(res.Candidates[0].Text, res.Candidates[0].Confidence.Level)

	stop()
	if err := <-done; err != nil {
		fmt.Println(err)
	}
	_, err = store.Lookup(query)
	fmt.Println("after Run returned, still readable:", err == nil)
	// Output:
	// before the first fetch, unavailable: true
	// installed sequence 42 last error: none
	// Linje (rute) medium
	// after Run returned, still readable: true
}
