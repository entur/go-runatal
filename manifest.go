package runatal

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Manifest is the small mutable pointer to one immutable payload, decoded by DecodeManifest. Load checks the
// payload against Bytes and SHA256 before decoding it.
type Manifest struct {
	SchemaMajor          int       `json:"schemaMajor"`
	SchemaMinor          int       `json:"schemaMinor"`
	RequiredCapabilities []string  `json:"requiredCapabilities"`
	Edition              Edition   `json:"edition"`
	Sequence             int64     `json:"sequence"`
	Object               string    `json:"object"` // relative key within the configured snapshot namespace
	Bytes                int64     `json:"bytes"`
	SHA256               string    `json:"sha256"` // lowercase hex of the exact payload bytes
	PublishedAt          time.Time `json:"publishedAt"`
}

// wireManifest is the manifest as published (schema 1.x).
type wireManifest struct {
	SchemaMajor          int       `json:"schemaMajor"`
	SchemaMinor          int       `json:"schemaMinor"`
	RequiredCapabilities *[]string `json:"requiredCapabilities"`
	Edition              string    `json:"edition"`
	Sequence             int64     `json:"sequence"`
	Object               string    `json:"object"`
	Bytes                int64     `json:"bytes"`
	SHA256               string    `json:"sha256"`
	PublishedAt          string    `json:"publishedAt"`
}

// DecodeManifest reads and validates a schema 1.x manifest of at most 16 KiB. It rejects duplicate members,
// trailing data, an unknown schema major or required capability, an unknown edition and malformed fields.
// Unknown optional members are ignored.
func DecodeManifest(r io.Reader) (Manifest, error) {
	data, err := readBounded(r, maxManifestBytes)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest: %w", ErrInvalidSnapshot, err)
	}
	var w wireManifest
	if err := decodeStrict(data, &w); err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest: %w", ErrInvalidSnapshot, err)
	}
	if w.RequiredCapabilities == nil {
		return Manifest{}, fmt.Errorf("%w: manifest: requiredCapabilities is required", ErrInvalidSnapshot)
	}
	published, err := parseUTC(w.PublishedAt)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest: publishedAt: %w", ErrInvalidSnapshot, err)
	}
	m := Manifest{
		SchemaMajor:          w.SchemaMajor,
		SchemaMinor:          w.SchemaMinor,
		RequiredCapabilities: slices.Clone(*w.RequiredCapabilities),
		Edition:              Edition(w.Edition),
		Sequence:             w.Sequence,
		Object:               w.Object,
		Bytes:                w.Bytes,
		SHA256:               w.SHA256,
		PublishedAt:          published,
	}
	if err := m.validate(); err != nil {
		return Manifest{}, err
	}
	if m.RequiredCapabilities == nil {
		m.RequiredCapabilities = []string{}
	}
	return m, nil
}

// validate checks a manifest's fields. Load calls it too, since a Manifest can be built by hand.
func (m *Manifest) validate() error {
	if err := checkVersion(m.SchemaMajor, m.SchemaMinor, m.RequiredCapabilities); err != nil {
		return err
	}
	switch {
	case !m.Edition.known():
		return fmt.Errorf("%w: manifest: unknown edition %q", ErrInvalidSnapshot, clip(string(m.Edition)))
	case m.Sequence < minimumSequence:
		return fmt.Errorf("%w: manifest: sequence must be positive", ErrInvalidSnapshot)
	case m.Bytes < minimumPayloadByteCount || m.Bytes > maxPayloadBytes:
		return fmt.Errorf("%w: manifest: bytes must be 1..%d", ErrInvalidSnapshot, maxPayloadBytes)
	case !isLowerHex(m.SHA256, sha256HexLen):
		return fmt.Errorf("%w: manifest: sha256 must be %d lowercase hex digits", ErrInvalidSnapshot, sha256HexLen)
	case m.PublishedAt.IsZero():
		return fmt.Errorf("%w: manifest: publishedAt is required", ErrInvalidSnapshot)
	}
	if err := checkObjectKey(m.Object); err != nil {
		return fmt.Errorf("%w: manifest: object: %w", ErrInvalidSnapshot, err)
	}
	return nil
}

// checkVersion rejects an unknown schema major or any required capability (schema 1.2 defines none).
func checkVersion(major, minor int, capabilities []string) error {
	if major != supportedSchemaMajor {
		return fmt.Errorf("%w: schema major is not %d", ErrUnsupportedVersion, supportedSchemaMajor)
	}
	if minor < 0 {
		return fmt.Errorf("%w: negative schema minor", ErrInvalidSnapshot)
	}
	if len(capabilities) > 0 {
		return fmt.Errorf("%w: %d required capabilities; schema 1.2 defines none", ErrUnsupportedVersion, len(capabilities))
	}
	return nil
}

// errNotUTCTime reports a timestamp that is not RFC 3339 in UTC. It does not quote the value.
var errNotUTCTime = errors.New("not an RFC 3339 UTC timestamp")

// parseUTC parses an RFC 3339 timestamp that must be in UTC ("Z").
func parseUTC(s string) (time.Time, error) {
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, errNotUTCTime
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, errNotUTCTime
	}
	return t.UTC(), nil
}

// checkObjectKey accepts a relative object key of valid UTF-8: no scheme, no leading slash, no empty, "." or ".."
// segments, no backslash, query or fragment, no whitespace or control characters, and no U+FFFD. A replacement
// character in a key almost always means a mis-encoded publication, so it is rejected rather than trusted.
func checkObjectKey(key string) error {
	if key == "" || len(key) > maxObjectKeyBytes {
		return errTooLong
	}
	if !utf8.ValidString(key) {
		return errInvalidUTF8
	}
	if strings.ContainsRune(key, unicodeReplacement) {
		return fmt.Errorf("%q contains U+FFFD", clip(key))
	}
	if strings.Contains(key, "://") || strings.ContainsAny(key, `\?#`) || strings.HasPrefix(key, "/") {
		return fmt.Errorf("%q is not a relative key", clip(key))
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("%q is not a relative key", clip(key))
		}
	}
	for seg := range strings.SplitSeq(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%q is not a relative key", clip(key))
		}
	}
	return nil
}

const unicodeReplacement = '�'

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// clip shortens a value quoted in an error message.
func clip(s string) string {
	const maxQuoted = 64
	if len(s) <= maxQuoted {
		return s
	}
	return firstRunes(s, maxQuoted) + "…"
}
