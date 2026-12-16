package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/entur/go-runatal"
)

// Publication is the exact manifest JSON and uncompressed payload of one edition.
type Publication struct {
	Manifest []byte
	Payload  []byte
}

// Editions holds a validated pair at one revision.
type Editions struct {
	Internal Publication
	Partner  Publication
}

// Render validates a catalog and builds both editions without modifying c.
// It preserves the supplied instant in UTC so existing publications can be reproduced exactly.
func Render(c Catalog, revision int64, changedAt time.Time) (Editions, error) {
	c, err := Decode(c.Documents())
	if err != nil {
		return Editions{}, err
	}
	changedAt = changedAt.UTC()
	internal, err := render(c, runatal.InternalView, revision, changedAt)
	if err != nil {
		return Editions{}, err
	}
	partner, err := render(c, runatal.PartnerView, revision, changedAt)
	if err != nil {
		return Editions{}, err
	}
	return Editions{internal, partner}, nil
}

func render(c Catalog, view runatal.View, revision int64, changedAt time.Time) (Publication, error) {
	c = project(c, view == runatal.PartnerView)
	edition, err := view.Edition()
	if err != nil {
		return Publication{}, err
	}
	if len(c.Concepts) == 0 {
		return Publication{}, fmt.Errorf("%s edition has no concepts", edition)
	}
	payload := struct {
		SchemaMajor          int             `json:"schemaMajor"`
		SchemaMinor          int             `json:"schemaMinor"`
		RequiredCapabilities []string        `json:"requiredCapabilities"`
		Edition              runatal.Edition `json:"edition"`
		Sequence             int64           `json:"sequence"`
		PublishedAt          time.Time       `json:"publishedAt"`
		RulesVersion         string          `json:"rulesVersion"`
		NormalizationVersion string          `json:"normalizationVersion"`
		WeightPolicyVersion  string          `json:"weightPolicyVersion"`
		Catalog
	}{1, 2, []string{}, edition, revision, changedAt, "prototype-v2", "nfc-casefold-v1", "tiebreak-v1", c}
	data, err := encode(payload)
	if err != nil {
		return Publication{}, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	key, err := runatal.SnapshotKey(edition, digest)
	if err != nil {
		return Publication{}, err
	}
	m := runatal.Manifest{
		SchemaMajor: payload.SchemaMajor, SchemaMinor: payload.SchemaMinor, RequiredCapabilities: payload.RequiredCapabilities,
		Edition: edition, Sequence: revision, PublishedAt: changedAt, Object: key, Bytes: int64(len(data)), SHA256: digest,
	}
	if _, err := runatal.Load(bytes.NewReader(data), m, runatal.LoadOptions{View: view}); err != nil {
		return Publication{}, fmt.Errorf("%s edition: %w", edition, err)
	}
	manifest, err := encode(m)
	if err != nil {
		return Publication{}, err
	}
	return Publication{manifest, data}, nil
}

func encode(v any) ([]byte, error) {
	// Projection clears positions and visibility marks. Omit those zero
	// values on the wire while keeping position zero in stored documents.
	b, err := json.Marshal(v, json.OmitZeroStructFields(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
