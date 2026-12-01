package refresh

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/entur/go-runatal"
)

// canary marks the text, IDs and source of an unpermitted fact; it must never reach an error or a Status.
const canary = "CANARYzq7"

// partnerPayload is payload as a partner edition: one partner source backs the concepts and every one of their
// facts with its own list.
func partnerPayload(seq int64, at time.Time, words ...string) obj {
	p := payload(seq, at, words...)
	p["edition"] = string(runatal.EditionPartner)
	p["sources"] = arr{obj{"id": "src", "title": "Kilde", "audience": "partner"}}
	for _, c := range p["concepts"].(arr) {
		for _, key := range []string{"preferredLabels", "definitions"} {
			for _, f := range c.(obj)[key].(arr) {
				f.(obj)["sourceIDs"] = arr{"src"}
			}
		}
	}
	return p
}

// withUnpermittedFact adds one alternative label backed by an internal source, with the canary in its form, IDs
// and source.
func withUnpermittedFact(p obj) obj {
	p["sources"] = append(p["sources"].(arr), obj{"id": "internal-" + canary, "title": canary + " intern",
		"uri": "https://" + canary + ".example/", "audience": "internal"})
	c := p["concepts"].(arr)[0].(obj)
	c["labels"] = arr{obj{"id": "l-" + canary, "form": canary, "kind": "alternative",
		"sourceIDs": arr{"src", "internal-" + canary}}}
	return p
}

// TestPartnerStore: a partner store installs a partner snapshot, rejects an internal one and a partner one with a
// single unpermitted fact, keeping the partner engine each time, and reports no payload text.
func TestPartnerStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var statuses []Status
		src := &fake{}
		partner := snapOf(t, partnerPayload(3, time.Now(), "rute"))
		src.serve(partner)
		s := newStore(t, src, Config{View: runatal.PartnerView, OnStatus: func(st Status) { statuses = append(statuses, st) }})
		run(t, s)
		if seq, defs := lookup(t, s, "rute"); seq != 3 || len(defs) != 2 || defs[0] != revision(3) {
			t.Fatalf("installed: sequence %d, definitions %v", seq, defs)
		}
		if st := s.Status(); st.Current != partner.current() || st.Current.Edition != runatal.EditionPartner {
			t.Fatalf("status %+v", st)
		}

		reject := func(sn snap, want Category, sentinel error) {
			t.Helper()
			src.serve(sn)
			err := refresh(t, s)
			wantCategory(t, err, want)
			if !errors.Is(err, sentinel) {
				t.Errorf("errors.Is(%v, %v) = false", err, sentinel)
			}
			if seq, defs := lookup(t, s, "rute"); seq != 3 || defs[0] != revision(3) {
				t.Fatalf("after a rejected %s: sequence %d, definitions %v", want, seq, defs)
			}
			if _, err := s.Lookup(runatal.Query{Term: canary}); err != nil {
				t.Fatal(err)
			}
			st := s.Status()
			if st.Current != partner.current() || st.LastError != want {
				t.Fatalf("status %+v", st)
			}
		}
		reject(publish(t, 4, time.Now(), "rute"), CategoryEditionMismatch, runatal.ErrEditionMismatch)
		reject(snapOf(t, withUnpermittedFact(partnerPayload(5, time.Now(), "rute", "kai"))), CategoryInvalidSnapshot,
			runatal.ErrInvalidSnapshot)
		res, err := s.Lookup(runatal.Query{Term: canary})
		if err != nil || len(res.Candidates) != 0 || res.Snapshot.Sequence != 3 {
			t.Fatalf("the rejected fact is served: %+v, %v", res, err)
		}

		// The same graph without the unpermitted fact installs.
		next := snapOf(t, partnerPayload(6, time.Now(), "rute", "kai"))
		src.serve(next)
		if err := refresh(t, s); err != nil {
			t.Fatal(err)
		}
		if seq, _ := lookup(t, s, "kai"); seq != 6 {
			t.Fatalf("sequence %d after a valid partner snapshot", seq)
		}
		text := fmt.Sprintf("%+v %#v", s.Status(), statuses)
		if strings.Contains(text, canary) {
			t.Fatalf("a status holds the canary: %s", text)
		}
		if len(statuses) != 4 {
			t.Fatalf("%d status callbacks", len(statuses))
		}
	})
}

// TestPartnerStoreInitial: a partner engine can be the initial engine of a partner store, but not of an internal
// one, and an internal engine cannot start a partner store.
func TestPartnerStoreInitial(t *testing.T) {
	partner := snapOf(t, partnerPayload(3, time.Now(), "rute"))
	pe, err := runatal.Load(bytes.NewReader(partner.body), partner.m, runatal.LoadOptions{View: runatal.PartnerView})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(&fake{}, Config{View: runatal.PartnerView, Initial: pe}); err != nil {
		t.Fatal(err)
	}
	internal := publish(t, 3, time.Now(), "rute").engine(t)
	for _, c := range []Config{{View: runatal.InternalView, Initial: pe}, {View: runatal.PartnerView, Initial: internal}} {
		if _, err := NewStore(&fake{}, c); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s store with a %s engine: %v", c.View, c.Initial.Metadata().View, err)
		}
	}
}
