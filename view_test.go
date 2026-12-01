package runatal

import (
	"bytes"
	"testing"
)

func TestViewString(t *testing.T) {
	for v, want := range map[View]string{InternalView: "internal", PartnerView: "partner", 0: "View(0)", 9: "View(9)"} {
		if v.String() != want {
			t.Errorf("%d: %q", int(v), v.String())
		}
	}
}

func TestLoadViews(t *testing.T) {
	body := marshal(t, testPayload())
	m := manifestFor(body)
	load := func(v View, m Manifest) error {
		_, err := Load(bytes.NewReader(body), m, LoadOptions{View: v})
		return err
	}
	t.Run("zero view", func(t *testing.T) { wantErr(t, load(0, m), ErrInvalidView) })
	t.Run("unknown view", func(t *testing.T) { wantErr(t, load(View(3), m), ErrInvalidView) })
	t.Run("partner view rejects an internal manifest", func(t *testing.T) { wantErr(t, load(PartnerView, m), ErrEditionMismatch) })
	t.Run("internal view rejects a partner manifest", func(t *testing.T) {
		p := testPayload()
		p["edition"] = "partner"
		pb := marshal(t, p)
		pm := manifestFor(pb)
		pm.Edition = EditionPartner
		_, err := Load(bytes.NewReader(pb), pm, LoadOptions{View: InternalView})
		wantErr(t, err, ErrEditionMismatch)
	})
	t.Run("partner view rejects an internal payload under a partner manifest", func(t *testing.T) {
		pm := manifestFor(body)
		pm.Edition = EditionPartner
		_, err := Load(bytes.NewReader(body), pm, LoadOptions{View: PartnerView})
		wantErr(t, err, ErrInvalidSnapshot) // header mismatch: edition
	})
	t.Run("zero options", func(t *testing.T) {
		_, err := Load(bytes.NewReader(body), m, LoadOptions{})
		wantErr(t, err, ErrInvalidView)
	})
}

func TestViewEdition(t *testing.T) {
	for v, want := range map[View]Edition{InternalView: EditionInternal, PartnerView: EditionPartner} {
		if e, err := v.Edition(); err != nil || e != want {
			t.Errorf("%s: %q, %v", v, e, err)
		}
	}
	for _, v := range []View{0, View(3)} {
		e, err := v.Edition()
		if e != "" {
			t.Errorf("%s: edition %q", v, e)
		}
		wantErr(t, err, ErrInvalidView)
	}
}
