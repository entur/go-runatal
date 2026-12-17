package mcptool

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/entur/go-runatal"
)

// hostMarkers are what no text of this package may contain: a team slug (the package owner's among them), a chat
// channel, or the module's own name. A host names its team, channel and products in its own text (Options.Contact,
// and mcpkit.HostPolicy.Wording).
func hostMarkers() []string { return []string{"team-", ownerTeam, "#", "runatal"} }

// internalFixtureIDs returns the perspective and context IDs of the internal fixture
// (../testdata/internal/snapshot.json), and with concepts also its compound concept IDs: a one-word concept ID such
// as "ticket" is an ordinary word.
func internalFixtureIDs(t *testing.T, concepts bool) []string {
	t.Helper()
	raw, err := os.ReadFile("../testdata/internal/snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Perspectives, Contexts, Concepts []struct{ ID string }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Perspectives) == 0 || len(fixture.Contexts) == 0 || len(fixture.Concepts) == 0 {
		t.Fatal("the internal fixture has no perspectives, contexts or concepts")
	}
	var ids []string
	for _, r := range slices.Concat(fixture.Perspectives, fixture.Contexts) {
		ids = append(ids, r.ID)
	}
	if concepts {
		for _, c := range fixture.Concepts {
			if strings.ContainsAny(c.ID, "-:") {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

// checkPartnerText fails when a partner text contains a host marker, "internal" or, as a word, one of ids.
func checkPartnerText(t *testing.T, texts map[string]string, ids []string) {
	t.Helper()
	markers := append(hostMarkers(), "internal")
	for name, text := range texts {
		lower := strings.ToLower(text)
		for _, m := range markers {
			if strings.Contains(lower, m) {
				t.Errorf("partner %s names %q", name, m)
			}
		}
		words := strings.FieldsFunc(lower, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') })
		for _, id := range ids {
			if slices.Contains(words, strings.ToLower(id)) {
				t.Errorf("partner %s names the internal ID %q", name, id)
			}
		}
	}
}

// TestWording checks the texts a client can see. Both short descriptions fit Microsoft 365. No text names a team,
// channel or product of Entur's own: the host supplies those (Options.Contact, and mcpkit.HostPolicy.Wording). Partner
// text also names no perspective or context ID of an internal edition, because partner snapshots are curated
// separately; the internal fixture's IDs stand for them.
func TestWording(t *testing.T) {
	for name, s := range map[string]string{"internal": internalShort, "partner": partnerShort} {
		if n := utf8.RuneCountInString(s); n > 1_024 {
			t.Errorf("%s short description has %d code points, the M365 limit is 1,024", name, n)
		}
	}
	internal := map[string]string{"description": internalDescription, "short description": internalShort,
		"fallback": wordingFor(runatal.InternalView, "").fallback}
	for name, text := range internal {
		lower := strings.ToLower(text)
		for _, m := range hostMarkers() {
			if strings.Contains(lower, m) {
				t.Errorf("internal %s names %q", name, m)
			}
		}
	}
	checkPartnerText(t, map[string]string{"title": title, "description": partnerDescription, "short description": partnerShort,
		"fallback": partnerFallback, "unavailable": unavailableText, "invalid input": invalidInputText,
		"input schema": schemaText(t, jsonschema.For[input]), "output schema": schemaText(t, jsonschema.For[answer])},
		internalFixtureIDs(t, false))
	// Both views and both lengths tell the caller how to give terms and how to ask for the full record.
	for name, text := range map[string]string{"internal description": internalDescription, "internal short": internalShort,
		"partner description": partnerDescription, "partner short": partnerShort} {
		for _, want := range []string{"1 to 10", "terms", "phrase", "full"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
	// Both long descriptions and the two schema descriptions that carry a status name the six statuses.
	field := func(typ reflect.Type, name string) string {
		f, ok := typ.FieldByName(name)
		if !ok {
			t.Fatalf("%s has no field %s", typ, name)
		}
		return f.Tag.Get("jsonschema")
	}
	for name, text := range map[string]string{"internal description": internalDescription, "partner description": partnerDescription,
		"reasons[].value": field(reflect.TypeFor[reason](), "Value"), "labels[].status": field(reflect.TypeFor[label](), "Status")} {
		for _, want := range []string{"primary", "preferred", "admitted", "standard", "deprecated", "hidden"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks the status %q", name, want)
			}
		}
	}
	// A compound-head answer: every description says the whole term is unknown and to explain only matched_form, and
	// the schema names the basis.
	for name, text := range map[string]string{"internal description": internalDescription, "partner description": partnerDescription,
		"internal short": internalShort, "partner short": partnerShort} {
		if !strings.Contains(text, "For compound-head, say you looked up only a possible final part (matched_form) of the unknown term.") &&
			!strings.Contains(text, "When confidence.basis is compound-head, say that the whole term is unknown and that matched_form was "+
				"looked up as a possible final part. Explain the meaning of that part only and attribute its definition and sources to it.") {
			t.Errorf("%s does not explain a compound-head answer", name)
		}
	}
	// An abbreviation: every description says that text spells it out.
	for name, text := range map[string]string{"internal description": internalDescription, "partner description": partnerDescription,
		"internal short": internalShort, "partner short": partnerShort} {
		if !strings.Contains(text, "Use text to expand abbreviations.") &&
			!strings.Contains(text, "When the match is an abbreviation, text gives the written-out form with the abbreviation in "+
				"parentheses; expand it in your answer, and if several meanings share the abbreviation, report the ambiguity.") {
			t.Errorf("%s does not say how to expand an abbreviation", name)
		}
	}
	if !strings.Contains(field(reflect.TypeFor[confidence](), "Basis"), "compound-head") {
		t.Error("confidence.basis does not name compound-head")
	}
	for name, text := range map[string]string{"internal description": internalDescription, "partner description": partnerDescription} {
		if !strings.Contains(text, "use preferred_label (full) or text (short)") {
			t.Errorf("%s does not say which form to use for a deprecated match", name)
		}
	}
	// The literal is the contract's, word for word; it names no query text.
	const literal = "This input cannot be used. Give terms as an array of 1 to 10 entries. Each term must be nonblank and within 256 UTF-8 bytes, " +
		"128 characters and 16 tokens. Set full to true only for one term. Keep phrase within 4,096 bytes, 2,048 characters and 256 tokens. " +
		"Use only known sender, recipient and context IDs, with at most 8 distinct contexts."
	if invalidInputText != literal {
		t.Errorf("invalid input text = %q, want %q", invalidInputText, literal)
	}
}

// schemaText returns every description in the schema that infer builds, the way the kit infers the tool's schemas.
func schemaText(t *testing.T, infer func(*jsonschema.ForOptions) (*jsonschema.Schema, error)) string {
	t.Helper()
	s, err := infer(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if d, ok := v["description"].(string); ok {
				b.WriteString(d + "\n")
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(tree)
	if b.Len() < 100 {
		t.Fatalf("schema has only %q as descriptions", b.String())
	}
	return b.String()
}
