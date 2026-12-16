package runatal

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// preparedQuery is a validated, normalised query.
type preparedQuery struct {
	term         string
	normalized   string // the term's lookup key form (normalize), used to group misses
	termTokens   []string
	termPrefixes []string // first termPrefixRunes runes of each term token
	phraseTokens []string // tokens of the phrase, or of the term when the phrase is empty
	sender       int      // perspective index, -1 when absent
	recipient    int      // perspective index, -1 when absent; falls back to the sender
	contexts     []int    // sorted distinct context indexes
}

func (e *Engine) prepareQuery(q Query) (preparedQuery, error) {
	var p preparedQuery
	var err error
	if p.normalized, p.termTokens, err = termLimits().prepare(q.Term); err != nil {
		return p, fmt.Errorf("%w: term: %w", ErrInvalidInput, err)
	}
	p.term = q.Term
	p.phraseTokens = p.termTokens
	if q.Phrase != "" {
		if _, p.phraseTokens, err = phraseLimits().prepare(q.Phrase); err != nil {
			return p, fmt.Errorf("%w: phrase: %w", ErrInvalidInput, err)
		}
	}
	if p.sender, err = e.perspective(q.Sender); err != nil {
		return p, fmt.Errorf("%w: sender: %w", ErrInvalidInput, err)
	}
	if p.recipient, err = e.perspective(q.Recipient); err != nil {
		return p, fmt.Errorf("%w: recipient: %w", ErrInvalidInput, err)
	}
	if p.recipient < 0 {
		p.recipient = p.sender
	}
	for _, id := range q.Contexts {
		if err := checkQueryID(id); err != nil {
			return p, fmt.Errorf("%w: context: %w", ErrInvalidInput, err)
		}
		i, ok := e.contexts[id]
		if !ok {
			return p, fmt.Errorf("%w: unknown context %q", ErrInvalidInput, id)
		}
		if !slices.Contains(p.contexts, i) {
			if len(p.contexts) == maxQueryContexts {
				return p, fmt.Errorf("%w: more than %d distinct contexts", ErrInvalidInput, maxQueryContexts)
			}
			p.contexts = append(p.contexts, i)
		}
	}
	slices.Sort(p.contexts)
	for _, t := range p.termTokens {
		p.termPrefixes = append(p.termPrefixes, firstRunes(t, termPrefixRunes))
	}
	return p, nil
}

func (e *Engine) perspective(id string) (int, error) {
	if id == "" {
		return -1, nil
	}
	if err := checkQueryID(id); err != nil {
		return -1, err
	}
	i, ok := e.perspectives[id]
	if !ok {
		return -1, fmt.Errorf("unknown perspective %q", id)
	}
	return i, nil
}

// sense is the best-scoring entry of one concept, with the cue evidence that contributed to its score.
type sense struct {
	concept int
	entry   int
	score   int
	reasons []Reason
	example int  // index of the example that gave the example cue, -1 when none
	domain  bool // the same-domain cue applied
}

// Lookup suggests the meanings of q.Term. It returns ErrInvalidInput for a query that breaks the input rules.
//
// Lookup tries the whole key after the token forms under prototype-v1 and before them under prototype-v2.
// If both miss, it tries exact StandardPointers, then inflection with punctuation preserved. Under prototype-v2
// an unknown compound whose parts are both known can then give the meanings of its last part, each with
// confidence low and basis compound-head. Otherwise the term is missing.
//
// Scoring (the snapshot's rules profile): the first dictionary form found in the index selects the entries; each
// entry is scored by status, sender, context, example cue and same-domain cue; the best entry per concept wins (first
// on ties); concepts sharing a first exact anchor collapse to the best one. Ambiguity and the shortlist come from the
// integer rule score; weights only order candidates through rankMillis.
func (e *Engine) Lookup(q Query) (Result, error) {
	p, err := e.prepareQuery(q)
	if err != nil {
		return Result{}, err
	}
	res := Result{NormalizedTerm: p.normalized, Candidates: []Candidate{}, Alternatives: []Candidate{}, Snapshot: e.meta}
	v2 := e.meta.RulesVersion == rulesV2
	var hits []int
	probe := func(forms []string, skipWhole bool) {
		for _, form := range forms {
			if skipWhole && form == p.normalized {
				continue
			}
			if h, ok := e.words[form]; ok {
				res.MatchedForm, hits = form, h
				break
			}
		}
	}
	if v2 {
		probe([]string{p.normalized}, false)
	}
	if len(hits) == 0 {
		probe(e.dictionaryForms(&p, v2), v2)
	}
	if len(hits) == 0 && !v2 {
		probe([]string{p.normalized}, false)
	}
	compound := false
	if len(hits) == 0 {
		if ps, ok := e.pointers[p.normalized]; ok {
			res.MatchedForm = p.normalized
			res.StandardPointers = make([]StandardPointer, len(ps))
			for i := range ps {
				res.StandardPointers[i] = StandardPointer{Standard: ps[i].ref, Sources: e.sourcesAt(ps[i].sources)}
			}
			return res, nil
		}
		if p.normalized != strings.Join(p.termTokens, " ") && !(v2 && allCapitals(p.term)) {
			probe(e.vocab.lemmatize(strings.Split(p.normalized, " ")), true)
		} else if v2 {
			res.MatchedForm, hits = e.compoundHead(&p)
			compound = len(hits) > 0
		}
		if len(hits) == 0 {
			res.Missing = true
			return res, nil
		}
	}
	ranked, cues := e.rank(&p, hits, v2)
	ambiguous := len(ranked) > 1 && ranked[0].score-ranked[1].score < ambiguityGap
	short := 1
	if ambiguous {
		for short < len(ranked) && ranked[0].score-ranked[short].score < ambiguityGap {
			short++
		}
	}
	res.Ambiguous = ambiguous
	scratch := e.newScratch(cues)
	for i := range ranked {
		c := e.candidate(&p, &ranked[i], scratch)
		c.Confidence = confidence(ranked, i, i < short, ambiguous, v2, compound)
		if i < short {
			res.Candidates = append(res.Candidates, c)
		} else {
			res.Alternatives = append(res.Alternatives, c)
		}
	}
	byRank := func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(b.RankMillis, a.RankMillis), cmp.Compare(a.ConceptID, b.ConceptID))
	}
	slices.SortStableFunc(res.Candidates, byRank)
	slices.SortStableFunc(res.Alternatives, byRank)
	return res, nil
}

// dictionaryForms returns the initial token forms ("Matching"). An all-capitals term under prototype-v2
// gets only its joined tokens. Lookup handles the whole key and the later pass that preserves punctuation.
func (e *Engine) dictionaryForms(p *preparedQuery, v2 bool) []string {
	if v2 && allCapitals(p.term) {
		return []string{strings.Join(p.termTokens, " ")}
	}
	return e.vocab.lemmatize(p.termTokens)
}

// compoundHead returns the head of an unknown compound and its eligible entries, or "" and nil ("Matching",
// prototype-v2). The term must be one token of letters that is not all capitals. Every split leaves at least
// minCompoundRunes runes on each side; the modifier is an eligible key as written or without one linking s or e, and
// the head is the first lemma candidate of the right part with at least minCompoundRunes runes and eligible entries.
// All splits with a modifier and a head must give the same head.
func (e *Engine) compoundHead(p *preparedQuery) (string, []int) {
	key := p.normalized
	if allCapitals(p.term) || strings.IndexFunc(key, func(r rune) bool { return !unicode.IsLetter(r) }) >= 0 {
		return "", nil
	}
	n := utf8.RuneCountInString(key)
	head, left := "", 0
	for at := range key {
		if left >= minCompoundRunes && n-left >= minCompoundRunes && e.isModifier(key[:at]) {
			for _, form := range e.vocab.lemmaCandidates(key[at:]) {
				if utf8.RuneCountInString(form) < minCompoundRunes || !slices.ContainsFunc(e.words[form], e.eligible) {
					continue
				}
				if head != "" && head != form {
					return "", nil
				}
				head = form
				break
			}
		}
		left++
	}
	if head == "" {
		return "", nil
	}
	hits := slices.DeleteFunc(slices.Clone(e.words[head]), func(ei int) bool { return !e.eligible(ei) })
	return head, hits
}

// isModifier reports whether the left part of a compound split has an eligible entry under its own key, as written
// or without one linking s or e that leaves at least minCompoundRunes runes.
func (e *Engine) isModifier(left string) bool {
	if slices.ContainsFunc(e.words[left], e.eligible) {
		return true
	}
	stem, ok := strings.CutSuffix(left, "s")
	if !ok {
		stem, ok = strings.CutSuffix(left, "e")
	}
	return ok && utf8.RuneCountInString(stem) >= minCompoundRunes && slices.ContainsFunc(e.words[stem], e.eligible)
}

// eligible reports whether entry ei is evidence for a compound split: status primary, preferred or admitted, Bokmål
// or without a language, and without a recognized abbreviationOf.
func (e *Engine) eligible(ei int) bool {
	en := &e.entries[ei]
	return (en.status == statusPref || en.status == statusPreferred || en.status == statusAdmitted) &&
		(en.language == "" || en.language == "nb") && en.abbreviationOf == ""
}

// rank scores the hits, keeps the best entry per concept, collapses concepts by referent and returns the
// representatives sorted by descending rule score, then concept ID. v2 selects the prototype-v2 rules.
func (e *Engine) rank(p *preparedQuery, hits []int, v2 bool) ([]sense, map[int]*deps) {
	cues := e.cueSchemes(p)
	phrase := shapePhrase(p.phraseTokens)
	var senses []sense
	pos := map[int]int{}
	var tagged []int // concepts with a hit tagged for the sender (at most two kept), prototype-v2 with a sender only
	if v2 && p.sender >= 0 {
		for _, ei := range hits {
			if en := &e.entries[ei]; contains(en.by, p.sender) && !slices.Contains(tagged, en.concept) && len(tagged) < 2 {
				tagged = append(tagged, en.concept)
			}
		}
	}
	for _, ei := range hits {
		en := &e.entries[ei]
		status := en.status
		if status == statusPreferred && (p.sender >= 0 || v2) && len(en.by) > 0 && !contains(en.by, p.sender) {
			status = statusAdmitted // preferred only for the perspectives on the word
		}
		score := status.rank(v2)
		reasons := []Reason{{Code: ReasonStatus, Value: status.String(), Points: score}}
		if p.sender >= 0 && (contains(en.by, p.sender) || v2 && en.status == statusPref && rivalTagged(tagged, en.concept)) {
			score += senderPoints
			reasons = append(reasons, Reason{Code: ReasonSender, Value: e.perspectiveID(p.sender), Points: senderPoints})
		}
		if len(en.ctx) > 0 && len(p.contexts) > 0 {
			if overlaps(en.ctx, p.contexts) {
				score += contextPoints
				reasons = append(reasons, Reason{Code: ReasonContextMatch, Points: contextPoints})
			} else {
				score -= contextPoints
				reasons = append(reasons, Reason{Code: ReasonContextMismatch, Points: -contextPoints})
			}
		}
		cue, example := exampleCue(en.examples, p.termPrefixes, &phrase)
		if cue > 0 {
			score += cue
			reasons = append(reasons, Reason{Code: ReasonExampleCue, Points: cue})
		}
		_, domain := cues[e.concepts[en.concept].scheme]
		if domain {
			score += sameDomainPoints
			reasons = append(reasons, Reason{Code: ReasonSameDomain, Points: sameDomainPoints})
		}
		i, seen := pos[en.concept]
		switch {
		case !seen:
			pos[en.concept] = len(senses)
			senses = append(senses, sense{en.concept, ei, score, reasons, example, domain})
		case score > senses[i].score:
			senses[i] = sense{en.concept, ei, score, reasons, example, domain}
		}
	}
	byScore := func(a, b sense) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(e.concepts[a.concept].id, e.concepts[b.concept].id))
	}
	slices.SortStableFunc(senses, byScore)
	ranked := senses[:0:0]
	referents := map[string]struct{}{}
	for _, s := range senses {
		ref := e.concepts[s.concept].referent
		if _, dup := referents[ref]; dup {
			continue
		}
		referents[ref] = struct{}{}
		ranked = append(ranked, s)
	}
	return ranked, cues
}

// rivalTagged reports whether a concept other than c has a hit tagged for the sender; tagged holds up to two such
// concepts, so one of them differs from c unless every tagged hit is c's own.
func rivalTagged(tagged []int, c int) bool {
	return slices.ContainsFunc(tagged, func(t int) bool { return t != c })
}

// cueSchemes returns the schemes of single-word entries for the phrase's lemmas (excluding the term's own tokens)
// longer than cueMinRunes runes, each with the evidence for its same-domain cue: the sources of those entries and
// of their concepts (which place them in the scheme). The work and the sets kept are bounded by the phrase's
// tokens, their lemma candidates and the per-form fanout; the sets themselves are shared with the engine.
func (e *Engine) cueSchemes(p *preparedQuery) map[int]*deps {
	out := map[int]*deps{}
	seen := map[string]struct{}{}
	for _, t := range p.phraseTokens {
		if slices.Contains(p.termTokens, t) {
			continue
		}
		for _, l := range e.vocab.lemmaCandidates(t) {
			if _, dup := seen[l]; dup || utf8.RuneCountInString(l) <= cueMinRunes {
				continue
			}
			seen[l] = struct{}{}
			for _, ei := range e.words[l] {
				en := &e.entries[ei]
				c := &e.concepts[en.concept]
				d := out[c.scheme]
				if d == nil {
					d = &deps{}
					out[c.scheme] = d
				}
				d.add(c.sources, en.sources, en.standardSources)
			}
		}
	}
	return out
}

// phraseShape is the phrase prepared for the example cue.
type phraseShape struct {
	hasNumber bool
	words     map[string]struct{} // non-number tokens longer than overlapMinRunes runes
}

func shapePhrase(toks []string) phraseShape {
	s := phraseShape{words: map[string]struct{}{}}
	for _, t := range toks {
		if hasDecimalDigit(t) {
			s.hasNumber = true
		} else if utf8.RuneCountInString(t) > overlapMinRunes {
			s.words[t] = struct{}{}
		}
	}
	return s
}

// exampleCue returns the best example score and the index of the first example with that score (-1 when the
// score is 0): 2 when both the example and the phrase have a number-shaped token, plus up to 2 for overlapping
// words that do not start with a term token's prefix.
func exampleCue(examples []exampleShape, termPrefixes []string, phrase *phraseShape) (best, at int) {
	at = -1
	for i := range examples {
		x := &examples[i]
		score := 0
		if x.hasNumber && phrase.hasNumber {
			score = numberShapePoints
		}
		overlap := 0
	words:
		for _, w := range x.words {
			for _, prefix := range termPrefixes {
				if len(w) >= len(prefix) && w[:len(prefix)] == prefix {
					continue words
				}
			}
			if _, ok := phrase.words[w]; ok {
				overlap++
			}
		}
		score += min(maxOverlapPoints, overlap)
		if score > best {
			best, at = score, i
		}
	}
	return best, at
}

// confidence gives the categorical confidence of ranked[i]; v2 selects the prototype-v2 rules, and compound marks
// the senses of a compound's head, which are all low.
func confidence(ranked []sense, i int, shortlisted, ambiguous, v2, compound bool) Confidence {
	margin, found := 0, false
	for j := range ranked {
		if d := ranked[i].score - ranked[j].score; j != i && (!found || d < margin) {
			margin, found = d, true
		}
	}
	switch {
	case compound:
		return Confidence{ConfidenceLow, BasisCompoundHead, margin}
	case !shortlisted:
		return Confidence{ConfidenceLow, BasisAlternative, margin}
	case ambiguous:
		return Confidence{ConfidenceLow, BasisAmbiguous, margin}
	case len(ranked) == 1 && v2 && slices.ContainsFunc(ranked[i].reasons, func(r Reason) bool { return r.Code == ReasonContextMismatch }):
		return Confidence{ConfidenceLow, BasisSoleReferent, margin}
	case len(ranked) == 1:
		return Confidence{ConfidenceMedium, BasisSoleReferent, margin}
	}
	for _, r := range ranked[i].reasons {
		if r.Code == ReasonExampleCue || r.Code == ReasonContextMatch {
			return Confidence{ConfidenceHigh, BasisMarginWithCue, margin}
		}
	}
	return Confidence{ConfidenceMedium, BasisMarginNoCue, margin}
}

// candidate renders one representative sense.
func (e *Engine) candidate(p *preparedQuery, s *sense, scratch *lookupScratch) Candidate {
	c := &e.concepts[s.concept]
	en := &e.entries[s.entry]
	var d deps
	preferred, text := e.render(p, c, en, &d)
	out := Candidate{
		ConceptID:      c.id,
		PreferredLabel: preferred,
		Text:           text,
		Definition:     c.definition.text,
		Scope:          c.scope.text,
		RuleScore:      s.score,
		Observed:       en.observed,
		Editorial:      en.editorial,
		RankMillis:     rankMillis(s.score, en.observed, en.editorial),
		Reasons:        slices.Clone(s.reasons),
	}
	d.add(c.sources, en.sources, en.standardSources, en.weightSources)
	if c.standard != nil {
		ref := c.standard.ref
		out.StandardName, out.Standard = ref.Name, &ref
		d.add(c.standard.association, c.standard.content)
	}
	if c.definition.text != "" {
		d.add(c.definition.sources)
	}
	if c.scope.text != "" {
		d.add(c.scope.sources)
	}
	if s.example >= 0 {
		d.add(en.examples[s.example].sources)
	}
	if s.domain {
		d.add(scratch.cueEvidence(c.scheme))
	}
	var detail deps
	out.Labels = e.labelRows(s, scratch, &detail)
	out.Related = make([]Related, 0, len(c.related))
	for _, r := range c.related {
		t := &e.concepts[r.target]
		out.Related = append(out.Related, Related{Kind: r.kind, ConceptID: t.id, Term: t.prefFallback})
		detail.add(r.sources, t.sources, t.prefFallbackSources)
	}
	idx := scratch.union.collect(&d)
	n := len(idx)
	idx = scratch.union.collect(&detail)
	out.Sources, out.DetailSources = e.sourcesAt(idx[:n]), e.sourcesAt(idx[n:])
	scratch.union.reset()
	return out
}

// labelRows lists the written forms of s's concept (doc/contract.adoc, "Result") and adds the sources of each row to
// d: the selected entry first and matched, then the concept's other visible entries in index order. Under
// prototype-v1 a hidden selected entry shows only its marker, form, language and status; under prototype-v2 no
// hidden entry is listed. Derived rows share the lookup's copy of the
// standard vocabulary perspective IDs.
func (e *Engine) labelRows(s *sense, scratch *lookupScratch, d *deps) []Label {
	c := &e.concepts[s.concept]
	v2 := e.meta.RulesVersion == rulesV2
	rows := make([]Label, 0, c.endEntry-c.firstEntry)
	row := func(ei, example int) {
		en := &e.entries[ei]
		if en.hidden && v2 {
			return
		}
		l := Label{Matched: ei == s.entry, Form: en.form, Language: en.language, Status: en.status.String()}
		d.add(en.sources, en.standardSources)
		if en.hidden {
			rows = append(rows, l)
			return
		}
		switch {
		case en.status == statusStandard: // every derived entry has the standard vocabulary perspectives
			l.Type = LabelStandardName
			if en.language == "en" {
				l.Type = LabelTranslation
			}
			if scratch.vocab == nil {
				scratch.vocab = idsAt(en.by, e.perspectiveIDs)
			}
			l.Perspectives = scratch.vocab
		case en.abbreviationOf != "":
			l.Type, l.AbbreviationOf = LabelAbbreviation, en.abbreviationOf
			fallthrough
		default:
			l.Perspectives = idsAt(en.by, e.perspectiveIDs)
		}
		l.Contexts = idsAt(en.ctx, e.contextIDs)
		if example < len(en.examples) {
			l.Example = en.examples[example].text
			d.add(en.examples[example].sources)
		}
		rows = append(rows, l)
	}
	row(s.entry, max(s.example, 0))
	for ei := c.firstEntry; ei < c.endEntry; ei++ {
		if ei != s.entry && !e.entries[ei].hidden {
			row(ei, 0)
		}
	}
	return rows
}

// idsAt returns the IDs at the given indexes as a fresh list, nil when there are none.
func idsAt(idx []int, ids []string) []string {
	if len(idx) == 0 {
		return nil
	}
	out := make([]string, len(idx))
	for j, i := range idx {
		out[j] = ids[i]
	}
	return out
}

func (e *Engine) perspectiveID(i int) string { return e.perspectiveIDs[i] }

func overlaps(a, b []int) bool {
	for _, x := range a {
		if contains(b, x) {
			return true
		}
	}
	return false
}

// deps collects the shared source sets a candidate depends on. The engine stores no unions; a lookup builds one
// per candidate, so retained provenance stays bounded by the payload. A set added twice (interned sets are shared)
// is kept once.
type deps struct {
	sets [][]int
	seen map[setKey]struct{}
}

type setKey struct {
	first *int
	n     int
}

func (d *deps) add(sets ...[]int) {
	for _, s := range sets {
		if len(s) == 0 {
			continue
		}
		k := setKey{&s[0], len(s)}
		if _, dup := d.seen[k]; dup {
			continue
		}
		if d.seen == nil {
			d.seen = map[setKey]struct{}{}
		}
		d.seen[k] = struct{}{}
		d.sets = append(d.sets, s)
	}
}

// sourceUnion is query-local scratch for unioning source sets: one mark per catalog source and the list of marked
// indexes. A lookup reuses it for every candidate, so union scratch is bounded by the catalog's distinct sources,
// not by the summed lengths of overlapping sets.
type sourceUnion struct {
	mark []bool
	idx  []int
}

func newSourceUnion(catalog int) *sourceUnion { return &sourceUnion{mark: make([]bool, catalog)} }

// collect marks the indexes of d's sets and returns the distinct ones in first-seen order. The result is valid
// until reset.
func (u *sourceUnion) collect(d *deps) []int {
	for _, s := range d.sets {
		for _, i := range s {
			if !u.mark[i] {
				u.mark[i] = true
				u.idx = append(u.idx, i)
			}
		}
	}
	return u.idx
}

// reset clears the marks set since the last reset, in time proportional to their number.
func (u *sourceUnion) reset() {
	for _, i := range u.idx {
		u.mark[i] = false
	}
	u.idx = u.idx[:0]
}

// sourcesAt returns the catalog sources at the distinct indexes idx as fresh copies, ordered by ID.
func (e *Engine) sourcesAt(idx []int) []Source {
	out := make([]Source, len(idx))
	for j, i := range idx {
		out[j] = e.sources[i]
	}
	slices.SortFunc(out, func(a, b Source) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// lookupScratch is the per-lookup state shared by its candidates: the union scratch and the same-domain cue
// evidence, unioned at most once per scheme.
type lookupScratch struct {
	union    *sourceUnion
	cues     map[int]*deps
	cueUnion map[int][]int
	vocab    []string // the standard vocabulary perspective IDs, copied once and shared by the result's derived rows
}

func (e *Engine) newScratch(cues map[int]*deps) *lookupScratch {
	return &lookupScratch{union: newSourceUnion(len(e.sources)), cues: cues, cueUnion: map[int][]int{}}
}

// cueEvidence returns the distinct source indexes supporting the same-domain cue in scheme, computed on first use.
func (s *lookupScratch) cueEvidence(scheme int) []int {
	if u, ok := s.cueUnion[scheme]; ok {
		return u
	}
	var u []int
	if d := s.cues[scheme]; d != nil {
		u = slices.Clone(s.union.collect(d))
		s.union.reset()
	}
	s.cueUnion[scheme] = u
	return u
}
