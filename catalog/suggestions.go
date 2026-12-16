package catalog

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/mcptool"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	pending         = "pending"
	rejected        = "rejected"
	approved        = "approved"
	retention       = 60 * 24 * time.Hour
	decisionTimeout = 30 * time.Second
)

// ErrStaleSuggestion means the row, owner, cursor or proposed action is no longer eligible.
var ErrStaleSuggestion = errors.New("ineligible suggestion or action")

// Owner is verified and normalized by the host. Organisation is used only for quota.
type Owner struct {
	Issuer, Subject, Organisation string
}

type identity struct {
	Issuer  string `firestore:"issuer"`
	Subject string `firestore:"subject"`
}

func (o Owner) identity() identity { return identity{o.Issuer, o.Subject} }

func (o Owner) valid() bool {
	return strings.TrimSpace(o.Issuer) != "" && strings.TrimSpace(o.Subject) != ""
}

// SuggestionLimits bounds each edition's queue and daily submissions.
type SuggestionLimits struct {
	Owners, Events              int
	Active, Physical            int64
	PerSubject, PerOrganisation int64
}

// Suggestions stores proposals for one edition. The host authorizes each operation.
type Suggestions struct {
	client  *firestore.Client
	edition runatal.Edition
	key     []byte
	limits  SuggestionLimits
	oslo    *time.Location
}

// NewSuggestions binds the store to edition. The host owns client and supplies a dedicated quota key.
func NewSuggestions(client *firestore.Client, edition runatal.Edition, key []byte, limits SuggestionLimits) (*Suggestions, error) {
	if edition != runatal.EditionInternal && edition != runatal.EditionPartner {
		return nil, runatal.ErrEditionMismatch
	}
	if client == nil || len(key) == 0 || limits.Owners < 1 || limits.Events < 1 || limits.Events-limits.Owners <= 1 ||
		limits.Active < 1 || limits.Physical < 1 || limits.PerSubject < 1 || limits.PerOrganisation < 1 {
		return nil, errors.New("invalid suggestion store configuration")
	}
	oslo, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		return nil, err
	}
	return &Suggestions{client, edition, bytes.Clone(key), limits, oslo}, nil
}

type event struct {
	Kind  string    `firestore:"kind"`
	At    time.Time `firestore:"at"`
	Actor identity  `firestore:"actor"`
}

type suggestionDoc struct {
	Edition  runatal.Edition `firestore:"edition"`
	Record   string          `firestore:"record"`
	Status   string          `firestore:"status"`
	Owners   []identity      `firestore:"owners"`
	Events   []event         `firestore:"events"`
	ExpireAt time.Time       `firestore:"expireAt"`
}

func (d *suggestionDoc) open(now time.Time) bool {
	return d != nil && d.Status == pending && d.ExpireAt.After(now)
}

func (s *Suggestions) rows() firestore.Query {
	return s.client.Collection("suggestions").Where("edition", "==", string(s.edition))
}

func validID(id string) bool {
	const size = 36
	if len(id) != size || !strings.HasPrefix(id, "ws1_") || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id[len("ws1_"):])
	return err == nil
}

func (s *Suggestions) matches(rec runatal.Suggestion) bool {
	const digestBytes = 16
	sum := sha256.Sum256(rec.Canonical())
	return rec.Edition == s.edition && rec.ID == "ws1_"+hex.EncodeToString(sum[:digestBytes])
}

func (s *Suggestions) decode(snap *firestore.DocumentSnapshot, liveOnly bool) (*suggestionDoc, runatal.Suggestion, error) {
	var d suggestionDoc
	var rec runatal.Suggestion
	if snap.DataTo(&d) != nil || d.Edition != s.edition {
		return nil, rec, ErrStaleSuggestion
	}
	if liveOnly && !d.ExpireAt.After(time.Now()) {
		return nil, rec, nil
	}
	if json.Unmarshal([]byte(d.Record), &rec, json.RejectUnknownMembers(true)) != nil ||
		rec.ID != snap.Ref.ID || !s.matches(rec) {
		return nil, runatal.Suggestion{}, ErrStaleSuggestion
	}
	return &d, rec, nil
}

// A missing scoped result never permits an overwrite. Save uses Create in that case.
func (s *Suggestions) get(tx *firestore.Transaction, id string) (*suggestionDoc, runatal.Suggestion, error) {
	if !validID(id) {
		return nil, runatal.Suggestion{}, ErrStaleSuggestion
	}
	ref := s.client.Collection("suggestions").Doc(id)
	rows, err := tx.Documents(s.rows().Where(firestore.DocumentID, "==", ref)).GetAll()
	if err != nil || len(rows) == 0 {
		return nil, runatal.Suggestion{}, err
	}
	return s.decode(rows[0], false)
}

// update compares even an expired physical row before allowing replacement.
func (s *Suggestions) update(ctx context.Context, rec runatal.Suggestion, edit func(context.Context, *firestore.Transaction, *suggestionDoc) error) error {
	if !s.matches(rec) {
		return ErrStaleSuggestion
	}
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	var reachedCommit bool
	err := s.client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		d, stored, err := s.get(tx, rec.ID)
		if err != nil {
			return err
		}
		create := d == nil
		if create {
			d = &suggestionDoc{}
		} else if !bytes.Equal(stored.Canonical(), rec.Canonical()) {
			return ErrStaleSuggestion
		}
		if err := edit(ctx, tx, d); err != nil {
			return err
		}
		ref := s.client.Collection("suggestions").Doc(rec.ID)
		if create {
			err = tx.Create(ref, d)
		} else {
			err = tx.Set(ref, d)
		}
		if err == nil {
			reachedCommit = true
		}
		return err
	})
	if err != nil {
		return commitError(reachedCommit, err)
	}
	return nil
}

var errReceived = errors.New("suggestion already received")

// Save is the host's SaveSuggestion sink with the verified caller supplied separately.
func (s *Suggestions) Save(ctx context.Context, owner Owner, rec runatal.Suggestion) error {
	if !owner.valid() || strings.TrimSpace(owner.Organisation) == "" {
		return mcptool.ErrSuggestionNotSaved
	}
	decision := time.Now().In(s.oslo)
	err := s.update(ctx, rec, func(ctx context.Context, tx *firestore.Transaction, d *suggestionDoc) error {
		now := time.Now()
		admit := !d.open(now)
		if d.Status == approved || (!admit && slices.Contains(d.Owners, owner.identity())) {
			return errReceived
		}
		lock := s.client.Collection("suggestionAdmission").Doc(string(s.edition))
		if admit {
			if _, err := tx.Get(lock); err != nil && status.Code(err) != codes.NotFound {
				return err
			}
			now = time.Now()
			if d.Record == "" {
				if err := below(ctx, tx, s.rows(), s.limits.Physical); err != nil {
					return err
				}
			}
			open := s.rows().Where("status", "==", pending).Where("expireAt", ">", now)
			if err := below(ctx, tx, open, s.limits.Active); err != nil {
				return err
			}
		}
		if !d.ExpireAt.After(now) {
			raw, err := json.Marshal(rec)
			if err != nil || !rec.At.Add(retention).After(now) {
				return ErrStaleSuggestion
			}
			*d = suggestionDoc{Edition: s.edition, Record: string(raw), ExpireAt: rec.At.Add(retention)}
		} else if d.Status != pending && d.Status != rejected {
			return ErrStaleSuggestion
		}
		// Leave room for all withdrawals and a decision after this submission.
		if len(d.Owners) >= s.limits.Owners || len(d.Events) >= s.limits.Events-s.limits.Owners-1 {
			return ErrStaleSuggestion
		}
		if err := s.charge(tx, owner, decision); err != nil {
			return err
		}
		if admit {
			if err := tx.Set(lock, map[string]any{"expireAt": now.Add(retention)}); err != nil {
				return err
			}
		}
		d.Status = pending
		d.Owners = append(d.Owners, owner.identity())
		d.Events = append(d.Events, event{"submitted", now, owner.identity()})
		return nil
	})
	return sinkResult(err)
}

func sinkResult(err error) error {
	switch {
	case errors.Is(err, ErrCommitUnknown):
		// The sink checks only ErrSuggestionNotSaved, including in wrapped errors.
		return ErrCommitUnknown
	case err == nil, errors.Is(err, errReceived):
		return nil
	default:
		return mcptool.ErrSuggestionNotSaved
	}
}

func below(ctx context.Context, tx *firestore.Transaction, q firestore.Query, limit int64) error {
	result, err := q.NewAggregationQuery().WithCount("n").Transaction(tx).Get(ctx)
	if err != nil {
		return err
	}
	count, ok := result["n"].(*firestorepb.Value)
	if !ok || count.GetIntegerValue() >= limit {
		return ErrStaleSuggestion
	}
	return nil
}

type counter struct {
	Count    int64     `firestore:"count"`
	ExpireAt time.Time `firestore:"expireAt"`
}

// Both counters use the decision's Oslo day across transaction retries.
func (s *Suggestions) charge(tx *firestore.Transaction, owner Owner, decision time.Time) error {
	ref := func(kind, issuer, subject string) *firestore.DocumentRef {
		mac := hmac.New(sha256.New, s.key)
		for _, part := range []string{string(s.edition), decision.Format(time.DateOnly), kind, issuer, subject} {
			_, _ = fmt.Fprintf(mac, "%d:%s", len(part), part)
		}
		return s.client.Collection("suggestionQuotas").Doc(hex.EncodeToString(mac.Sum(nil)))
	}
	refs := []*firestore.DocumentRef{ref("subject", owner.Issuer, owner.Subject), ref("organisation", "", owner.Organisation)}
	snaps, err := tx.GetAll(refs)
	if err != nil {
		return err
	}
	y, m, day := decision.Date()
	expire := time.Date(y, m, day+2, 0, 0, 0, 0, s.oslo)
	for i, limit := range []int64{s.limits.PerSubject, s.limits.PerOrganisation} {
		var c counter
		if snaps[i].Exists() {
			if err := snaps[i].DataTo(&c); err != nil {
				return err
			}
		}
		if !c.ExpireAt.After(decision) {
			c.Count = 0
		}
		if c.Count < 0 || c.Count >= limit {
			return ErrStaleSuggestion
		}
		if err := tx.Set(refs[i], counter{c.Count + 1, expire}); err != nil {
			return err
		}
	}
	return nil
}

// Listed is the entire public view of a suggestion.
type Listed struct {
	Record runatal.Suggestion
	Status string
}

// List returns up to n live rows in ID order. The host restricts pending and
// rejected to curators. Only mine uses owner. A full page returns its last ID.
func (s *Suggestions) List(ctx context.Context, view string, owner Owner, after string, n int) ([]Listed, string, error) {
	if n < 1 || (after != "" && !validID(after)) || (view == "mine" && !owner.valid()) {
		return nil, "", ErrStaleSuggestion
	}
	q := s.rows()
	switch view {
	case "mine":
		q = q.Where("owners", "array-contains", owner.identity()).Where("status", "==", pending)
	case pending, rejected:
		q = q.Where("status", "==", view)
	default:
		return nil, "", ErrStaleSuggestion
	}
	q = q.Select("edition", "record", "status", "expireAt").OrderBy(firestore.DocumentID, firestore.Asc)
	if after != "" {
		// Include the cursor in this same view and snapshot to verify it is still live.
		q = q.StartAt(after)
	}
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	it := q.Documents(ctx)
	defer it.Stop()
	var rows []Listed
	for {
		snap, err := it.Next()
		if errors.Is(err, iterator.Done) {
			if after != "" {
				return nil, "", ErrStaleSuggestion
			}
			return rows, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		d, rec, err := s.decode(snap, true)
		if err != nil {
			return nil, "", err
		}
		switch {
		case after != "" && rec.ID != after:
			return nil, "", ErrStaleSuggestion
		case d == nil || after != "":
			after = ""
			continue
		}
		rows = append(rows, Listed{rec, d.Status})
		if len(rows) == n {
			return rows, rec.ID, nil
		}
	}
}

// Withdraw removes only the caller's open submission of rec.
func (s *Suggestions) Withdraw(ctx context.Context, owner Owner, rec runatal.Suggestion) error {
	return s.decide(ctx, owner, rec, "withdrawn")
}

// Reject closes a pending proposal without extending its original expiry.
func (s *Suggestions) Reject(ctx context.Context, curator Owner, rec runatal.Suggestion) error {
	return s.decide(ctx, curator, rec, rejected)
}

func (s *Suggestions) decide(ctx context.Context, actor Owner, rec runatal.Suggestion, action string) error {
	ctx, cancel := context.WithDeadline(ctx, rec.At.Add(retention))
	defer cancel()
	return s.update(ctx, rec, func(_ context.Context, _ *firestore.Transaction, d *suggestionDoc) error {
		return s.finish(d, actor, action)
	})
}

func (s *Suggestions) finish(d *suggestionDoc, actor Owner, action string) error {
	now := time.Now()
	if !actor.valid() || !d.open(now) || len(d.Events) >= s.limits.Events {
		return ErrStaleSuggestion
	}
	if action == "withdrawn" {
		i := slices.Index(d.Owners, actor.identity())
		if i < 0 {
			return ErrStaleSuggestion
		}
		d.Owners = slices.Delete(d.Owners, i, i+1)
	} else {
		d.Status, d.Owners = action, nil
	}
	if len(d.Owners) == 0 && action != rejected {
		d.ExpireAt = now
	}
	d.Events = append(d.Events, event{action, now, actor.identity()})
	return nil
}
