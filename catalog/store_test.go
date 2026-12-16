package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/refresh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestManifest(t *testing.T) {
	pair, err := Render(fixture(), 2, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	s := Store{Edition: runatal.EditionPartner}
	raw := pair.Partner.Manifest
	m, err := runatal.DecodeManifest(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	current := refresh.Current{Edition: m.Edition, Sequence: 2, SHA256: m.SHA256}
	for _, tc := range []struct {
		name    string
		raw     []byte
		current refresh.Current
		want    error
	}{
		{"foreign", pair.Internal.Manifest, current, runatal.ErrEditionMismatch},
		{"other key", bytes.Replace(raw, []byte(m.Object), []byte("other.json"), 1), current, runatal.ErrInvalidSnapshot},
		{"malformed", append(raw, 'x'), current, runatal.ErrInvalidSnapshot},
		{"edition changed", raw, refresh.Current{Edition: runatal.EditionInternal, Sequence: 2, SHA256: m.SHA256}, nil},
		{"sequence changed", raw, refresh.Current{Edition: m.Edition, Sequence: 1, SHA256: m.SHA256}, nil},
		{"digest changed", raw, refresh.Current{Edition: m.Edition, Sequence: 2, SHA256: "other"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := s.manifest(tc.raw, tc.current)
			if !errors.Is(err, tc.want) || d.Unchanged {
				t.Fatalf("unchanged = %v, err = %v, want false, %v", d.Unchanged, err, tc.want)
			}
		})
	}
}

func emulator(t *testing.T) *firestore.Client {
	t.Helper()
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		if _, ci := os.LookupEnv("CI"); ci {
			t.Fatal("CI requires FIRESTORE_EMULATOR_HOST")
		}
		t.Skip("set FIRESTORE_EMULATOR_HOST to run the Firestore tests")
	}
	// A separate emulator project keeps test and race runs independent.
	client, err := firestore.NewClient(t.Context(), fmt.Sprintf("demo-catalog-%x", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestWriteAndFetch(t *testing.T) {
	client := emulator(t)
	ctx := t.Context()
	s := Store{Client: client, Edition: runatal.EditionPartner}
	rev, err := Write(ctx, client, WriteOptions{}, func(_ context.Context, _ *firestore.Transaction, c *Catalog) error {
		*c = fixture()
		return nil
	})
	if err != nil || rev != 1 {
		t.Fatalf("initial revision = %d, %v", rev, err)
	}
	before, err := client.Doc("meta/catalog").Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := before.Data()["policy"]; got != Policy {
		t.Fatalf("stored policy = %v, want %d", got, Policy)
	}
	decision := client.Doc("decisions/one")
	opts := WriteOptions{ExpectedRevision: &rev}
	_, err = Write(ctx, client, opts, func(_ context.Context, tx *firestore.Transaction, c *Catalog) error {
		c.Schemes[1].Position = 0
		return tx.Set(decision, map[string]any{"revision": 2})
	})
	if err == nil || errors.Is(err, ErrCommitUnknown) {
		t.Fatalf("invalid edit = %v, want refusal", err)
	}
	if _, err := decision.Get(ctx); status.Code(err) != codes.NotFound {
		t.Fatalf("decision after refusal: %v", err)
	}
	bumped, err := Write(ctx, client, opts, nil)
	if err != nil || bumped != 2 {
		t.Fatalf("bump = %d, %v", bumped, err)
	}
	if _, err := Write(ctx, client, opts, nil); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale revision = %v", err)
	}
	var source refresh.Source = s
	d, err := source.Fetch(ctx, refresh.Current{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Body.Close()
	m := d.Manifest
	if d.Unchanged || m.Sequence != 2 || !m.PublishedAt.Equal(before.Data()["changedAt"].(time.Time)) {
		t.Fatalf("unexpected bump: %+v", d)
	}
	if _, err := runatal.Load(d.Body, m, runatal.LoadOptions{View: runatal.PartnerView}); err != nil {
		t.Fatal(err)
	}
	// Deleting the payload makes an accidental second read fail.
	if _, err := client.Doc("payloads/partner").Delete(ctx); err != nil {
		t.Fatal(err)
	}
	current := refresh.Current{Edition: m.Edition, Sequence: m.Sequence, SHA256: m.SHA256}
	d, err = source.Fetch(ctx, current)
	if err != nil || !d.Unchanged || d.Body != nil || !reflect.DeepEqual(d.Manifest, m) {
		t.Fatalf("unchanged = %+v, %v", d, err)
	}
}

func TestWriteMiss(t *testing.T) {
	client := emulator(t)
	ctx := t.Context()
	s := Store{Client: client, Edition: runatal.EditionInternal}
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	m := runatal.Miss{At: at, Edition: s.Edition, Sequence: 7, NormalizedTerm: "teal",
		Sender: "reader", Recipient: "editor", Contexts: []string{"art"}, NormalizationVersion: "nfc-casefold-v1"}
	if err := s.WriteMiss(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Edition = runatal.EditionPartner
	if err := s.WriteMiss(ctx, m); !errors.Is(err, runatal.ErrEditionMismatch) {
		t.Fatalf("foreign miss: %v", err)
	}
	docs, err := client.Collection("misses").Documents(ctx).GetAll()
	if err != nil || len(docs) != 1 {
		t.Fatalf("misses = %d, %v", len(docs), err)
	}
	want := map[string]any{
		"at": at, "expireAt": time.Date(2026, 3, 22, 12, 0, 0, 0, time.UTC),
		"edition": "internal", "normalizedTerm": "teal", "sequence": int64(7), "normalizationVersion": "nfc-casefold-v1",
		"sender": "reader", "recipient": "editor", "contexts": []any{"art"},
	}
	if got := docs[0].Data(); !reflect.DeepEqual(got, want) {
		t.Fatalf("miss = %#v, want %#v", got, want)
	}
}
