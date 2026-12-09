// Package runatal is the lookup engine for Runatal, Entur's weighted terminology guide.
//
// Runatal never gives a definitive answer. A lookup returns the most likely meanings of a word with their rule
// score, weights, categorical confidence, reasons and sources, rendered for the person asking.
//
// Data arrives as a published snapshot: a small manifest (see [DecodeManifest]) that names an immutable payload,
// which [Load] verifies (size and SHA-256), decodes and validates before building an immutable [Engine]. The
// snapshot contract (schema 1.2) is specified in doc/contract.adoc.
//
// An engine serves exactly one [View]: [InternalView] (Entur employees) or [PartnerView] (partners), each from its own
// separately published edition. A partner payload is validated in full before indexing: every fact must carry its
// own sources, all permitted for partners, or the whole artifact is rejected ([ErrPartnerProvenance]). Load errors
// name a field path and a fixed reason, never a value from the payload. The package starts no goroutines, reads no
// environment and does no logging.
//
// Package github.com/entur/go-runatal/refresh keeps an engine current from a published snapshot source: it polls,
// validates, swaps atomically and keeps the last good engine on failure. Its store returns [ErrUnavailable] until
// the first snapshot is installed.
//
// Package github.com/entur/go-runatal/mcptool ships the MCP tools as a go-mcpkit tool package: a host adds it with
// one AddPackage call per endpoint.
package runatal
