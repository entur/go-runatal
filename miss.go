package runatal

import (
	"slices"
	"time"
)

// Miss is the record a host saves when a lookup finds neither a meaning nor a standard pointer for a term, or answers
// only with the last part of an unknown compound, so curators can see which words people search for that Runatal
// does not know yet (doc/contract.adoc, "Missing words").
//
// A Miss holds only the normalised term, the perspectives, the contexts and the snapshot it was looked up in.
// It never holds the phrase the term appeared in, and the host adds no user identity: a host may add its own
// service name and, on a partner host, the partner organisation, as columns of its own.
type Miss struct {
	At                   time.Time `json:"at"`
	NormalizedTerm       string    `json:"normalizedTerm"`
	Sender               string    `json:"sender,omitempty"`
	Recipient            string    `json:"recipient,omitempty"`
	Contexts             []string  `json:"contexts,omitempty"`
	Edition              Edition   `json:"edition"`
	Sequence             int64     `json:"sequence"`
	NormalizationVersion string    `json:"normalizationVersion"`
}

// NewMiss returns the miss record for a lookup that missed (r.Missing) or whose first candidate has basis
// BasisCompoundHead: the whole term is still a wanted word. It returns false when the lookup found a meaning of the
// term or a standard pointer. q is the query that produced r; at is the time of the lookup, stored in UTC.
func NewMiss(q Query, r Result, at time.Time) (Miss, bool) {
	if !r.Missing && (len(r.Candidates) == 0 || r.Candidates[0].Confidence.Basis != BasisCompoundHead) {
		return Miss{}, false
	}
	recipient := q.Recipient
	if recipient == "" {
		recipient = q.Sender
	}
	contexts := slices.Clone(q.Contexts)
	slices.Sort(contexts)
	contexts = slices.Compact(contexts)
	return Miss{
		At:                   at.UTC(),
		NormalizedTerm:       r.NormalizedTerm,
		Sender:               q.Sender,
		Recipient:            recipient,
		Contexts:             contexts,
		Edition:              r.Snapshot.Edition,
		Sequence:             r.Snapshot.Sequence,
		NormalizationVersion: r.Snapshot.NormalizationVersion,
	}, true
}
