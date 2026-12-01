package runatal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestKey(t *testing.T) {
	for e, want := range map[Edition]string{
		EditionInternal: "internal/v1/manifest.json",
		EditionPartner:  "partner/v1/manifest.json",
	} {
		got, err := ManifestKey(e)
		if err != nil || got != want {
			t.Errorf("ManifestKey(%q) = %q, %v; want %q", e, got, err, want)
		}
		if err := checkObjectKey(got); err != nil {
			t.Errorf("ManifestKey(%q) is not a valid relative key: %v", e, err)
		}
	}
	for _, e := range []Edition{"", "Internal", "other", "internal/../partner"} {
		if _, err := ManifestKey(e); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ManifestKey(%q) err = %v, want ErrInvalidInput", e, err)
		}
	}
}

func TestSnapshotKey(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	got, err := SnapshotKey(EditionPartner, sum)
	if err != nil || got != "partner/v1/snapshots/"+sum+".json" {
		t.Fatalf("SnapshotKey = %q, %v", got, err)
	}
	if err := checkObjectKey(got); err != nil {
		t.Fatalf("SnapshotKey is not a valid relative key: %v", err)
	}
	for _, bad := range []string{"", strings.Repeat("AB", 32), strings.Repeat("a", 63), strings.Repeat("g", 64), "../" + sum[3:]} {
		if _, err := SnapshotKey(EditionInternal, bad); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("SnapshotKey(%q) err = %v, want ErrInvalidInput", bad, err)
		}
	}
	if _, err := SnapshotKey("other", sum); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("unknown edition: err = %v, want ErrInvalidInput", err)
	}
}

// The committed internal fixture names its payload by the payload's digest, as a publisher does; the key helper must
// agree with it, and the digest must be that of the committed payload.
func TestSnapshotKeyMatchesInternalFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(internalDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeManifest(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	want, err := SnapshotKey(m.Edition, m.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if m.Object != want {
		t.Fatalf("internal fixture manifest object %q, SnapshotKey %q", m.Object, want)
	}
	payload, err := os.ReadFile(filepath.Join(internalDir, "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(payload); hex.EncodeToString(sum[:]) != m.SHA256 || int64(len(payload)) != m.Bytes {
		t.Fatalf("the manifest does not describe the committed payload")
	}
}
