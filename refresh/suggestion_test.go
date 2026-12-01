package refresh

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/entur/go-runatal"
)

func TestPrepareSuggestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		s1 := publish(t, 1, time.Now(), "rute")
		src.serve(s1)
		s := newStore(t, src, Config{})
		at := time.Now()
		in := runatal.SuggestionInput{Term: "Rute", Meaning: "Ei rute.", ConceptID: "c-rute-a"}

		got, err := s.PrepareSuggestion(in, at)
		if !errors.Is(err, runatal.ErrUnavailable) || !reflect.DeepEqual(got, runatal.Suggestion{}) {
			t.Fatalf("before the first install: %+v, %v", got, err)
		}
		if n := src.count(); n != 0 {
			t.Fatalf("PrepareSuggestion fetched %d times", n)
		}

		run(t, s)
		got, err = s.PrepareSuggestion(in, at)
		if err != nil {
			t.Fatal(err)
		}
		want, err := s1.engine(t).PrepareSuggestion(in, at)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("store\n got %+v\nwant %+v", got, want)
		}
		if got.Sequence != 1 || got.SHA256 != s1.m.SHA256 || !got.KnownTerm || got.Kind != runatal.SuggestionSense ||
			got.ConceptMatchesTerm == nil || !*got.ConceptMatchesTerm {
			t.Fatalf("%+v", got)
		}

		// The next snapshot no longer knows the word or the concept.
		s2 := publish(t, 2, time.Now(), "buss")
		src.serve(s2)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PrepareSuggestion(in, at); !errors.Is(err, runatal.ErrInvalidInput) {
			t.Fatalf("a concept of the previous snapshot: %v", err)
		}
		in.ConceptID = ""
		before, err := s1.engine(t).PrepareSuggestion(in, at)
		if err != nil {
			t.Fatal(err)
		}
		after, err := s.PrepareSuggestion(in, at)
		if err != nil {
			t.Fatal(err)
		}
		if after.Sequence != 2 || after.SHA256 != s2.m.SHA256 || after.KnownTerm || after.Kind != runatal.SuggestionTerm {
			t.Fatalf("%+v", after)
		}
		if after.ID != before.ID {
			t.Fatalf("a refresh changed the ID: %s, %s", before.ID, after.ID)
		}
	})
}

// TestPrepareSuggestionFromOneSnapshot checks that every record's validation and metadata come from one installed
// snapshot while refreshes replace it: the concept exists only in odd sequences, and the record's digest belongs to
// its sequence.
func TestPrepareSuggestionFromOneSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fake{}
		words := func(seq int64) []string {
			if seq%2 == 1 {
				return []string{"rute"}
			}
			return []string{"buss"}
		}
		var mu sync.Mutex
		digests := map[int64]string{}
		serve := func(seq int64) {
			sn := publish(t, seq, time.Now(), words(seq)...)
			mu.Lock()
			digests[seq] = sn.m.SHA256
			mu.Unlock()
			src.serve(sn)
		}
		serve(1)
		s := newStore(t, src, Config{})
		run(t, s)

		var done atomic.Bool
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				in := runatal.SuggestionInput{Term: "rute", Meaning: "m", ConceptID: "c-rute-b"}
				for !done.Load() {
					got, err := s.PrepareSuggestion(in, time.Now())
					if errors.Is(err, runatal.ErrInvalidInput) {
						continue // an even sequence: the concept does not exist there
					}
					if err != nil {
						t.Errorf("PrepareSuggestion: %v", err)
						return
					}
					mu.Lock()
					digest := digests[got.Sequence]
					mu.Unlock()
					if got.Sequence%2 != 1 || got.SHA256 != digest || !got.KnownTerm {
						t.Errorf("record mixes snapshots: %+v", got)
						return
					}
				}
			})
		}
		for seq := int64(2); seq <= 20; seq++ {
			serve(seq)
			if err := s.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		done.Store(true)
		wg.Wait()
	})
}
