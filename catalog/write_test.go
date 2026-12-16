package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/entur/go-runatal"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPrepare(t *testing.T) {
	meta := metadata{8, time.Unix(100, 0).UTC(), Policy - 1}
	now := time.Unix(200, 123456789)
	c := fixture()
	c.Sources = append(c.Sources, Source{Record: Record{"extra", 4}, Title: "Extra"})
	docs := c.Documents()
	opts := WriteOptions{ExpectedRevision: &meta.Revision}
	next, writes, err := prepare(meta, docs, opts, now, func(c *Catalog) error {
		c.Concepts[0].Labels[0].Examples[0].Text = "New paint"
		c.Contexts = append(c.Contexts, Ref{Record: Record{"shop", 2}})
		c.Sources = c.Sources[:len(c.Sources)-1]
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (metadata{9, now.UTC().Truncate(time.Microsecond), Policy}); next != want {
		t.Fatalf("metadata = %+v, want %+v", next, want)
	}
	if v, ok := writes["sources/"+DocumentKey("extra")]; !ok || v != nil ||
		writes["contexts/"+DocumentKey("shop")] == nil || writes["concepts/"+DocumentKey("blue")] == nil || len(writes) != 7 {
		t.Fatal("expected one delete, one insert, one replacement and the four publication documents")
	}
	opts.RevisionFloor = 42
	next, writes, err = prepare(meta, docs, opts, now, func(*Catalog) error { return nil })
	if err != nil || next.Revision != 42 || next.ChangedAt != meta.ChangedAt || len(writes) != 4 {
		t.Fatalf("restore bump = %+v, %d writes, %v", next, len(writes), err)
	}
	for _, name := range []string{"internal", "partner"} {
		raw := writes["editions/"+name].(map[string]any)["manifest"].([]byte)
		m, err := runatal.DecodeManifest(bytes.NewReader(raw))
		if err != nil || m.Sequence != 42 || !m.PublishedAt.Equal(meta.ChangedAt) || string(m.Edition) != name {
			t.Errorf("%s bump manifest = %+v, %v", name, m, err)
		}
	}
}

func TestRefusals(t *testing.T) {
	docs := fixture().Documents()
	meta := metadata{4, time.Unix(100, 0), Policy}
	newer := meta
	newer.Policy = Policy + 1
	for _, tc := range []struct {
		name string
		meta metadata
		opts WriteOptions
		want error
	}{
		{"old writer", newer, WriteOptions{}, ErrPolicy},
		{"stale edit", meta, WriteOptions{ExpectedRevision: new(int64(3))}, ErrStaleRevision},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, writes, err := prepare(tc.meta, docs, tc.opts, time.Now(), func(*Catalog) error {
				t.Fatal("called edit despite failed precondition")
				return nil
			})
			if !errors.Is(err, tc.want) || writes != nil {
				t.Fatalf("got %v, want %v and no writes", err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*Catalog)
	}{
		{"position collision", func(c *Catalog) { c.Schemes[1].Position = 0 }},
		{"reserved source", func(c *Catalog) { c.Sources = append(c.Sources, Source{Record: Record{"withheld", 8}, Title: "Other"}) }},
		{"empty evidence", func(c *Catalog) { c.Concepts[0].Labels[0].SourceIDs = SourceIDs{} }},
		{"dangling private reference", func(c *Catalog) { c.Concepts[4].SchemeID = "missing" }},
		{"empty internal", func(c *Catalog) { c.Concepts = nil }},
		{"empty partner", func(c *Catalog) { c.Schemes[0].Internal = true }},
		{"partner load", func(c *Catalog) {
			// Removing the private anchor makes nine pointers eligible for one name (A.3 allows eight).
			for i := range 9 {
				id := fmt.Sprintf("entry%d", i)
				c.Standards = append(c.Standards, Standard{Record: Record{id, int64(2 + i)}, Standard: "Pigments",
					IRI: "urn:" + id, Name: new("tint"), Documentation: new("https://example.invalid/tint"), SourceIDs: SourceIDs{"index"}})
			}
			c.Concepts[0].Anchors = append(c.Concepts[0].Anchors, Anchor{StandardID: "entry0", Kind: "exact", Internal: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, writes, err := prepare(meta, docs, WriteOptions{}, time.Now(), func(c *Catalog) error {
				tc.edit(c)
				return nil
			})
			if err == nil || writes != nil {
				t.Errorf("got %d writes, %v, want refusal", len(writes), err)
			}
		})
	}
}

func TestKeyLimit(t *testing.T) {
	_, writes, err := prepare(metadata{}, fixture().Documents(), WriteOptions{}, time.Now(), func(c *Catalog) error {
		c.Sources = append(c.Sources, Source{Record: Record{strings.Repeat("/", 501), 9}, Title: "Long"})
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "sources: document key exceeds 1500 bytes") || writes != nil {
		t.Fatalf("got %d writes, %v, want the key refused", len(writes), err)
	}
}

func TestCommitOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"lost response", status.Error(codes.Unavailable, "lost response")},
		{"timeout", context.DeadlineExceeded},
		{"abort", status.Error(codes.Aborted, "conflict")},
		{"invalid", status.Error(codes.InvalidArgument, "invalid transaction")},
		{"missing", status.Error(codes.NotFound, "missing transaction")},
		{"precondition", status.Error(codes.FailedPrecondition, "expired transaction")},
		{"stale revision", ErrStaleRevision},
		{"policy", ErrPolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := commitError(false, tc.err); !errors.Is(err, tc.err) || errors.Is(err, ErrCommitUnknown) {
				t.Errorf("before commit = %v, want original error %v", err, tc.err)
			}
			err := commitError(true, tc.err)
			if !errors.Is(err, ErrCommitUnknown) || !errors.Is(err, tc.err) {
				t.Errorf("after commit attempt = %v, want unknown outcome wrapping %v", err, tc.err)
			}
		})
	}
}

func TestPayloadLimits(t *testing.T) {
	noise := make([]byte, 1<<20)
	_, _ = rand.NewChaCha8([32]byte{}).Read(noise)
	if _, err := compress(noise); err == nil {
		t.Fatal("accepted an oversized gzip field")
	}
	data, err := compress(bytes.Repeat([]byte("a"), 4096))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body, err := openPayload(ctx, data, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if n, err := body.Read(noise[:1]); err != nil || n != 1 {
		t.Fatalf("first read = %d, %v", n, err)
	}
	cancel()
	if _, err := body.Read(noise); !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancellation: %v", err)
	}
	bounded, err := openPayload(t.Context(), data, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer bounded.Close()
	if got, err := io.ReadAll(bounded); err != nil || string(got) != "aaaa" {
		t.Fatalf("read %q, %v, want four bytes", got, err)
	}
}
