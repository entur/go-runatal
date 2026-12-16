package catalog

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
)

// Store binds a refresh.Source and miss writer to one edition. The host owns Client.
type Store struct {
	Client  *firestore.Client
	Edition runatal.Edition
}

// Fetch reads the manifest first. The payload slot can be replaced between
// calls, so the second read uses the first document's read time.
func (s Store) Fetch(ctx context.Context, current refresh.Current) (refresh.Download, error) {
	if s.Edition != runatal.EditionInternal && s.Edition != runatal.EditionPartner {
		return refresh.Download{}, runatal.ErrInvalidInput
	}
	doc, err := s.Client.Collection("editions").Doc(string(s.Edition)).Get(ctx)
	if err != nil {
		return refresh.Download{}, err
	}
	raw, _ := doc.Data()["manifest"].([]byte)
	d, err := s.manifest(raw, current)
	if err != nil || d.Unchanged {
		return d, err
	}
	if doc.ReadTime.IsZero() {
		return refresh.Download{}, errors.New("missing manifest read time")
	}
	payload, err := s.Client.Collection("payloads").Doc(string(s.Edition)).
		WithReadOptions(firestore.ReadTime(doc.ReadTime)).Get(ctx)
	if err != nil {
		return refresh.Download{}, err
	}
	compressed, _ := payload.Data()["gzip"].([]byte)
	body, err := openPayload(ctx, compressed, d.Manifest.Bytes)
	if err != nil {
		return refresh.Download{}, err
	}
	d.Body = body
	return d, nil
}

func (s Store) manifest(raw []byte, current refresh.Current) (refresh.Download, error) {
	m, err := runatal.DecodeManifest(bytes.NewReader(raw))
	if err != nil {
		return refresh.Download{}, err
	}
	if m.Edition != s.Edition {
		return refresh.Download{}, runatal.ErrEditionMismatch
	}
	key, err := runatal.SnapshotKey(s.Edition, m.SHA256)
	if err != nil || m.Object != key {
		return refresh.Download{}, fmt.Errorf("%w: unexpected snapshot key", runatal.ErrInvalidSnapshot)
	}
	id := refresh.Current{Edition: m.Edition, Sequence: m.Sequence, SHA256: m.SHA256}
	return refresh.Download{Manifest: m, Unchanged: current == id}, nil
}

type payloadBody struct {
	ctx    context.Context
	reader io.Reader
	io.Closer
}

func openPayload(ctx context.Context, compressed []byte, size int64) (*payloadBody, error) {
	z, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	return &payloadBody{ctx, io.LimitReader(z, size+1), z}, nil
}

func (b *payloadBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.reader.Read(p)
}

// WriteMiss stores one lookup occurrence, with expiry 80 days after lookup.
func (s Store) WriteMiss(ctx context.Context, m runatal.Miss) error {
	if m.Edition != s.Edition || (s.Edition != runatal.EditionInternal && s.Edition != runatal.EditionPartner) {
		return runatal.ErrEditionMismatch
	}
	fields := map[string]any{
		"at": m.At.UTC(), "normalizedTerm": m.NormalizedTerm,
		"edition": string(m.Edition), "sequence": m.Sequence, "normalizationVersion": m.NormalizationVersion,
		"expireAt": m.At.UTC().Add(80 * 24 * time.Hour),
	}
	if m.Sender != "" {
		fields["sender"] = m.Sender
	}
	if m.Recipient != "" {
		fields["recipient"] = m.Recipient
	}
	if len(m.Contexts) > 0 {
		fields["contexts"] = m.Contexts
	}
	_, _, err := s.Client.Collection("misses").Add(ctx, fields)
	return err
}
