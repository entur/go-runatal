# Changelog

## [0.9.0](https://github.com/entur/go-runatal/compare/v0.8.0...v0.9.0) (2026-12-17)


### Features

* **catalog:** set abbreviationOf when approving an abbreviation ([#43](https://github.com/entur/go-runatal/issues/43)) ([c636038](https://github.com/entur/go-runatal/commit/c636038f6ddae71e3f874cb0e080eb4c6f09586f))

## [0.8.0](https://github.com/entur/go-runatal/compare/v0.7.1...v0.8.0) (2026-12-16)


### Features

* **catalog:** derive approved concept IDs from the term ([#41](https://github.com/entur/go-runatal/issues/41)) ([62b1844](https://github.com/entur/go-runatal/commit/62b1844fc35bc42f8e082a9011bdc18fae8e31c5))

## [0.7.1](https://github.com/entur/go-runatal/compare/v0.7.0...v0.7.1) (2026-12-16)


### Bug Fixes

* find punctuated labels and their inflections under both rules profiles ([#39](https://github.com/entur/go-runatal/issues/39)) ([1270f8a](https://github.com/entur/go-runatal/commit/1270f8aa45d219f99c4595aba17e27aaff952a09))

## [0.7.0](https://github.com/entur/go-runatal/compare/v0.6.0...v0.7.0) (2026-12-16)


### ⚠ BREAKING CHANGES

* **catalog:** Decode refuses documents stored under v0.1.0's base64 keys. Re-key an existing catalog before upgrading.

### Features

* **catalog:** use the record ID as a readable document key ([#37](https://github.com/entur/go-runatal/issues/37)) ([df10645](https://github.com/entur/go-runatal/commit/df10645f3775a24021220bde1cdcf5cb55ab624b))

## [0.6.0](https://github.com/entur/go-runatal/compare/v0.5.1...v0.6.0) (2026-12-16)


### Features

* add the catalog module that publishes both editions from Firestore ([#29](https://github.com/entur/go-runatal/issues/29)) ([04025aa](https://github.com/entur/go-runatal/commit/04025aaf8b15689eacb25deb093663ac5444d751))
* keep word suggestions in the catalog and publish an approval in its commit ([#34](https://github.com/entur/go-runatal/issues/34)) ([473ec46](https://github.com/entur/go-runatal/commit/473ec460ee075cac78f59a2c67e014ce8701be4a))


### Bug Fixes

* require Go 1.27.5 for its standard library security fixes ([#28](https://github.com/entur/go-runatal/issues/28)) ([fefcec5](https://github.com/entur/go-runatal/commit/fefcec5afc76454563e7c565da5e37bc163b6839))

## [0.5.1](https://github.com/entur/go-runatal/compare/v0.5.0...v0.5.1) (2026-12-10)


### Bug Fixes

* give a preferred label sender points only against a tagged rival ([#25](https://github.com/entur/go-runatal/issues/25)) ([509531a](https://github.com/entur/go-runatal/commit/509531a3f7fc30a806724f008167e57947762944))

## [0.5.0](https://github.com/entur/go-runatal/compare/v0.4.0...v0.5.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* the status of a concept's preferred label is reported as `primary`, not `pref`, in `reasons[].value` and `labels[].status`.

### Features

* add the prototype-v2 rules profile ([#21](https://github.com/entur/go-runatal/issues/21)) ([f3355d5](https://github.com/entur/go-runatal/commit/f3355d5e04295686b2a0e67c7296bfce6ed6201f))
* do not show hidden forms and name the primary status ([#23](https://github.com/entur/go-runatal/issues/23)) ([bb93570](https://github.com/entur/go-runatal/commit/bb9357067297e2aa7ab80ba48ad47aa562233bb2))
* explain the head of an unknown compound under prototype-v2 ([#24](https://github.com/entur/go-runatal/issues/24)) ([1ad406b](https://github.com/entur/go-runatal/commit/1ad406b4499f7b4c776a47125ad68cd9755ab554))

## [0.4.0](https://github.com/entur/go-runatal/compare/v0.3.0...v0.4.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* the tool input property term is replaced by terms, an array of 1 to 10 strings, and term is refused. The payload is {"results": [...]} instead of one record: read untrusted_data.results[0], and set full: true to get the full meaning fields (preferred_label, scores, reasons, labels, related, detail_sources, alternatives) that the old payload held. A client that sends term gets the invalid-input text, which names terms.

### Features

* look up several words per call and answer short by default ([#19](https://github.com/entur/go-runatal/issues/19)) ([a085a1d](https://github.com/entur/go-runatal/commit/a085a1d9f2c690927df61515e3900fce90ef205f))
* point to standard documentation for classes the dictionary leaves out ([#17](https://github.com/entur/go-runatal/issues/17)) ([0737ae0](https://github.com/entur/go-runatal/commit/0737ae0c012f1c994b44c0fe83a6189f63215f92))
* show every written form and the related concepts of a meaning ([#18](https://github.com/entur/go-runatal/issues/18)) ([8c0776c](https://github.com/entur/go-runatal/commit/8c0776c1a1a8b1aacd7eebc40ace44e2178f2a98))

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
