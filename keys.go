package runatal

import (
	"fmt"
	"strconv"
)

// Object keys within an edition's bucket (doc/contract.adoc, Appendix A.2). The module owns the layout so hosts and
// publishers cannot drift apart. The schema major is part of every key, so a v1 and a later v2 stream can be
// published side by side while consumers migrate.

// ManifestKey is the key of an edition's manifest for the schema major this module reads:
// "<edition>/v<major>/manifest.json". Hosts read it; publishers write it. It fails for an unknown edition.
func ManifestKey(e Edition) (string, error) {
	prefix, err := keyPrefix(e)
	if err != nil {
		return "", err
	}
	return prefix + "manifest.json", nil
}

// SnapshotKey is the content-addressed key a publisher stores a payload at:
// "<edition>/v<major>/snapshots/<sha256>.json", where sha256 is the manifest's 64 lowercase hex digits. A key
// therefore never changes content. It fails for an unknown edition or a malformed digest.
func SnapshotKey(e Edition, sha256 string) (string, error) {
	prefix, err := keyPrefix(e)
	if err != nil {
		return "", err
	}
	if !isLowerHex(sha256, sha256HexLen) {
		return "", fmt.Errorf("%w: sha256 is not %d lowercase hex digits", ErrInvalidInput, sha256HexLen)
	}
	return prefix + "snapshots/" + sha256 + ".json", nil
}

func keyPrefix(e Edition) (string, error) {
	if !e.known() {
		return "", fmt.Errorf("%w: unknown edition", ErrInvalidInput)
	}
	return string(e) + "/v" + strconv.Itoa(supportedSchemaMajor) + "/", nil
}
