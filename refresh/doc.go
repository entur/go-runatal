// Package refresh keeps a Runatal engine current from a published snapshot source.
//
// A [Store] serves lookups from the last snapshot it installed and replaces it only with a newer, fully validated
// one. The host supplies a [Source], a thin transport adapter (for example over a bucket it already reads with its
// own authenticated client), and runs [Store.Run]. Run fetches at once, then every 5 minutes after a success and
// every minute after a failure, each with ±10 % jitter; each attempt has a 10-second timeout. [Config] can change
// these and the 24-hour staleness threshold within fixed bounds: 1 second to 7 days, or to 30 days for the
// staleness threshold. At most one fetch is in flight: [Store.Refresh] joins it or asks Run for one.
//
// The store validates everything a Source returns. The manifest and payload go through [runatal.Load] (size,
// SHA-256, schema, profiles, edition and view, and for [runatal.PartnerView] the partner rules over the whole
// payload). The store also rejects a lower sequence, an equal sequence with a
// different manifest, and an unchanged signal that does not name the installed manifest exactly or arrives before
// any install. An equal sequence with the identical manifest is an unchanged check: it advances the successful-check
// time, never the publication time. A new engine is built away from readers and swapped in atomically; any failure
// keeps the previous engine. A valid empty snapshot replaces the old one, so removals work.
//
// [Store.Lookup] never waits for I/O. Before the first install it returns [runatal.ErrUnavailable]: the host stays
// up and reports the capability as temporarily unavailable. There is no hard maximum age. [Status] marks a snapshot
// published more than 24 hours ago as stale and the store keeps serving it. Stopping Run stops refreshing only; the
// installed engine stays readable. Without [Config.Initial], a restart during a source outage leaves the store
// unavailable until the next successful fetch.
//
// Errors and [Status] carry a fixed [Category] only, never source error text, phrases, payload excerpts or source
// metadata. The package starts no goroutines (every fetch runs on the goroutine that called Run), reads no
// environment and does no logging; the optional [Config.OnStatus] callback lets the host log and export metrics.
package refresh
