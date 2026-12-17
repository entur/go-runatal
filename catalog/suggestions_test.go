package catalog

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/mcptool"
)

func storeFor(t *testing.T, client *firestore.Client, edition runatal.Edition, limits SuggestionLimits) *Suggestions {
	t.Helper()
	s, err := NewSuggestions(client, edition, []byte("test-key"), limits)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func proposal(t *testing.T, edition runatal.Edition, term string, contexts ...string) runatal.Suggestion {
	t.Helper()
	return prepared(t, edition, runatal.SuggestionInput{Term: term, Meaning: "A shade", Contexts: contexts})
}

func prepared(t *testing.T, edition runatal.Edition, in runatal.SuggestionInput) runatal.Suggestion {
	t.Helper()
	view := runatal.InternalView
	if edition == runatal.EditionPartner {
		view = runatal.PartnerView
	}
	p, err := render(fixture(), view, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	m, err := runatal.DecodeManifest(bytes.NewReader(p.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	e, err := runatal.Load(bytes.NewReader(p.Payload), m, runatal.LoadOptions{View: view})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := e.PrepareSuggestion(in, time.Now().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func physical(t *testing.T, s *Suggestions, id string) suggestionDoc {
	t.Helper()
	snap, err := s.client.Collection("suggestions").Doc(id).Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var d suggestionDoc
	if err := snap.DataTo(&d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSinkResult(t *testing.T) {
	for _, later := range []error{errReceived, mcptool.ErrSuggestionNotSaved, ErrStaleSuggestion} {
		err := sinkResult(commitError(true, later))
		if !errors.Is(err, ErrCommitUnknown) || errors.Is(err, mcptool.ErrSuggestionNotSaved) {
			t.Fatalf("late %v after a commit became %v", later, err)
		}
	}
}

func TestSubmissions(t *testing.T) {
	ctx := t.Context()
	s := storeFor(t, emulator(t), runatal.EditionPartner, SuggestionLimits{2, 9, 1, 1, 4, 5})
	a := Owner{"issuer", "Case", "studio"}
	b := Owner{"issuer", "case", "studio"}
	other := Owner{"elsewhere", "Case", "studio"}
	rec := proposal(t, s.edition, "azure")
	retry := rec
	retry.At, retry.Sequence = rec.At.Add(time.Minute), 2
	assert := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	refused := mcptool.ErrSuggestionNotSaved
	assert(s.Save(ctx, a, rec), nil)
	assert(s.Save(ctx, a, retry), nil)
	assert(s.Save(ctx, b, retry), nil)
	assert(s.Save(ctx, other, rec), refused) // owner cap
	assert(s.Withdraw(ctx, other, rec), ErrStaleSuggestion)
	assert(s.Withdraw(ctx, a, rec), nil)
	rows, _, err := s.List(ctx, "mine", b, "", 2)
	if err != nil || !reflect.DeepEqual(rows, []Listed{{rec, pending}}) {
		t.Fatalf("first record lost: %v, %v", rows, err)
	}
	rows, _, err = s.List(ctx, "mine", a, "", 2)
	if err != nil || len(rows) != 0 {
		t.Fatalf("withdrawn owner still sees %v, %v", rows, err)
	}
	assert(s.Reject(ctx, other, rec), nil)
	d := physical(t, s, rec.ID)
	if d.Status != rejected || len(d.Owners) != 0 || len(d.Events) != 4 || d.Events[3].Actor != other.identity() ||
		strings.Contains(d.Record, a.Subject) || strings.Contains(d.Record, a.Issuer) {
		t.Fatalf("bad rejection or history: %+v", d)
	}
	assert(s.Save(ctx, a, retry), nil)
	d = physical(t, s, rec.ID)
	if !d.ExpireAt.Equal(rec.At.Add(60*24*time.Hour)) || d.Status != pending || len(d.Events) != 5 {
		t.Fatalf("reopening changed retention or lost history: %+v", d)
	}
	assert(s.Reject(ctx, b, rec), nil)
	assert(s.Save(ctx, b, retry), refused) // six events leave only the reserve
	rows, _, err = s.List(ctx, rejected, Owner{}, "", 2)
	if err != nil || !reflect.DeepEqual(rows, []Listed{{rec, rejected}}) {
		t.Fatalf("rejected view: %v, %v", rows, err)
	}
}

func TestEditionAndCursor(t *testing.T) {
	ctx := t.Context()
	client := emulator(t)
	limits := SuggestionLimits{2, 10, 3, 3, 4, 4}
	s := storeFor(t, client, runatal.EditionInternal, limits)
	partner := storeFor(t, client, runatal.EditionPartner, limits)
	owner := Owner{"issuer", "one", "studio"}
	foreign := proposal(t, partner.edition, "lilac")
	if err := partner.Save(ctx, owner, foreign); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, owner, foreign); !errors.Is(err, mcptool.ErrSuggestionNotSaved) {
		t.Fatalf("foreign save: %v", err)
	}
	var ids []string
	for _, term := range []string{"sand", "lilac", "cream"} {
		rec := proposal(t, s.edition, term)
		if err := s.Save(ctx, owner, rec); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rec.ID)
	}
	slices.Sort(ids)
	page, first, err := s.List(ctx, pending, Owner{}, "", 1)
	if err != nil || len(page) != 1 || first != ids[0] {
		t.Fatalf("first page: %v, %q, %v", page, first, err)
	}
	if err := s.Withdraw(ctx, owner, page[0].Record); err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{"../bad", strings.ToUpper(first), first, foreign.ID} {
		if _, _, err := s.List(ctx, pending, Owner{}, cursor, 1); !errors.Is(err, ErrStaleSuggestion) {
			t.Errorf("accepted invalid cursor %q: %v", cursor, err)
		}
	}
	if _, _, err := s.List(ctx, approved, Owner{}, "", 2); !errors.Is(err, ErrStaleSuggestion) {
		t.Errorf("approved view: %v", err)
	}
	for i, after := range []string{"", ids[1]} {
		rows, next, err := s.List(ctx, pending, Owner{}, after, 1)
		if err != nil || len(rows) != 1 || rows[0].Record.ID != ids[i+1] || next != ids[i+1] {
			t.Fatalf("page after %q: %v, %q, %v", after, rows, next, err)
		}
	}
	// The document key and embedded ID still match, but the content does not.
	rec := page[0].Record
	ref := client.Collection("suggestions").Doc(first)
	d := physical(t, s, first)
	d.Record = strings.Replace(d.Record, rec.Term, "changed", 1)
	if _, err := ref.Set(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, owner, rec); !errors.Is(err, mcptool.ErrSuggestionNotSaved) {
		t.Fatalf("replaced mismatching expired record: %v", err)
	}
	if rows, _, err := s.List(ctx, pending, Owner{}, "", 3); err != nil || len(rows) != 2 {
		t.Fatalf("expired record affected list: %v, %v", rows, err)
	}
	d.ExpireAt = rec.At.Add(retention)
	if _, err := ref.Set(ctx, d); err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.List(ctx, pending, Owner{}, "", 3)
	if err != nil || len(rows) != 2 || rows[0].Record.ID != ids[1] || rows[1].Record.ID != ids[2] {
		t.Fatalf("corrupt live record affected list: %v, %v", rows, err)
	}
}

func TestAdmission(t *testing.T) {
	ctx := t.Context()
	s := storeFor(t, emulator(t), runatal.EditionInternal, SuggestionLimits{2, 10, 1, 2, 10, 10})
	a := Owner{"issuer", "a", "studio"}
	b := Owner{"issuer", "b", "studio"}
	t.Run("one active slot", func(t *testing.T) {
		for term, owner := range map[string]Owner{"red": a, "blue": b} {
			rec := proposal(t, s.edition, term)
			t.Run(term, func(t *testing.T) {
				t.Parallel()
				err := s.Save(t.Context(), owner, rec)
				if err != nil && !errors.Is(err, mcptool.ErrSuggestionNotSaved) && !errors.Is(err, ErrCommitUnknown) {
					t.Fatal(err)
				}
			})
		}
	})
	rows, _, err := s.List(ctx, pending, Owner{}, "", 3)
	if err != nil || len(rows) != 1 {
		t.Fatalf("active cap: %v, %v", rows, err)
	}
	first := rows[0].Record
	if err := s.Reject(ctx, a, first); err != nil {
		t.Fatal(err)
	}
	second := proposal(t, s.edition, "yellow")
	if err := s.Save(ctx, a, second); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, b, first); !errors.Is(err, mcptool.ErrSuggestionNotSaved) {
		t.Fatalf("reopened past active cap: %v", err)
	}
	if err := s.Withdraw(ctx, a, second); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, b, proposal(t, s.edition, "pink")); !errors.Is(err, mcptool.ErrSuggestionNotSaved) {
		t.Fatalf("expired row missing from physical cap: %v", err)
	}
	if err := s.Save(ctx, b, second); err != nil {
		t.Fatal(err)
	}
	d := physical(t, s, second.ID)
	if len(d.Events) != 1 || d.Events[0].Actor != b.identity() {
		t.Fatalf("replacement kept earlier history: %+v", d)
	}
	older := second
	older.At = time.Now().Add(-retention)
	if err := s.Withdraw(ctx, b, older); err != nil {
		t.Fatalf("withdraw replacement with older canonical copy: %v", err)
	}
	if physical(t, s, second.ID).ExpireAt.After(time.Now()) {
		t.Fatal("replacement still open after last withdrawal")
	}
}

func TestQuotas(t *testing.T) {
	ctx := t.Context()
	s := storeFor(t, emulator(t), runatal.EditionPartner, SuggestionLimits{2, 10, 5, 5, 1, 2})
	first, second := proposal(t, s.edition, "lime"), proposal(t, s.edition, "mint")
	a := Owner{"issuer", "one", "studio"}
	b := Owner{"issuer", "two", "studio"}
	for _, tc := range []struct {
		who  Owner
		rec  runatal.Suggestion
		want error
	}{
		{a, first, nil},
		{a, first, nil},
		{Owner{"issuer", "one", "another"}, second, mcptool.ErrSuggestionNotSaved},
		{b, first, nil},
		{Owner{"issuer", "three", "studio"}, second, mcptool.ErrSuggestionNotSaved},
		{Owner{"issuer", "three", "another"}, second, nil},
	} {
		if err := s.Save(ctx, tc.who, tc.rec); !errors.Is(err, tc.want) {
			t.Fatalf("%s submitting %s: %v, want %v", tc.who.Subject, tc.rec.Term, err, tc.want)
		}
	}
	docs, err := s.client.Collection("suggestionQuotas").Documents(ctx).GetAll()
	if err != nil || len(docs) != 5 {
		t.Fatalf("got %d counters, %v", len(docs), err)
	}
	for _, doc := range docs {
		var c counter
		if err := doc.DataTo(&c); err != nil || c.ExpireAt.In(s.oslo).Hour() != 0 || !c.ExpireAt.After(time.Now()) || len(doc.Ref.ID) != 64 {
			t.Fatalf("invalid quota %v, %v", c, err)
		}
	}
}
