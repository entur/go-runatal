# AGENTS.md

Follow [entur/ai](https://github.com/entur/ai) ([CONVENTIONS.md](https://github.com/entur/ai/blob/main/CONVENTIONS.md), [guides/reference/go.md](https://github.com/entur/ai/blob/main/guides/reference/go.md)); the rules below take precedence.

- Module `github.com/entur/go-runatal`, root `package runatal`. v0.x: the API may change before 1.0.
- Go `1.27.5` (the `go` directive). CI tests that floor and the current stable release.
- Public repository: nothing internal to Entur in files, commits or PRs. Test data is synthetic and public-safe: no
  real snapshot, no internal source, URL, API, team channel or product name. A host supplies its own contact
  (`mcptool.Options.Contact`) and wording (`mcpkit.HostPolicy.Wording`).
- The contract in `doc/contract.adoc` (AsciiDoc) covers snapshot schema 1.2, engine rules, refresh, "Catalog storage",
  missing words, word suggestions and the MCP tools. Change it in the same pull request as the code that changes
  the contract. Decisions live in ADRs under `doc/adr/` (AsciiDoc).
- The root and `refresh` packages depend only on `golang.org/x/text`, pinned in `go.mod`: no cloud, database, MCP or
  logging SDK. `mcptool` may also build on go-mcpkit and the modules it pulls in, never on `refresh` or a cloud or
  logging SDK. `TestImportGraph` enforces this per package and pins every `go.mod` requirement. `mcptool`'s
  `TestLibraryRules` checks its own source: direct imports from a reviewed allowlist only, and no `go` statement,
  `time.AfterFunc`, `init` or package state other than sentinel errors.
- Only the nested `catalog` module may depend on `cloud.google.com/go/firestore` and the modules it pulls in.
- `add_word_suggestion` stays approval-only: `Prepare` with `SaveSuggestion` (ADR 0002), or a `Handle` that only
  stages a draft for the host's approval page with `StageSuggestion` (ADR 0003); never a `Handle` that commits. Its
  review text is a safety contract: change it only with the contract and hand-written goldens.
- No mutable package-level state and no `init`. The exception is sentinel errors (`var ErrX = errors.New(...)`).
  No hidden goroutines, environment reads or global logging in library code.
- The engine is immutable after `Load`; results are copies.
- Test fixtures: `testdata/internal/` is generated from `internalFixture` (`internal_fixture_test.go`) with
  `go test -run TestInternalFixtureFiles -update-internal-fixture`, and `testdata/partner/` from `partnerFixture`
  (`partner_fixture_test.go`) with `go test -run TestPartnerFixtureFiles -update-partner-fixture`. Do not hand-edit
  them. Expected values are derived by hand from the rules and the fixture and reviewed; never copy them from the
  engine's output.
- Dev tools live in `tools/`, never in the root `go.mod`.
- Workflows: every `uses:` pinned to a full SHA with a `# vX.Y.Z` comment; `permissions: {}` at the top, job-level
  grants, `persist-credentials: false`, no caches, no secrets. Run `actionlint` and `zizmor` after changes.
- Signed Conventional Commits; run the checks in CONTRIBUTING.md first.
- Write PR descriptions in ASD-STE100 (Simplified Technical English). Keep the complete description under 4,000 UTF-8 bytes after JSON encoding. Include the footer in this count.

`CLAUDE.md` is a symlink to this file; edit `AGENTS.md`.
