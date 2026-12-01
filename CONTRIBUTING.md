# Contributing

Read [AGENTS.md](AGENTS.md) and the contract, [doc/contract.adoc](doc/contract.adoc).

## Checks

```sh
gofmt -l .                                   # must print nothing
go mod tidy -diff && go -C tools mod tidy -diff
go vet ./... && go test -race -shuffle=on ./...
GOARCH=386 go test ./...                     # 32-bit
golangci-lint run                            # v2.15.0
go -C tools tool govulncheck -C .. ./...
actionlint && uvx zizmor@1.31.1 --offline .github/
shellcheck .github/scripts/*.sh && bash .github/scripts/tag-audit_test.sh
```

Tests never use the network and stay quick.

## Commits

[Conventional Commits](https://www.conventionalcommits.org/), signed, squash-merged only (the squash message is the commit release-please reads). `feat:` is a minor release, `fix:` a patch; below 1.0.0 a breaking `!` bumps the minor.

## Never auto-merged

Every change needs a code owner's review, dependency updates included. A change to the snapshot contract, the scoring rules, the partner provenance rules, the suggestion identity or the tools' wire output also changes `doc/contract.adoc` in the same pull request.
