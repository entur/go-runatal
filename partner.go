package runatal

import "fmt"

// The partner edition serves partners, so a partner engine must never use a fact whose provenance is not
// proven permitted for partners. Load checks the whole decoded partner payload with checkPartner before it indexes
// anything and rejects the artifact in full on any violation: it never repairs, filters or partly installs a
// publication. The rules (doc/contract.adoc, Appendix A.7):
//
//   - A source is permitted only when its audience is exactly "open" or "partner" and its classification is absent
//     (or null) or exactly "open". Any other value, including a missing audience and any unknown or future value,
//     denies. Every catalog source must be permitted: a partner artifact carries no other source records.
//   - Every fact carries its own nonempty sourceIDs, all naming permitted catalog sources. Nothing inherits: an
//     omitted list is an error. The facts are concepts (their backing), preferred labels, alternative and hidden
//     labels (their status, abbreviationOf, perspectives and contexts included), examples, definitions, scope notes,
//     anchor associations, relation edges, standard content bundles and weight records, and the description of a
//     perspective, context or scheme when it has one.
//   - A relation's target is a concept in the payload, and so is itself fully checked.
//
// The remaining partner rules follow from these, because every fact in an accepted artifact is permitted: a
// concept has permitted backing and at least one permitted preferred label (the contract requires one) for its
// rendering fallback, and a derived standard or English entry and the standard display depend only on a permitted
// anchor association and permitted standard content.
//
// The builder enforces the core rule a second time while it indexes: in the partner edition resolve never inherits
// and accepts only permitted sources, so no code path can give a partner engine an inherited or unpermitted set.

// Partner rule reasons. Like every payload error, they name no value from the payload.
const (
	reasonOmitted       = "sourceIDs omitted; nothing inherits in the partner edition"
	reasonEmpty         = "sourceIDs explicitly empty"
	reasonUnknownSource = "names no catalog source"
	reasonNotPermitted  = "names a source that is not permitted for partners"
	reasonSourceDenied  = "source not permitted for partners: audience must be open or partner, classification absent or open"
	reasonNoTarget      = "names no concept in the payload"
)

// partnerError reports a violation of a partner rule. It matches ErrPartnerProvenance; Load also wraps it in
// ErrInvalidSnapshot.
func partnerError(reason string) error { return fmt.Errorf("%w: %s", ErrPartnerProvenance, reason) }

// Permitted audience and classification values. Comparison is exact: no case folding or trimming.
const (
	audienceOpen       = "open"
	audiencePartner    = "partner"
	classificationOpen = "open"
)

// permittedForPartners reports whether a catalog source may back facts served to partners.
func permittedForPartners(s *wireSource) bool {
	if s.Audience == nil || (*s.Audience != audienceOpen && *s.Audience != audiencePartner) {
		return false
	}
	return s.Classification == nil || *s.Classification == classificationOpen
}

// partnerCheck holds what checkPartner needs to resolve references.
type partnerCheck struct {
	permitted map[string]bool     // source ID -> permitted; false when any record with that ID is not
	concepts  map[string]struct{} // concept IDs in the payload
}

// checkPartner applies the partner rules to a decoded partner payload. It reports the first violation by field
// path: facts first, in payload order, then the catalog, so the error names the fact that depends on an
// unpermitted source when there is one.
func checkPartner(w *wirePayload) error {
	pc := partnerCheck{
		permitted: make(map[string]bool, len(w.Sources)),
		concepts:  make(map[string]struct{}, len(w.Concepts)),
	}
	for i := range w.Sources {
		s := &w.Sources[i]
		prev, seen := pc.permitted[s.ID]
		pc.permitted[s.ID] = permittedForPartners(s) && (prev || !seen)
	}
	for i := range w.Concepts {
		pc.concepts[w.Concepts[i].ID] = struct{}{}
	}
	if err := pc.facts(w); err != nil {
		return err
	}
	for i := range w.Sources {
		if !permittedForPartners(&w.Sources[i]) {
			return at(partnerError(reasonSourceDenied), "sources[%d]", i)
		}
	}
	return nil
}

func (pc *partnerCheck) facts(w *wirePayload) error {
	for i := range w.Perspectives {
		p := &w.Perspectives[i]
		if err := pc.described(p.Description, p.SourceIDs); err != nil {
			return at(err, "perspectives[%d].sourceIDs", i)
		}
	}
	for _, list := range []struct {
		name string
		refs []wireRef
	}{{"contexts", w.Contexts}, {"schemes", w.Schemes}} {
		for i := range list.refs {
			r := &list.refs[i]
			if err := pc.described(r.Description, r.SourceIDs); err != nil {
				return at(err, "%s[%d].sourceIDs", list.name, i)
			}
		}
	}
	for i := range w.Standards {
		if err := pc.own(w.Standards[i].SourceIDs); err != nil {
			return at(err, "standards[%d].sourceIDs", i)
		}
	}
	for i := range w.Concepts {
		if err := pc.concept(&w.Concepts[i]); err != nil {
			return at(err, "concepts[%d]", i)
		}
	}
	for i := range w.Weights {
		if err := pc.own(w.Weights[i].SourceIDs); err != nil {
			return at(err, "weights[%d].sourceIDs", i)
		}
	}
	return nil
}

// concept checks every fact of one concept. Its errors are relative to the concept.
func (pc *partnerCheck) concept(c *wireConcept) error {
	if err := pc.own(c.SourceIDs); err != nil {
		return at(err, "sourceIDs")
	}
	for i := range c.PreferredLabels {
		if err := pc.own(c.PreferredLabels[i].SourceIDs); err != nil {
			return at(err, "preferredLabels[%d].sourceIDs", i)
		}
	}
	for i := range c.Labels {
		l := &c.Labels[i]
		if err := pc.own(l.SourceIDs); err != nil {
			return at(err, "labels[%d].sourceIDs", i)
		}
		for j := range l.Examples {
			if err := pc.own(l.Examples[j].SourceIDs); err != nil {
				return at(err, "labels[%d].examples[%d].sourceIDs", i, j)
			}
		}
	}
	for _, list := range []struct {
		name  string
		notes []wireNote
	}{{"definitions", c.Definitions}, {"scopeNotes", c.ScopeNotes}} {
		for i := range list.notes {
			if err := pc.own(list.notes[i].SourceIDs); err != nil {
				return at(err, "%s[%d].sourceIDs", list.name, i)
			}
		}
	}
	for i := range c.Anchors {
		if err := pc.own(c.Anchors[i].SourceIDs); err != nil {
			return at(err, "anchors[%d].sourceIDs", i)
		}
	}
	for i := range c.Relations {
		r := &c.Relations[i]
		if err := pc.own(r.SourceIDs); err != nil {
			return at(err, "relations[%d].sourceIDs", i)
		}
		if _, ok := pc.concepts[r.TargetID]; !ok {
			return at(partnerError(reasonNoTarget), "relations[%d].targetID", i)
		}
	}
	return nil
}

// own checks a fact's own sourceIDs: present, nonempty and naming only permitted catalog sources. Its errors are
// relative to the list.
func (pc *partnerCheck) own(l idList) error {
	if !l.present {
		return partnerError(reasonOmitted)
	}
	if len(l.ids) == 0 {
		return partnerError(reasonEmpty)
	}
	for j, id := range l.ids {
		ok, known := pc.permitted[id]
		switch {
		case !known:
			return at(partnerError(reasonUnknownSource), "[%d]", j)
		case !ok:
			return at(partnerError(reasonNotPermitted), "[%d]", j)
		}
	}
	return nil
}

// described checks the sourceIDs of a perspective, context or scheme. They are required with a description and
// checked whenever present.
func (pc *partnerCheck) described(description *string, l idList) error {
	if description == nil && !l.present {
		return nil
	}
	return pc.own(l)
}
