# Changelog

## [0.4.0](https://github.com/entur/go-runatal/compare/catalog/v0.3.0...catalog/v0.4.0) (2026-12-17)


### Features

* **catalog:** set abbreviationOf when approving an abbreviation ([#43](https://github.com/entur/go-runatal/issues/43)) ([c636038](https://github.com/entur/go-runatal/commit/c636038f6ddae71e3f874cb0e080eb4c6f09586f))

## [0.3.0](https://github.com/entur/go-runatal/compare/catalog/v0.2.0...catalog/v0.3.0) (2026-12-16)


### Features

* **catalog:** derive approved concept IDs from the term ([#41](https://github.com/entur/go-runatal/issues/41)) ([62b1844](https://github.com/entur/go-runatal/commit/62b1844fc35bc42f8e082a9011bdc18fae8e31c5))

## [0.2.0](https://github.com/entur/go-runatal/compare/catalog/v0.1.0...catalog/v0.2.0) (2026-12-16)


### ⚠ BREAKING CHANGES

* **catalog:** Decode refuses documents stored under v0.1.0's base64 keys. Re-key an existing catalog before upgrading.

### Features

* **catalog:** use the record ID as a readable document key ([#37](https://github.com/entur/go-runatal/issues/37)) ([df10645](https://github.com/entur/go-runatal/commit/df10645f3775a24021220bde1cdcf5cb55ab624b))

## 0.1.0 (2026-12-16)


### Features

* add the catalog module that publishes both editions from Firestore ([#29](https://github.com/entur/go-runatal/issues/29)) ([04025aa](https://github.com/entur/go-runatal/commit/04025aaf8b15689eacb25deb093663ac5444d751))
* keep word suggestions in the catalog and publish an approval in its commit ([#34](https://github.com/entur/go-runatal/issues/34)) ([473ec46](https://github.com/entur/go-runatal/commit/473ec460ee075cac78f59a2c67e014ce8701be4a))
