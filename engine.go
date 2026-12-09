package runatal

import (
	"slices"
	"time"
)

// Engine answers lookups from one validated snapshot. It is immutable after Load and safe for concurrent use.
type Engine struct {
	meta Metadata

	sources        []Source
	perspectives   map[string]int // perspective ID -> index
	perspectiveIDs []string       // index -> perspective ID
	standardTerm   []bool         // per perspective: addressWith standardTerm
	contexts       map[string]int // context ID -> index
	contextIDs     []string       // index -> context ID
	concepts       []concept
	conceptIdx     map[string]int // concept ID -> concepts index, the complete set
	entries        []entry
	words          map[string][]int     // normalised lookup form -> entry indexes in insertion order
	pointers       map[string][]pointer // normalised standard name -> eligible bundles, by scheme then IRI
	vocab          vocabulary
}

// concept is a validated concept with what rendering needs.
type concept struct {
	id           string
	scheme       int
	referent     string // "anchor <standardID>" for the first exact anchor, else "concept <id>"
	standardMode bool   // renderingMode standardTerm
	prefNb       string // the Bokmål preferred label, if any
	prefFallback string // the Bokmål preferred label, else the first preferred label
	// The effective sources of prefNb and prefFallback, emitted whenever their text is rendered.
	prefNbSources, prefFallbackSources []int
	labels                             []renderLabel
	standard                           *standardName // display from the first strong anchor, if any
	definition                         note          // Bokmål definition
	scope                              note          // first scope note in Bokmål or without a language
	sources                            []int         // the concept's own (required) sources
	firstEntry, endEntry               int           // the concept's lookup entries, entries[firstEntry:endEntry] in A.5 order
	related                            []relation    // the sourced relations, in array order
}

// relation is a sourced broader or related edge. target is a concepts index; it may name a later concept.
type relation struct {
	kind    string
	target  int
	sources []int // the edge's own sources
}

// renderLabel is an alternative or hidden label as the recipient-specific preferred form selection reads it.
type renderLabel struct {
	form      string
	language  string // "" when absent
	hidden    bool
	preferred bool // curated status "preferred"
	by        []int
	ctx       []int
	sources   []int
}

// standardName is the standard display of a concept: its first strong anchor's standard, which has a name. Its
// dependencies are the anchor association and the standard content, kept as two shared sets.
type standardName struct {
	ref         Standard
	association []int
	content     []int
}

// pointer is a standard bundle that a lookup can return as a documentation pointer, with its own sources.
type pointer struct {
	ref     Standard
	sources []int
}

type note struct {
	text    string
	sources []int
}

// entry is one lookup entry: a preferred label, an alternative or hidden label, or a derived standard name.
type entry struct {
	id       string
	concept  int
	form     string // display form as stored
	language string // "" when absent; "en" for a derived English name
	hidden   bool
	status   ruleStatus
	by       []int // sorted perspective indexes
	ctx      []int // sorted context indexes
	examples []exampleShape
	// abbreviationOf is the written-out form of an abbreviation (schema 1.2), "" when unset.
	abbreviationOf string
	observed       int
	editorial      int
	// Dependencies, as shared interned sets (see builder.intern); lookups union them per candidate. sources is the
	// entry's effective set: the label's own or inherited sources, or for a derived entry the anchor association's.
	sources         []int
	standardSources []int // a derived entry's standard content
	weightSources   []int // a nonzero weight's own sources
}

// exampleShape is a stored example prepared for the example cue: whether it has a number-shaped token, and its
// distinct non-number tokens longer than overlapMinRunes runes that are not stopwords.
type exampleShape struct {
	text      string
	hasNumber bool
	words     []string
	sources   []int // the example's effective sources
}

// LoadOptions configures Load.
type LoadOptions struct {
	// View is required. The zero value is invalid. PartnerView loads only a partner edition and applies the partner
	// rules before indexing.
	View View
}

// Metadata identifies the loaded snapshot.
type Metadata struct {
	View                 View      `json:"-"`
	Edition              Edition   `json:"edition"`
	SchemaMajor          int       `json:"schemaMajor"`
	SchemaMinor          int       `json:"schemaMinor"`
	Sequence             int64     `json:"sequence"`
	PublishedAt          time.Time `json:"publishedAt"`
	Object               string    `json:"object"`
	Bytes                int64     `json:"bytes"`
	SHA256               string    `json:"sha256"`
	RulesVersion         string    `json:"rulesVersion"`
	NormalizationVersion string    `json:"normalizationVersion"`
	WeightPolicyVersion  string    `json:"weightPolicyVersion"`
	Concepts             int       `json:"concepts"`
	LookupEntries        int       `json:"lookupEntries"`
	Sources              int       `json:"sources"`
}

// Metadata returns the snapshot's identity and counts.
func (e *Engine) Metadata() Metadata { return e.meta }

// Query is one lookup. Term is required; everything else is optional.
type Query struct {
	// Term is the word or phrase to look up: at most 256 UTF-8 bytes, 128 runes and 16 tokens.
	Term string `json:"term"`
	// Phrase is the sentence the term appeared in, used for cues: at most 4,096 bytes, 2,048 runes, 256 tokens.
	Phrase string `json:"phrase,omitempty"`
	// Sender is the perspective of the person who wrote the term. Empty gives neutral scoring.
	Sender string `json:"sender,omitempty"`
	// Recipient is the perspective the answer is rendered for. Empty falls back to Sender.
	Recipient string `json:"recipient,omitempty"`
	// Contexts are at most 8 distinct known context IDs (such as a transport mode or data format).
	Contexts []string `json:"contexts,omitempty"`
}

// Result is the outcome of a lookup. It never states a definitive meaning: Candidates is the plausible shortlist,
// best first, and Alternatives holds every other matched referent. A term that only names a documented standard
// class the dictionary leaves out gives StandardPointers instead, with empty lists. A valid term with no dictionary
// match, no standard pointer and (prototype-v2) no compound head gives empty lists and Ambiguous false, with Missing
// true.
type Result struct {
	// NormalizedTerm is the term in lookup key form (NFC, case-folded, whitespace collapsed). Hosts use it to
	// group misses: «Ruta» and « ruta » give the same key.
	NormalizedTerm string `json:"normalizedTerm"`
	// Missing is true when the dictionary lookup, the standard pointer lookup and (prototype-v2) the compound head
	// all found no match: the term is a candidate for the dictionary. Hosts record it with NewMiss, which also records a compound-head answer.
	Missing bool `json:"missing"`
	// MatchedForm is the normalised form that matched: for meanings with basis compound-head, the compound's last
	// part.
	MatchedForm  string      `json:"matchedForm"`
	Ambiguous    bool        `json:"ambiguous"`
	Candidates   []Candidate `json:"candidates"`
	Alternatives []Candidate `json:"alternatives"`
	// StandardPointers are the documented standard classes the term names when the dictionary has no form of it,
	// ordered by scheme, then IRI.
	StandardPointers []StandardPointer `json:"standardPointers,omitempty"`
	Snapshot         Metadata          `json:"snapshot"`
}

// Standard is a class in a public transport data standard. IRI identifies the class; Documentation is a link to
// its documentation, which the library never fetches.
type Standard struct {
	Scheme        string `json:"scheme"` // the standard, for example NeTEx
	Name          string `json:"name"`
	IRI           string `json:"iri"`
	Documentation string `json:"documentation,omitempty"`
}

// StandardPointer is a standard class the dictionary does not explain, with the sources of its standard content.
type StandardPointer struct {
	Standard Standard `json:"standard"`
	Sources  []Source `json:"sources"`
}

// Candidate is one suggested meaning. Sources backs every field but Labels and Related; DetailSources holds the
// further sources those two need, so the union of both lists backs every fact of the candidate.
type Candidate struct {
	ConceptID      string     `json:"conceptID"`
	PreferredLabel string     `json:"preferredLabel"` // the recipient- and context-specific preferred form
	Text           string     `json:"text"`           // the rendered answer, e.g. "Linje (rute)"
	StandardName   string     `json:"standardName,omitempty"`
	Standard       *Standard  `json:"standard,omitempty"` // the class StandardName names
	Definition     string     `json:"definition,omitempty"`
	Scope          string     `json:"scope,omitempty"`
	RuleScore      int        `json:"ruleScore"`
	Observed       int        `json:"observed"`
	Editorial      int        `json:"editorial"`
	RankMillis     int        `json:"rankMillis"`
	Reasons        []Reason   `json:"reasons"`
	Confidence     Confidence `json:"confidence"`
	Sources        []Source   `json:"sources"`
	// Labels are the concept's written forms: the entry selected for this meaning first, the only one with Matched,
	// then the other visible lookup entries in index order (preferred labels, labels, derived standard names).
	Labels []Label `json:"labels"`
	// Related are the concept's sourced outgoing broader and related relations, one hop, in array order.
	Related []Related `json:"related"`
	// DetailSources are the sources behind Labels and Related that are not in Sources, ordered by ID.
	DetailSources []Source `json:"detailSources"`
}

// LabelType says what kind of written form a label is, when the snapshot says so.
type LabelType string

// Label types. A curated label without abbreviationOf has no type: schema 1 does not say whether it is a synonym or
// a translation.
const (
	LabelStandardName LabelType = "standard-name" // the name of the concept's standard class
	LabelTranslation  LabelType = "translation"   // the English name of the concept's standard class
	LabelAbbreviation LabelType = "abbreviation"  // AbbreviationOf is the written-out form
)

// Label is one written form of a meaning. Under prototype-v1 a hidden label is listed only when it is the matched
// one, and then with Matched, Form, Language and Status only; under prototype-v2 no hidden label is listed.
type Label struct {
	Matched        bool      `json:"matched,omitempty"`
	Form           string    `json:"form"`
	Language       string    `json:"language,omitempty"`
	Status         string    `json:"status"` // the stored status: primary, preferred, admitted, deprecated, hidden or standard
	Type           LabelType `json:"type,omitempty"`
	AbbreviationOf string    `json:"abbreviationOf,omitempty"`
	Perspectives   []string  `json:"perspectives,omitempty"` // the perspectives that use the form, in snapshot order
	Contexts       []string  `json:"contexts,omitempty"`     // the contexts it belongs to, in snapshot order
	// Example is one stored example: on the matched label the one that gave the example cue, else the first.
	Example string `json:"example,omitempty"`
}

// Related is a concept the meaning's concept relates to. Term is the target's Bokmål preferred label, else its first
// preferred label, for every recipient.
type Related struct {
	Kind      string `json:"kind"` // broader or related
	ConceptID string `json:"conceptID"`
	Term      string `json:"term"`
}

// ReasonCode names one contribution to a rule score.
type ReasonCode string

// Reason codes (prototype-v1 and prototype-v2 rules).
const (
	ReasonStatus          ReasonCode = "status"           // base score of the entry's status (Value names it)
	ReasonSender          ReasonCode = "sender"           // the sender uses this word (Value is the sender)
	ReasonContextMatch    ReasonCode = "context-match"    // the word's context matches a query context
	ReasonContextMismatch ReasonCode = "context-mismatch" // the word belongs to other contexts than the query's
	ReasonExampleCue      ReasonCode = "example-cue"      // a stored example resembles the phrase
	ReasonSameDomain      ReasonCode = "same-domain"      // the phrase has other words from the same scheme
)

// Reason is one contribution to a candidate's rule score.
type Reason struct {
	Code   ReasonCode `json:"code"`
	Value  string     `json:"value,omitempty"`
	Points int        `json:"points"`
}

// ConfidenceLevel is a categorical, heuristic confidence. It is not a probability.
type ConfidenceLevel string

// Confidence levels.
const (
	ConfidenceLow    ConfidenceLevel = "low"
	ConfidenceMedium ConfidenceLevel = "medium"
	ConfidenceHigh   ConfidenceLevel = "high"
)

// ConfidenceBasis says why a candidate has its confidence level.
type ConfidenceBasis string

// Confidence bases.
const (
	BasisAmbiguous     ConfidenceBasis = "ambiguous"          // several referents within the rule gap: low
	BasisSoleReferent  ConfidenceBasis = "sole-referent"      // the only known referent: medium (prototype-v2: low on a context mismatch)
	BasisMarginWithCue ConfidenceBasis = "margin-with-cue"    // clear rule lead supported by an example or context: high
	BasisMarginNoCue   ConfidenceBasis = "margin-without-cue" // clear rule lead without such a cue: medium
	BasisAlternative   ConfidenceBasis = "alternative"        // outside the shortlist: low
	BasisCompoundHead  ConfidenceBasis = "compound-head"      // prototype-v2: a meaning of an unknown compound's last part: low
)

// Confidence is a candidate's categorical confidence with its basis and rule margin: the candidate's rule score
// minus the best rule score of the other matched referents (0 when there are none).
type Confidence struct {
	Level      ConfidenceLevel `json:"level"`
	Basis      ConfidenceBasis `json:"basis"`
	RuleMargin int             `json:"ruleMargin"`
}

// Source is a catalog source a candidate depends on.
type Source struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	URI            string `json:"uri,omitempty"`
	Audience       string `json:"audience,omitempty"`
	Classification string `json:"classification,omitempty"`
}

// contains reports whether a sorted index list holds i.
func contains(sorted []int, i int) bool {
	_, ok := slices.BinarySearch(sorted, i)
	return ok
}
