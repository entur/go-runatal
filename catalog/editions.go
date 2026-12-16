package catalog

import "slices"

const withheldID = "withheld"

// project strips storage fields in both editions. Only the partner projection
// filters records and resolves inheritance, after Load checked the full graph.
func project(c Catalog, partner bool) Catalog {
	var out Catalog
	permitted := map[string]bool{}
	out.Sources = selectRows(c.Sources, func(s *Source) bool {
		s.Position = 0
		if partner && (s.Audience == nil || (*s.Audience != "open" && *s.Audience != "partner") ||
			(s.Classification != nil && *s.Classification != "open")) {
			return false
		}
		permitted[s.ID] = true
		return true
	})

	withheld := false
	cite := func(ids *SourceIDs, parent SourceIDs) {
		if !partner {
			return
		}
		evidence := *ids
		if evidence == nil {
			evidence = parent
		}
		if len(evidence) == 0 {
			return
		}
		*ids = selectRows(evidence, func(id *string) bool { return permitted[*id] })
		if len(*ids) == 0 {
			withheld = true
			*ids = SourceIDs{withheldID}
		}
	}
	describe := func(text **string, ids *SourceIDs) {
		if partner && (*text == nil || *ids == nil) {
			*text, *ids = nil, nil
			return
		}
		cite(ids, nil)
	}
	perspectives, contexts, schemes, standards := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	out.Perspectives = selectRows(c.Perspectives, func(r *Perspective) bool {
		if partner && r.Internal {
			return false
		}
		r.Position, r.Internal = 0, false
		describe(&r.Description, &r.SourceIDs)
		perspectives[r.ID] = true
		return true
	})
	refs := func(rows []Ref, kept map[string]bool) []Ref {
		return selectRows(rows, func(r *Ref) bool {
			if partner && r.Internal {
				return false
			}
			r.Position, r.Internal = 0, false
			describe(&r.Description, &r.SourceIDs)
			kept[r.ID] = true
			return true
		})
	}
	out.Contexts = refs(c.Contexts, contexts)
	out.Schemes = refs(c.Schemes, schemes)
	out.Standards = selectRows(c.Standards, func(s *Standard) bool {
		if partner && s.Internal {
			return false
		}
		s.Position, s.Internal = 0, false
		cite(&s.SourceIDs, nil)
		standards[s.ID] = true
		return true
	})

	// Relations can point forward. Decide all target IDs before visiting edges.
	concepts := map[string]bool{}
	for _, k := range c.Concepts {
		if !partner || (!k.Internal && schemes[k.SchemeID] &&
			slices.ContainsFunc(k.PreferredLabels, func(l PreferredLabel) bool { return !l.Internal })) {
			concepts[k.ID] = true
		}
	}
	fact := func(internal *bool, ids *SourceIDs, parent SourceIDs) bool {
		if partner && *internal {
			return false
		}
		*internal = false
		cite(ids, parent)
		return true
	}
	out.Concepts = selectRows(c.Concepts, func(k *Concept) bool {
		if !concepts[k.ID] {
			return false
		}
		k.Position, k.Internal = 0, false
		own := k.SourceIDs
		cite(&k.SourceIDs, nil)
		k.PreferredLabels = selectRows(k.PreferredLabels, func(l *PreferredLabel) bool {
			return fact(&l.Internal, &l.SourceIDs, own)
		})
		k.Labels = selectRows(k.Labels, func(l *Label) bool {
			if partner && (!allKept(l.Perspectives, perspectives) || !allKept(l.Contexts, contexts)) {
				return false
			}
			inherited := l.SourceIDs
			if inherited == nil {
				inherited = own
			}
			if !fact(&l.Internal, &l.SourceIDs, own) {
				return false
			}
			l.Examples = selectRows(l.Examples, func(e *Example) bool {
				return fact(&e.Internal, &e.SourceIDs, inherited)
			})
			return true
		})
		note := func(n *Note) bool { return fact(&n.Internal, &n.SourceIDs, own) }
		k.Definitions = selectRows(k.Definitions, note)
		k.ScopeNotes = selectRows(k.ScopeNotes, note)
		k.Anchors = selectRows(k.Anchors, func(a *Anchor) bool {
			return (!partner || standards[a.StandardID]) && fact(&a.Internal, &a.SourceIDs, own)
		})
		k.Relations = selectRows(k.Relations, func(r *Relation) bool {
			return (!partner || (concepts[r.TargetID] && r.SourceIDs != nil)) && fact(&r.Internal, &r.SourceIDs, nil)
		})
		return true
	})
	if withheld {
		out.Sources = append(out.Sources, Source{Record: Record{ID: withheldID},
			Title: "Kilden er intern og vises ikke", Audience: new("partner")})
	}
	return out
}

func allKept(ids []string, kept map[string]bool) bool {
	return !slices.ContainsFunc(ids, func(id string) bool { return !kept[id] })
}

// selectRows edits copies, preserving both curated order and omitted lists.
func selectRows[T any](rows []T, keep func(*T) bool) []T {
	if rows == nil {
		return nil
	}
	out := make([]T, 0, len(rows))
	for _, r := range rows {
		if keep(&r) {
			out = append(out, r)
		}
	}
	return out
}
