package runatal

import "errors"

// Sentinel errors. Errors returned by this package wrap one of these; match them with [errors.Is].
var (
	// ErrInvalidSnapshot reports a manifest or payload that violates the snapshot contract: size or digest
	// mismatch, malformed or duplicate JSON, limits, dangling references, header mismatch and so on. The whole
	// prospective snapshot is rejected.
	ErrInvalidSnapshot = errors.New("runatal: invalid snapshot")
	// ErrUnsupportedVersion reports an unknown schema major version, required capability or profile.
	ErrUnsupportedVersion = errors.New("runatal: unsupported snapshot version")
	// ErrEditionMismatch reports a snapshot whose edition does not match the configured view.
	ErrEditionMismatch = errors.New("runatal: snapshot edition does not match the view")
	// ErrInvalidView reports the zero View or an unknown View value.
	ErrInvalidView = errors.New("runatal: invalid view")
	// ErrPartnerProvenance reports a partner-edition payload that breaks a partner rule: a fact without its own
	// nonempty sourceIDs, a source not permitted for partners, or a relation to a concept outside the payload. It
	// always comes with ErrInvalidSnapshot: the whole artifact is rejected, never repaired or partly installed.
	ErrPartnerProvenance = errors.New("runatal: partner provenance")
	// ErrInvalidInput reports a query that violates the input rules or limits. Nothing is truncated.
	ErrInvalidInput = errors.New("runatal: invalid input")
	// ErrUnavailable reports that no snapshot has been installed yet, so a lookup cannot be answered. It is not a
	// healthy no-match result; the host stays up and can retry later. The refresh store returns it before its
	// first successful install.
	ErrUnavailable = errors.New("runatal: no snapshot available")
)
