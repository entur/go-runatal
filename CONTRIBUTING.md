# Contributing

Read [AGENTS.md](AGENTS.md) and the contract, [doc/contract.adoc](doc/contract.adoc).

## AI-generated contributions only

We accept AI-generated contributions only. Hand-written human code, issues, bug-fixes, and code comments are respectfully declined.

Use an AI assistant to draft your contribution. Humans choose the problem, guide the work, review the result, and remain responsible for what they submit. Contributions must still meet the review, testing, security, and documentation requirements in this guide.

Documentation, translations, and discussion may combine human and AI authorship.

## Checks

```sh
gofmt -l .                                   # must print nothing
go mod tidy -diff && go -C catalog mod tidy -diff && go -C tools mod tidy -diff
go vet ./... && go test -race -shuffle=on ./...
go -C catalog build ./... && go -C catalog vet ./... && go -C catalog test -race -shuffle=on ./...
GOARCH=386 go test ./...                     # 32-bit
golangci-lint run                            # v2.15.0
(cd catalog && golangci-lint run --config ../.golangci.yaml ./...)
go -C tools tool govulncheck -C .. ./...
go -C tools tool govulncheck -C ../catalog ./...
actionlint && uvx zizmor@1.31.1 --offline .github/
```

Set `FIRESTORE_EMULATOR_HOST` to a running Firestore emulator to include the catalog integration tests.
They skip locally without an emulator and fail in CI if the variable is missing. Other tests run offline.

## Commits

[Conventional Commits](https://www.conventionalcommits.org/), signed, squash-merged only (the squash message is the commit release-please reads). `feat:` is a minor release, `fix:` a patch; below 1.0.0 a breaking `!` bumps the minor.

## Never auto-merged

Every change needs a code owner's review, dependency updates included. A change to the snapshot contract, the scoring rules, the partner provenance rules, the suggestion identity or the tools' wire output also changes `doc/contract.adoc` in the same pull request.
