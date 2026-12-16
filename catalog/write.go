package catalog

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Policy is the module's catalog policy version. Raise it only for an incompatible
// change to the projection or catalog semantics. Formatting changes do not raise it.
const Policy int64 = 1

var (
	// ErrStaleRevision means the catalog moved since the caller read it.
	ErrStaleRevision = errors.New("catalog revision changed")
	// ErrPolicy means a newer writer is required.
	ErrPolicy = errors.New("catalog policy is newer than the writer's")
	// ErrCommitUnknown means the transaction may have committed.
	ErrCommitUnknown = errors.New("catalog commit outcome unknown")
)

// WriteOptions sets optional revision constraints for publication.
type WriteOptions struct {
	ExpectedRevision *int64 // nil skips the check, zero matches an unpublished catalog
	RevisionFloor    int64  // minimum new sequence when restoring
}

type metadata struct {
	Revision  int64     `firestore:"revision"`
	ChangedAt time.Time `firestore:"changedAt"`
	Policy    int64     `firestore:"policy"`
}

// Write publishes both editions atomically and returns the committed revision.
// A nil change republishes without changing the publication time. Firestore may
// retry change. Use only the supplied transaction for related reads and writes,
// finish reads before writes and leave catalog and publication writes to Write.
// An error matching ErrCommitUnknown cannot be treated as a refusal.
func Write(ctx context.Context, client *firestore.Client, opts WriteOptions,
	change func(context.Context, *firestore.Transaction, *Catalog) error) (int64, error) {
	var revision int64
	var reachedCommit bool
	err := client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		meta, docs, err := read(client, tx)
		if err != nil {
			return err
		}
		var edit func(*Catalog) error
		if change != nil {
			edit = func(c *Catalog) error { return change(ctx, tx, c) }
		}
		next, writes, err := prepare(meta, docs, opts, time.Now(), edit)
		if err != nil {
			return err
		}
		for path, fields := range writes {
			ref := client.Doc(path)
			switch {
			case fields == nil:
				err = tx.Delete(ref)
			case meta.Revision == 0 && (strings.HasPrefix(path, "editions/") || strings.HasPrefix(path, "payloads/")):
				// Missing metadata must never reset an established stream.
				err = tx.Create(ref, fields)
			default:
				err = tx.Set(ref, fields)
			}
			if err != nil {
				return err
			}
		}
		if err := tx.Set(client.Doc("meta/catalog"), next); err != nil {
			return err
		}
		revision = next.Revision
		reachedCommit = true
		return nil
	})
	if err != nil {
		return 0, commitError(reachedCommit, err)
	}
	return revision, nil
}

// Firestore can retry Commit or the whole transaction. A later error cannot
// rule out success of an earlier attempt whose acknowledgement was lost.
func commitError(reachedCommit bool, err error) error {
	if reachedCommit {
		return fmt.Errorf("%w: %w", ErrCommitUnknown, err)
	}
	return err
}

func read(client *firestore.Client, tx *firestore.Transaction) (metadata, []Document, error) {
	var meta metadata
	snap, err := tx.Get(client.Doc("meta/catalog"))
	if err != nil && status.Code(err) != codes.NotFound {
		return metadata{}, nil, err
	}
	if err == nil {
		data := snap.Data()
		meta.Revision, _ = data["revision"].(int64)
		meta.ChangedAt, _ = data["changedAt"].(time.Time)
		policy, ok := data["policy"].(int64)
		if !ok || meta.Revision < 1 || meta.ChangedAt.IsZero() {
			return metadata{}, nil, errors.New("invalid catalog metadata")
		}
		meta.Policy = policy
	}
	var docs []Document
	for _, name := range []string{"sources", "perspectives", "contexts", "schemes", "standards", "concepts"} {
		rows, err := tx.Documents(client.Collection(name)).GetAll()
		if err != nil {
			return metadata{}, nil, fmt.Errorf("read %s: %w", name, err)
		}
		for _, r := range rows {
			docs = append(docs, Document{name, r.Ref.ID, r.Data()})
		}
	}
	return meta, docs, nil
}

// prepare builds the entire write set before queuing any publication writes.
// The original records must stay independent of in-place edits to nested lists.
func prepare(meta metadata, docs []Document, opts WriteOptions, now time.Time,
	edit func(*Catalog) error) (metadata, map[string]any, error) {
	if meta.Policy > Policy {
		return metadata{}, nil, ErrPolicy
	}
	if opts.ExpectedRevision != nil && *opts.ExpectedRevision != meta.Revision {
		return metadata{}, nil, ErrStaleRevision
	}
	if meta.Revision == math.MaxInt64 {
		return metadata{}, nil, errors.New("catalog revision exhausted")
	}
	edited, err := Decode(docs)
	if err != nil {
		return metadata{}, nil, err
	}
	writes := map[string]any{}
	if edit != nil {
		if err := edit(&edited); err != nil {
			return metadata{}, nil, err
		}
		before, err := Decode(docs)
		if err != nil {
			return metadata{}, nil, err
		}
		writes = changes(before, edited)
		for path := range writes {
			if collection, key, _ := strings.Cut(path, "/"); len(key) > maxKeyBytes {
				return metadata{}, nil, fmt.Errorf("%s: document key exceeds %d bytes", collection, maxKeyBytes)
			}
		}
	}
	if len(writes) > 0 || meta.Revision == 0 {
		meta.ChangedAt = now.UTC().Truncate(time.Microsecond)
	}
	meta.Revision = max(meta.Revision+1, opts.RevisionFloor)
	meta.Policy = Policy
	pair, err := Render(edited, meta.Revision, meta.ChangedAt)
	if err != nil {
		return metadata{}, nil, err
	}
	for name, p := range map[string]Publication{"internal": pair.Internal, "partner": pair.Partner} {
		compressed, err := compress(p.Payload)
		if err != nil {
			return metadata{}, nil, fmt.Errorf("%s payload: %w", name, err)
		}
		writes["editions/"+name] = map[string]any{"manifest": p.Manifest}
		writes["payloads/"+name] = map[string]any{"gzip": compressed}
	}
	return meta, writes, nil
}

func changes(before, after Catalog) map[string]any {
	old := map[string]any{}
	for _, d := range before.Documents() {
		old[d.Collection+"/"+d.Key] = d.Fields
	}
	writes := map[string]any{}
	for _, d := range after.Documents() {
		path := d.Collection + "/" + d.Key
		if !reflect.DeepEqual(old[path], d.Fields) {
			writes[path] = d.Fields
		}
		delete(old, path)
	}
	for path := range old {
		writes[path] = nil
	}
	return writes
}

// Firestore refuses a longer document ID at commit, where the outcome would be unknown.
const maxKeyBytes = 1500

// The field limit leaves 89 bytes for the document name, field name and
// overhead, enough for either payloads/<edition> document with one gzip field.
const maxFieldBytes = 1<<20 - 89

func compress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > maxFieldBytes {
		return nil, errors.New("compressed payload exceeds Firestore field limit")
	}
	return buf.Bytes(), nil
}
