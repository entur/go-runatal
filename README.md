# go-runatal

The lookup engine behind Runatal, Entur's weighted terminology guide (public transport, products, sales and settlement), and its MCP tools as a [go-mcpkit](https://github.com/entur/go-mcpkit) tool package (`mcptool`).

Runatal never gives a definitive answer. A lookup returns the most likely meanings of a word with their rule score, weights, categorical confidence, reasons and sources, rendered for the person asking ("Linje (rute)" for customer service, "Line (route)" for a developer). The agent asking decides from the conversation.

**Status:** v0.x. The API may still change before 1.0.

```sh
go get github.com/entur/go-runatal # Go 1.27.5 or later
```

| Package | What it does |
|---|---|
| `github.com/entur/go-runatal` (`runatal`) | Loads and validates a published snapshot (`Load`, `DecodeManifest`) into an immutable `Engine` and answers `Lookup`. Builds miss records (`NewMiss`) and word suggestions (`PrepareSuggestion`). |
| `github.com/entur/go-runatal/refresh` | `Store` keeps an engine current from a host-supplied `Source`: it polls, validates, swaps atomically and keeps the last good engine on failure. |
| `github.com/entur/go-runatal/mcptool` | The MCP tools as a [go-mcpkit](https://github.com/entur/go-mcpkit) tool package: `suggest_word_meaning` (read) and, when the host enables it, `add_word_suggestion` (additive write). |
| `github.com/entur/go-runatal/catalog` | A separate module that depends on Firestore, gRPC, the Google API iterator and `mcptool` (go-mcpkit and the MCP SDK). It publishes both editions atomically, supplies a `refresh.Source` and stores misses and suggestions per edition. |

The root and `refresh` packages depend only on `golang.org/x/text`; no cloud, database, MCP or logging SDK. They start no goroutines, read no environment and do no logging. The data is not in this repository: snapshots are published separately, and a host reads them through its own authenticated client.

The [contract](doc/contract.adoc) defines snapshot schema 1.2, the engine and text rules, views and the partner edition, refresh, catalog storage, missing words, word suggestions and the MCP tools.

## Editions and views

An engine serves exactly one view, each from its own separately published edition:

- `runatal.InternalView` serves Entur employees from the internal edition.
- `runatal.PartnerView` serves partners from the partner edition. `Load` checks the whole partner payload before it indexes anything: every fact must carry its own sources, all permitted for partners (audience exactly `open` or `partner`, classification absent or exactly `open`). One fact without permitted provenance rejects the whole snapshot (`runatal.ErrPartnerProvenance`), and a store keeps its previous engine.

Load errors name a field path and a fixed reason, never a value from the payload.

## Use it in a host

1. Write a `refresh.Source` that reads the edition's manifest (`runatal.ManifestKey`, a bounded read, `runatal.DecodeManifest`) and opens the payload it names (`runatal.SnapshotKey`), with the context `Fetch` gets. Answer `Unchanged: true` with the manifest when it is the installed one. The store validates everything the source returns.
2. Create the store at startup and run `Run` for as long as the server lives. It fetches at once, then every 5 minutes (±10 %) and every minute after a failure, with a 10-second timeout per fetch.
3. Add the tool package at once. Before the first snapshot is installed, `Lookup` returns `runatal.ErrUnavailable` and the tool answers "temporarily unavailable"; the rest of the server works as before.
4. Log and export `refresh.Status` from `OnStatus`. A snapshot older than 24 hours is marked `Stale` and still served. Status and errors carry a fixed category only, never words, excerpts or source metadata.

```go
store, err := refresh.NewStore(source, refresh.Config{
	View:     runatal.InternalView,
	OnStatus: func(st refresh.Status) { /* log st.LastError, st.Current.Sequence, st.Stale */ },
})
if err != nil {
	return err
}
go func() { _ = store.Run(ctx) }() // ctx lives as long as the server

p, err := mcptool.Package(store, runatal.InternalView, mcptool.Options{
	OnMiss:  func(ctx context.Context, m runatal.Miss) { /* write m as one runatal_miss log event */ },
	Contact: "team-x in #team-x-help", // completes the internal fallback text
})
if err != nil {
	return err
}
if err := ep.AddPackage(p, mcpkit.HostPolicy{Admit: admit, Authorize: authorize}); err != nil {
	return err
}
```

A partner host uses `runatal.PartnerView` and a source for the partner edition. Partner wording names no internal ID, team or channel, and `Options.Contact` is refused for the partner view. A result from the other edition is never shown: the call fails with the fallback text.

## The tools

`suggest_word_meaning` ("Suggest what a word means") looks up 1 to 10 `terms` per call (with an optional shared `phrase`, `sender`, `recipient` and `contexts`) and returns `results`, one row per term in input order, as data under go-mcpkit's `untrusted_data`. A row is short by default: the flags, the best candidate with one source, or the first documentation pointer, and counts of what was left out. `full: true` with a single term returns the full record: candidates, alternatives, reasons, written forms and related concepts. One invalid term fails the whole call. A host's `OnMiss` runs once per missed term or compound fallback, in input order, after all lookups and projection checks and before the result is returned; a callback that panics fails the call, and callbacks that ran before it stay run. Snapshot text is normalised and bounded, every list is capped and says how much it left out, and the whole envelope stays within 48 KiB. Failures are fixed texts: temporarily unavailable, invalid input (with what is valid), or a fallback. A host can name its own curated terminology in its own wording through `mcpkit.HostPolicy.Wording`.

A lookup that finds nothing returns `Missing: true`. Under `prototype-v2` an unknown compound whose parts are both known instead returns the meanings of its last part with confidence `low` and basis `compound-head`, and is still a wanted word. The tool builds a record per missed term or compound fallback with `runatal.NewMiss` for `Options.OnMiss`, with the call's context. The record never holds the phrase the word appeared in and no user identity.

With `Options.SaveSuggestion`, the package also declares `add_word_suggestion` ("Submit a word suggestion for review"): a new word with its meaning, another meaning of a known word, or an example. It validates the proposal against the installed snapshot, has the client ask the user to approve the exact text ([go-mcpkit ADR 0005](https://github.com/entur/go-mcpkit/blob/main/doc/adr/0005-write-approval.adoc)), and only then hands the identity-free `runatal.Suggestion` to the host's sink; nothing is published and no weight changes. Serve it on a `Protected` endpoint whose write policy has `Approval`:

```go
ep, err := b.Endpoint("suggestions", mcpkit.EndpointOptions{
	Implementation: impl,
	Access:         mcpkit.Protected(authenticate, "word suggestions need a signed-in user"),
	Instructions:   rule,
	Writes: &mcpkit.WritePolicy{
		Authorize: authorizeWrite,
		Approval: &mcpkit.Approval{
			Audience:    "example-host/production",
			Epoch:       "1",
			Keys:        []mcpkit.ApprovalKey{{ID: "k1", Secret: keySecret}}, // 32 to 64 random bytes, the same on every replica
			Principal:   principal,   // the verified issuer, subject, organisation and OAuth client
			TrustClient: trustClient, // the clients whose confirmation this host accepts
			Question:    "I approve submitting exactly this text for review",
		},
	},
})
if err != nil {
	return err
}
p, err := mcptool.Package(store, runatal.InternalView, mcptool.Options{OnMiss: logMiss, SaveSuggestion: save})
if err != nil {
	return err
}
err = ep.AddPackage(p, mcpkit.HostPolicy{Admit: admit, Authorize: authorize, AllowWrites: true,
	Failures: []mcpkit.Summary{ // answered only before the sink runs
		{Class: mcpkit.ErrApprovalUnavailable, Text: "This client cannot ask you to approve the text, so this attempt submitted nothing. Use a client that supports approval."},
		{Class: mcpkit.ErrApprovalDeclined, Text: "The text was not approved, so this attempt submitted nothing."},
		{Class: mcpkit.ErrApprovalInvalid, Text: "The approval could not be used, for example because it expired, so this attempt submitted nothing."},
	}})
```

For clients without the approval form, such as Microsoft 365, set `Options.StageSuggestion` instead: the tool stages the prepared record in the host's draft store and returns `approval_url`, a page on the host where the same user signs in, sees `mcptool.ReviewText` of the record and approves it; only then does the host commit the record to its sink. The endpoint needs a `WritePolicy` without `Approval`:

```go
stage := func(ctx context.Context, s runatal.Suggestion) (string, time.Time, error) {
	locator, expires, err := drafts.Create(ctx, s) // bounded, one-time and expiring, with no identity but a keyed binding
	return "https://host.example/approve/" + locator, expires, err
}
p, err := mcptool.Package(store, runatal.InternalView, mcptool.Options{StageSuggestion: stage})
```

Build a second package without `SaveSuggestion` or `StageSuggestion` for the other endpoints. The contract lists what a host must have in place first: authorization, quotas, trusted clients and their conformance tests, the approval keys, no identity in the record, retention and deletion, and one sink per edition.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md). Report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## License

[EUPL-1.2](LICENSE.txt).
