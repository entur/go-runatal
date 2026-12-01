package runatal

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func FuzzDecodeManifest(f *testing.F) {
	f.Add([]byte(validManifest))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"schemaMajor":1,"schemaMajor":1}`))
	f.Add([]byte(strings.Repeat("[", 64)))
	for _, dir := range []string{internalDir, partnerDir} {
		b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		m1, err1 := DecodeManifest(bytes.NewReader(data))
		m2, err2 := DecodeManifest(bytes.NewReader(data))
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(m1, m2) {
			t.Fatal("not deterministic")
		}
		if err1 != nil {
			if !errors.Is(err1, ErrInvalidSnapshot) && !errors.Is(err1, ErrUnsupportedVersion) {
				t.Fatalf("unexpected error class: %v", err1)
			}
			return
		}
		if err := m1.validate(); err != nil {
			t.Fatalf("decoded manifest does not validate: %v", err)
		}
	})
}

// FuzzLoad feeds arbitrary payloads with a matching manifest, so decoding and validation (not only the digest
// check) are exercised.
func FuzzLoad(f *testing.F) {
	f.Add(marshal(f, testPayload()))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"schemaMajor":1,"requiredCapabilities":[],"edition":"internal","sequence":7,"publishedAt":"2026-11-30T10:00:00Z","rulesVersion":"prototype-v1","normalizationVersion":"nfc-casefold-v1","weightPolicyVersion":"tiebreak-v1"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		e1, err1 := loadBytes(data)
		e2, err2 := loadBytes(data)
		if (err1 == nil) != (err2 == nil) {
			t.Fatal("not deterministic")
		}
		if err1 != nil {
			if !errors.Is(err1, ErrInvalidSnapshot) && !errors.Is(err1, ErrUnsupportedVersion) {
				t.Fatalf("unexpected error class: %v", err1)
			}
			return
		}
		if !reflect.DeepEqual(e1.Metadata(), e2.Metadata()) || e1.Metadata().LookupEntries > maxLookupEntries {
			t.Fatal("metadata differs or exceeds limits")
		}
		for form, hits := range e1.words {
			if len(hits) > maxEntriesPerForm {
				t.Fatalf("form %q has %d entries", form, len(hits))
			}
			r1, err1 := e1.Lookup(Query{Term: form})
			r2, err2 := e2.Lookup(Query{Term: form})
			if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(r1, r2) {
				t.Fatalf("lookup of %q differs between equal engines", form)
			}
		}
	})
}

// FuzzLookup runs arbitrary queries against the internal fixture: no panic, deterministic results, only
// ErrInvalidInput as an error, and bounded output. The corpus is every indexed form of the fixture, the queries of
// the fixture-based tests (senders, recipients, phrases and contexts) and a few malformed inputs.
func FuzzLookup(f *testing.F) {
	e := mustInternal(f)
	for _, form := range slices.Sorted(maps.Keys(e.words)) {
		f.Add(form, "", "", "", "")
	}
	f.Add("ruta", "ruta mi er forsinket", "passenger", "", "")
	f.Add("rute", "rute 31 er innstilt", "customer-service", "", "")
	f.Add("tognummer", "", "planner", "", "mode-rail")
	f.Add("plattform", "", "passenger", "", "mode-water")
	f.Add("plattform", "", "developer", "", "")
	f.Add("spor", "toget går fra spor 3", "passenger", "developer", "mode-rail")
	f.Add("Buss for  tog", "", "customer-service", "", "mode-rail,mode-bus")
	f.Add("datert avgang", "", "sales", "", "")
	f.Add("BESTILLINGSOMRÅDE", "", "", "", "")
	f.Add("NSR:Quay", "", "developer", "passenger", "mode-rail,mode-rail")
	f.Add(strings.Repeat("ß", 128), "", "", "", "")
	f.Add("a\x00b", "\xff", "pilot", "", "mode-space")
	f.Add("billetten", strings.Repeat("billetten soner ", 120), "passenger", "", "")
	f.Fuzz(func(t *testing.T, term, phrase, sender, recipient, contexts string) {
		q := Query{Term: term, Phrase: phrase, Sender: sender, Recipient: recipient}
		if contexts != "" {
			q.Contexts = strings.Split(contexts, ",")
		}
		r1, err1 := e.Lookup(q)
		r2, err2 := e.Lookup(q)
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(r1, r2) {
			t.Fatal("not deterministic")
		}
		if err1 != nil {
			if !errors.Is(err1, ErrInvalidInput) {
				t.Fatalf("unexpected error class: %v", err1)
			}
			return
		}
		n := len(r1.Candidates) + len(r1.Alternatives)
		if n > maxEntriesPerForm || r1.Candidates == nil || r1.Alternatives == nil {
			t.Fatalf("%d referents", n)
		}
		if r1.Ambiguous != (len(r1.Candidates) > 1) {
			t.Fatalf("ambiguous %v with %d candidates", r1.Ambiguous, len(r1.Candidates))
		}
		if n > 0 && r1.MatchedForm == "" {
			t.Fatal("matches without a matched form")
		}
		for _, c := range r1.Candidates {
			if c.Text == "" || c.PreferredLabel == "" || c.RankMillis != rankMillis(c.RuleScore, c.Observed, c.Editorial) {
				t.Fatalf("candidate %+v", c)
			}
		}
	})
}
