package runatal

import "encoding/json/jsontext"

// Wire types of the schema 1.2 payload (1.1 is the same without labels[].abbreviationOf, 1.0 also without
// standards[].documentation). They mirror the JSON exactly and stay unexported; Load validates them and builds the
// engine's own index. Optional members are pointers or idList so absence can be told apart from an explicit value.
// Unknown members are ignored (later minor versions may add optional fields).
//
// Provenance: every fact can carry sourceIDs, an AND set of source dependencies. A present list must be nonempty
// and resolve in the source catalog. In the internal edition an omitted list inherits from the containing record
// (example from label; preferred label, label, definition, scope note and anchor association from the concept).
// Concepts, standard content and nonzero weights must carry their own list. A relation never inherits: an internal
// relation without its own list loads and is not shown.

type wirePayload struct {
	SchemaMajor          int       `json:"schemaMajor"`
	SchemaMinor          int       `json:"schemaMinor"`
	RequiredCapabilities *[]string `json:"requiredCapabilities"`
	Edition              string    `json:"edition"`
	Sequence             int64     `json:"sequence"`
	PublishedAt          string    `json:"publishedAt"`
	RulesVersion         string    `json:"rulesVersion"`
	NormalizationVersion string    `json:"normalizationVersion"`
	WeightPolicyVersion  string    `json:"weightPolicyVersion"`

	Sources      []wireSource      `json:"sources"`
	Perspectives []wirePerspective `json:"perspectives"`
	Contexts     []wireRef         `json:"contexts"`
	Schemes      []wireRef         `json:"schemes"`
	Standards    []wireStandard    `json:"standards"`
	Concepts     []wireConcept     `json:"concepts"`
	Weights      []wireWeight      `json:"weights"`
}

// wireSource is one entry of the source catalog. Audience and classification are data for the partner edition;
// the internal edition only resolves references.
type wireSource struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	URI            *string `json:"uri"`
	Audience       *string `json:"audience"`
	Classification *string `json:"classification"`
}

// wirePerspective is a sender or recipient perspective. AddressWith is "preferredTerm" or "standardTerm".
// StandardVocabulary marks the perspectives that say the names derived from strong anchors (both rules profiles: the
// derived standard and English names count as used by these perspectives). The optional description and its own
// sourceIDs are validated but not used by lookups.
type wirePerspective struct {
	ID                 string  `json:"id"`
	AddressWith        string  `json:"addressWith"`
	StandardVocabulary bool    `json:"standardVocabulary"`
	Description        *string `json:"description"`
	SourceIDs          idList  `json:"sourceIDs"`
}

// wireRef is a context or a scheme. The optional description and its own sourceIDs are validated but not used by
// lookups.
type wireRef struct {
	ID          string  `json:"id"`
	Description *string `json:"description"`
	SourceIDs   idList  `json:"sourceIDs"`
}

// wireStandard is one standard content bundle: the description of one anchor IRI (NeTEx, SIRI or Transmodel),
// materialised once by the publisher. It always carries its own sourceIDs. Documentation (schema 1.1) stays raw JSON:
// a 1.0 payload may hold it as an unknown member of any kind, so Load interprets it only at schemaMinor 1 or higher.
type wireStandard struct {
	ID            string         `json:"id"`
	IRI           string         `json:"iri"`
	Standard      string         `json:"standard"`
	Name          *string        `json:"name"`
	English       *string        `json:"english"`
	Definition    *string        `json:"definition"`
	Documentation jsontext.Value `json:"documentation"`
	SourceIDs     idList         `json:"sourceIDs"`
}

type wireConcept struct {
	ID              string          `json:"id"`
	Scheme          string          `json:"scheme"`
	SourceIDs       idList          `json:"sourceIDs"`
	RenderingMode   string          `json:"renderingMode"` // "preferredTerm" or "standardTerm"
	PreferredLabels []wirePrefLabel `json:"preferredLabels"`
	Labels          []wireLabel     `json:"labels"`
	Definitions     []wireNote      `json:"definitions"`
	ScopeNotes      []wireNote      `json:"scopeNotes"`
	Anchors         []wireAnchor    `json:"anchors"`
	Relations       []wireRelation  `json:"relations"`
}

// wirePrefLabel is a preferred label: a lookup form with status "primary" and a rendering fallback. At most one per
// language per concept.
type wirePrefLabel struct {
	ID        string `json:"id"`
	Form      string `json:"form"`
	Language  string `json:"language"`
	SourceIDs idList `json:"sourceIDs"`
}

// wireLabel is an alternative or hidden label in its curated order. Status is "preferred", "admitted" or
// "deprecated"; omitted means admitted. A hidden label always scores as hidden. AbbreviationOf (schema 1.2) stays raw
// JSON: a 1.0 or 1.1 payload may hold it as an unknown member of any kind, so Load interprets it only at schemaMinor 2
// or higher.
type wireLabel struct {
	ID             string         `json:"id"`
	Form           string         `json:"form"`
	Language       *string        `json:"language"`
	Kind           string         `json:"kind"` // "alternative" or "hidden"
	Status         *string        `json:"status"`
	AbbreviationOf jsontext.Value `json:"abbreviationOf"`
	Perspectives   []string       `json:"perspectives"`
	Contexts       []string       `json:"contexts"`
	Examples       []wireExample  `json:"examples"`
	SourceIDs      idList         `json:"sourceIDs"`
}

type wireExample struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	SourceIDs idList `json:"sourceIDs"`
}

// wireNote is a definition (language required) or a scope note (language optional).
type wireNote struct {
	Language  *string `json:"language"`
	Text      string  `json:"text"`
	SourceIDs idList  `json:"sourceIDs"`
}

// wireAnchor associates a concept with a standard: kind is "exact", "close", "broad", "narrow" or "related".
// Exact and close anchors give lookup forms; the first exact anchor gives referent identity.
type wireAnchor struct {
	StandardID string `json:"standardID"`
	Kind       string `json:"kind"`
	SourceIDs  idList `json:"sourceIDs"`
}

// wireRelation is a broader or related edge to another concept.
type wireRelation struct {
	Kind      string `json:"kind"` // "broader" or "related"
	TargetID  string `json:"targetID"`
	SourceIDs idList `json:"sourceIDs"`
}

// wireWeight is the weight record of one lookup entry. Missing means zero. A nonzero weight carries its own
// sourceIDs.
type wireWeight struct {
	EntryID   string `json:"entryID"`
	Observed  int    `json:"observed"`
	Editorial int    `json:"editorial"`
	AsOf      string `json:"asOf"`
	SourceIDs idList `json:"sourceIDs"`
}

// Lookup entry IDs: a preferred or other label's entry has the label's ID. An entry derived from a strong anchor
// has the ID "derived <conceptID> <standardID> <field>" with field "name" or "english"; IDs contain no
// whitespace, so this is unambiguous.
func derivedEntryID(conceptID, standardID, field string) string {
	return "derived " + conceptID + " " + standardID + " " + field
}
