# Changelog

## [0.3.0](https://github.com/entur/go-runatal/compare/v0.2.0...v0.3.0) (2026-12-03)


### Features

* let a host approve word suggestions on its own page ([#11](https://github.com/entur/go-runatal/issues/11)) ([1cf76f3](https://github.com/entur/go-runatal/commit/1cf76f3ab6c73eb3c7b9fb5354ad1d681656358f))

## [0.2.0](https://github.com/entur/go-runatal/compare/v0.1.0...v0.2.0) (2026-12-03)


### ⚠ BREAKING CHANGES

* a package built with Options.SaveSuggestion registers only on a protected endpoint whose mcpkit.WritePolicy has Approval, with HostPolicy.AllowWrites and host texts for ErrApprovalUnavailable, ErrApprovalDeclined and ErrApprovalInvalid. go-mcpkit v0.7.0 requires Go 1.27.4.

### Features

* submit word suggestions only through approval of their exact text ([#9](https://github.com/entur/go-runatal/issues/9)) ([8412bee](https://github.com/entur/go-runatal/commit/8412bee9e47757d93067c337a36ef2f6f270720a))

## 0.1.0 (2026-12-01)


### Features

* add the Runatal engine, refresh store and MCP tool package ([#1](https://github.com/entur/go-runatal/issues/1)) ([6c51c41](https://github.com/entur/go-runatal/commit/6c51c415458559d04fd2314cd51ae6d5d768aee6))
