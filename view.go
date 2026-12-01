package runatal

import "fmt"

// View selects which consumer an engine serves. It is fixed when the engine is built; a query cannot change it.
// The zero value is invalid.
type View int

const (
	// InternalView serves Entur employees from the internal edition.
	InternalView View = iota + 1
	// PartnerView serves partners from the separately published partner edition. Load validates a
	// partner payload in full before indexing it and rejects the whole artifact if any fact lacks permitted
	// provenance (ErrPartnerProvenance).
	PartnerView
)

// String returns the view name.
func (v View) String() string {
	switch v {
	case InternalView:
		return "internal"
	case PartnerView:
		return "partner"
	default:
		return fmt.Sprintf("View(%d)", int(v))
	}
}

// Edition names a snapshot publication stream. A manifest and its payload carry it; it must match the view.
type Edition string

// Known editions.
const (
	EditionInternal Edition = "internal"
	EditionPartner  Edition = "partner"
)

func (e Edition) known() bool { return e == EditionInternal || e == EditionPartner }

// Edition returns the snapshot edition that v reads, or ErrInvalidView for the zero or an unknown view. Load and the
// refresh store use it to validate a view; a host can use it to choose the edition's snapshot namespace.
func (v View) Edition() (Edition, error) {
	switch v {
	case InternalView:
		return EditionInternal, nil
	case PartnerView:
		return EditionPartner, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrInvalidView, v)
	}
}
