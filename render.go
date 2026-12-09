package runatal

// Rendering (doc/contract.adoc, "Rendering"). prototype-v2 never shows a hidden matched form.

// official returns the recipient- and context-specific preferred form of c and the sources of the label it came
// from: the curated "preferred" Bokmål (or language-less, or hidden) label for the recipient and contexts, with
// context-specific labels first and then the lowest form; else the standard name in standardTerm mode; else the
// Bokmål preferred label (or the first preferred label).
func (e *Engine) official(c *concept, recipient int, contexts []int) (string, [][]int) {
	found, bestRank, bestForm := false, 0, ""
	var bestSources [][]int
	for i := range c.labels {
		l := &c.labels[i]
		if !l.preferred || (l.language != "" && l.language != "nb" && !l.hidden) {
			continue
		}
		if len(l.by) > 0 && (recipient < 0 || !contains(l.by, recipient)) {
			continue
		}
		if len(l.ctx) > 0 && !overlaps(l.ctx, contexts) {
			continue
		}
		rank := 1
		if len(l.ctx) > 0 {
			rank = 0
		}
		if !found || rank < bestRank || (rank == bestRank && l.form < bestForm) {
			found, bestRank, bestForm, bestSources = true, rank, l.form, [][]int{l.sources}
		}
	}
	if found {
		return bestForm, bestSources
	}
	if c.standardMode && c.standard != nil {
		return c.standard.ref.Name, [][]int{c.standard.association, c.standard.content}
	}
	return c.prefFallback, [][]int{c.prefFallbackSources}
}

// translation returns the Bokmål preferred label when head is the standard name and differs from it
// (DatedServiceJourney -> datert avgang) with its sources, else "".
func (e *Engine) translation(c *concept, head string) (string, []int) {
	if c.prefNb != "" && c.standard != nil && head == c.standard.ref.Name && normalize(c.prefNb) != normalize(head) {
		return c.prefNb, c.prefNbSources
	}
	return "", nil
}

// render returns the preferred label and the rendered text of one sense: the recipient's head term with the
// sender's base form in parentheses when it is another word. Rendering contexts are the union of the query's
// contexts and the matched label's contexts. It adds to d the sources of the preferred label (always emitted as
// PreferredLabel) and of a translation that appears in the text.
func (e *Engine) render(p *preparedQuery, c *concept, en *entry, d *deps) (preferred, text string) {
	contexts := unionSorted(p.contexts, en.ctx)
	official, sources := e.official(c, p.recipient, contexts)
	d.add(sources...)
	standardTerm := p.recipient >= 0 && e.standardTerm[p.recipient]
	same := e.vocab.sameWord
	given := en.form                                          // the base form of what the sender wrote: "avgangen" -> "avgang"
	showGiven := !en.hidden || e.meta.RulesVersion != rulesV2 // prototype-v2 never shows a hidden form
	var head, gloss string                                    // gloss "" means none
	if standardTerm && c.standard != nil {
		head = c.standard.ref.Name
		switch {
		case showGiven && !same(given, head) && !same(given, official):
			gloss = given
		case !same(official, head):
			gloss = official
		}
	} else {
		head = official
		if showGiven && (en.hidden || !same(given, head)) {
			gloss = given
		}
	}
	tr, trSources := e.translation(c, head)
	glossIsTranslation := false
	trOrNUL := tr
	if trOrNUL == "" {
		trOrNUL = "\x00"
	}
	if gloss == "" || same(gloss, trOrNUL) {
		if tr != "" {
			gloss, glossIsTranslation = tr, true
		}
	}
	head = upperFirst(head)
	if gloss != "" && normalize(gloss) != normalize(head) {
		if glossIsTranslation {
			d.add(trSources)
		}
		return official, head + " (" + gloss + ")"
	}
	return official, head
}
