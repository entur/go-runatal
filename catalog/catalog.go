// Package catalog publishes a dictionary in Firestore and serves its snapshots to refresh stores.
package catalog

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Catalog holds the six collections. Position orders each collection, while
// the order of lists inside a concept is part of the record.
type Catalog struct {
	Sources      []Source      `json:"sources"`
	Perspectives []Perspective `json:"perspectives"`
	Contexts     []Ref         `json:"contexts"`
	Schemes      []Ref         `json:"schemes"`
	Standards    []Standard    `json:"standards"`
	Concepts     []Concept     `json:"concepts"`
}

// Record identifies a document and its place in the collection.
type Record struct {
	ID       string `json:"id" firestore:"id"`
	Position int64  `json:"position" firestore:"position"`
}

// Source describes evidence. Audience and Classification control partner visibility.
type Source struct {
	Record
	Title          string  `json:"title" firestore:"title"`
	URI            *string `json:"uri,omitzero" firestore:"uri,omitzero"`
	Audience       *string `json:"audience,omitzero" firestore:"audience,omitzero"`
	Classification *string `json:"classification,omitzero" firestore:"classification,omitzero"`
}

// Perspective sets rendering preferences.
type Perspective struct {
	Record
	AddressWith        string    `json:"addressWith" firestore:"addressWith"`
	StandardVocabulary bool      `json:"standardVocabulary,omitzero" firestore:"standardVocabulary"`
	Description        *string   `json:"description,omitzero" firestore:"description,omitzero"`
	SourceIDs          SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal           bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Ref is a context or scheme. Its sources apply only to the description.
type Ref struct {
	Record
	Description *string   `json:"description,omitzero" firestore:"description,omitzero"`
	SourceIDs   SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal    bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Standard holds the content for one anchor IRI.
type Standard struct {
	Record
	IRI           string    `json:"iri" firestore:"iri"`
	Standard      string    `json:"standard" firestore:"standard"`
	Name          *string   `json:"name,omitzero" firestore:"name,omitzero"`
	English       *string   `json:"english,omitzero" firestore:"english,omitzero"`
	Definition    *string   `json:"definition,omitzero" firestore:"definition,omitzero"`
	Documentation *string   `json:"documentation,omitzero" firestore:"documentation,omitzero"`
	SourceIDs     SourceIDs `json:"sourceIDs" firestore:"sourceIDs"`
	Internal      bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Concept stores its facts inline. Internal applies to a whole record or to
// an individual fact, including an example within a label.
type Concept struct {
	Record
	SchemeID        string           `json:"scheme" firestore:"scheme"`
	SourceIDs       SourceIDs        `json:"sourceIDs" firestore:"sourceIDs"`
	RenderingMode   string           `json:"renderingMode" firestore:"renderingMode"`
	Internal        bool             `json:"internal,omitzero" firestore:"internal,omitzero"`
	PreferredLabels []PreferredLabel `json:"preferredLabels,omitzero" firestore:"preferredLabels,omitzero"`
	Labels          []Label          `json:"labels,omitzero" firestore:"labels,omitzero"`
	Definitions     []Note           `json:"definitions,omitzero" firestore:"definitions,omitzero"`
	ScopeNotes      []Note           `json:"scopeNotes,omitzero" firestore:"scopeNotes,omitzero"`
	Anchors         []Anchor         `json:"anchors,omitzero" firestore:"anchors,omitzero"`
	Relations       []Relation       `json:"relations,omitzero" firestore:"relations,omitzero"`
}

// PreferredLabel names a concept in one language.
type PreferredLabel struct {
	ID        string    `json:"id" firestore:"id"`
	Form      string    `json:"form" firestore:"form"`
	Language  string    `json:"language" firestore:"language"`
	SourceIDs SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal  bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Label is an alternative or hidden form.
type Label struct {
	ID             string    `json:"id" firestore:"id"`
	Form           string    `json:"form" firestore:"form"`
	Language       *string   `json:"language,omitzero" firestore:"language,omitzero"`
	Kind           string    `json:"kind" firestore:"kind"`
	Status         *string   `json:"status,omitzero" firestore:"status,omitzero"`
	AbbreviationOf *string   `json:"abbreviationOf,omitzero" firestore:"abbreviationOf,omitzero"`
	Perspectives   []string  `json:"perspectives,omitzero" firestore:"perspectives,omitzero"`
	Contexts       []string  `json:"contexts,omitzero" firestore:"contexts,omitzero"`
	Examples       []Example `json:"examples,omitzero" firestore:"examples,omitzero"`
	SourceIDs      SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal       bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Example illustrates a label in use.
type Example struct {
	ID        string    `json:"id" firestore:"id"`
	Text      string    `json:"text" firestore:"text"`
	SourceIDs SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal  bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Note is a definition or scope note.
type Note struct {
	Language  *string   `json:"language,omitzero" firestore:"language,omitzero"`
	Text      string    `json:"text" firestore:"text"`
	SourceIDs SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal  bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Anchor links a concept to a standard.
type Anchor struct {
	StandardID string    `json:"standardID" firestore:"standardID"`
	Kind       string    `json:"kind" firestore:"kind"`
	SourceIDs  SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal   bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// Relation links concepts and never inherits evidence.
type Relation struct {
	Kind      string    `json:"kind" firestore:"kind"`
	TargetID  string    `json:"targetID" firestore:"targetID"`
	SourceIDs SourceIDs `json:"sourceIDs,omitzero" firestore:"sourceIDs,omitzero"`
	Internal  bool      `json:"internal,omitzero" firestore:"internal,omitzero"`
}

// SourceIDs is a fact's explicit evidence. Nil means omitted (A.4).
type SourceIDs []string

// UnmarshalJSONFrom rejects null and empty lists before they can be mistaken for inheritance.
func (s *SourceIDs) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	var ids []string
	if err := json.UnmarshalDecode(d, &ids); err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New("empty or null sourceIDs")
	}
	*s = ids
	return nil
}

// Document holds a Firestore field map or a typed record.
type Document struct {
	Collection string
	Key        string
	Fields     any
}

// DocumentKey returns the ID as its Firestore document ID, percent-encoding "%"
// and "/" and the first byte of an ID Firestore reserves: ".", ".." or __name__.
func DocumentKey(id string) string {
	key := strings.ReplaceAll(strings.ReplaceAll(id, "%", "%25"), "/", "%2F")
	if key == "." || key == ".." || len(key) >= 4 && strings.HasPrefix(key, "__") && strings.HasSuffix(key, "__") {
		key = fmt.Sprintf("%%%02X", key[0]) + key[1:]
	}
	return key
}

func (r Record) record() Record { return r }

type row interface{ record() Record }

// Documents returns records keyed for Firestore. The records share nested data with c.
func (c Catalog) Documents() []Document {
	var docs []Document
	docs = appendRecords(docs, "sources", c.Sources)
	docs = appendRecords(docs, "perspectives", c.Perspectives)
	docs = appendRecords(docs, "contexts", c.Contexts)
	docs = appendRecords(docs, "schemes", c.Schemes)
	docs = appendRecords(docs, "standards", c.Standards)
	return appendRecords(docs, "concepts", c.Concepts)
}

func appendRecords[T row](docs []Document, collection string, rows []T) []Document {
	for _, r := range rows {
		docs = append(docs, Document{collection, DocumentKey(r.record().ID), r})
	}
	return docs
}

// Decode checks catalog documents and restores position order. Render checks
// references and all other snapshot rules before publishing either edition.
func Decode(docs []Document) (Catalog, error) {
	// Top-level collections always render as arrays, even when empty.
	c := Catalog{[]Source{}, []Perspective{}, []Ref{}, []Ref{}, []Standard{}, []Concept{}}
	for i, doc := range docs {
		var err error
		switch doc.Collection {
		case "sources":
			err = add(&c.Sources, doc)
		case "perspectives":
			err = add(&c.Perspectives, doc)
		case "contexts":
			err = add(&c.Contexts, doc)
		case "schemes":
			err = add(&c.Schemes, doc)
		case "standards":
			err = add(&c.Standards, doc)
		case "concepts":
			err = add(&c.Concepts, doc)
		default:
			err = errors.New("unknown collection")
		}
		if err != nil {
			return Catalog{}, fmt.Errorf("document %d (%s): %w", i, doc.Collection, err)
		}
	}
	err := errors.Join(order("sources", c.Sources), order("perspectives", c.Perspectives),
		order("contexts", c.Contexts), order("schemes", c.Schemes),
		order("standards", c.Standards), order("concepts", c.Concepts))
	if err != nil {
		return Catalog{}, err
	}
	return c, nil
}

func add[T row](rows *[]T, doc Document) error {
	// The JSON conversion would turn a missing or null position into zero,
	// and can turn a Firestore double into an integer.
	switch fields := doc.Fields.(type) {
	case T:
	case map[string]any:
		if _, ok := fields["position"].(int64); !ok {
			return errors.New("expected an integer position")
		}
	default:
		return errors.New("expected Firestore fields or a typed record")
	}
	data, err := json.Marshal(doc.Fields)
	if err != nil {
		return err
	}
	var r T
	if err := json.Unmarshal(data, &r, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	id := r.record().ID
	if id == "" || doc.Key != DocumentKey(id) {
		return errors.New("key does not encode the record ID")
	}
	if doc.Collection == "sources" && id == withheldID {
		return errors.New("reserved source ID")
	}
	*rows = append(*rows, r)
	return nil
}

func order[T row](collection string, rows []T) error {
	slices.SortFunc(rows, func(a, b T) int { return cmp.Compare(a.record().Position, b.record().Position) })
	var previous int64 = -1
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		record := r.record()
		if record.Position <= previous || seen[record.ID] {
			return fmt.Errorf("%s: negative position, duplicate position or duplicate ID", collection)
		}
		previous = record.Position
		seen[record.ID] = true
	}
	return nil
}
