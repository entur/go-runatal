package runatal

// The prototype-v1 and prototype-v2 rules profiles (status ranks and scoring) and the tiebreak-v1 weight policy
// (doc/contract.adoc, "Engine and scoring").

// Snapshot profiles this version implements. A payload naming any other value is refused.
const (
	rulesV1              = "prototype-v1"
	rulesV2              = "prototype-v2"
	normalizationProfile = "nfc-casefold-v1"
	weightPolicyProfile  = "tiebreak-v1"
)

// ruleStatus is a lookup entry's status for scoring.
type ruleStatus uint8

const (
	statusPref       ruleStatus = iota + 1 // a concept's preferred label
	statusPreferred                        // a label preferred by its perspectives
	statusAdmitted                         // an ordinary alternative label
	statusStandard                         // a name derived from a strong anchor
	statusDeprecated                       // a deprecated label
	statusHidden                           // a hidden label
)

func (s ruleStatus) String() string {
	switch s {
	case statusPref:
		return "primary"
	case statusPreferred:
		return "preferred"
	case statusAdmitted:
		return "admitted"
	case statusStandard:
		return "standard"
	case statusDeprecated:
		return "deprecated"
	case statusHidden:
		return "hidden"
	default:
		return "unknown"
	}
}

// rank is the status's base rule score; v2 selects prototype-v2.
func (s ruleStatus) rank(v2 bool) int {
	switch {
	case s == statusPref || s == statusPreferred:
		return 3
	case s == statusDeprecated && v2:
		return 1
	}
	return 2
}

// Rule points.
const (
	senderPoints         = 2
	contextPoints        = 2 // added on a context match, subtracted on a mismatch
	sameDomainPoints     = 1
	numberShapePoints    = 2
	maxOverlapPoints     = 2
	ambiguityGap         = 2 // a rule gap of at least this many points gives a single shortlist item
	cueMinRunes          = 3 // phrase lemmas must be longer than this to give a same-domain cue
	overlapMinRunes      = 2 // example and phrase tokens must be longer than this to overlap
	termPrefixRunes      = 4 // example tokens starting with this prefix of a term token do not overlap
	ruleScoreMillis      = 1_000
	observedScaleMillis  = 240
	editorialScaleMillis = 250
)

// rankMillis orders candidates of equal rule standing:
// 1000*ruleScore + floor(240*observed/1000) + floor(250*editorial/1000). Weights are 0..1000, so the boost is at
// most 490 and never overtakes a one-point rule difference.
func rankMillis(ruleScore, observed, editorial int) int {
	return ruleScoreMillis*ruleScore + observedScaleMillis*observed/maxWeight + editorialScaleMillis*editorial/maxWeight
}
