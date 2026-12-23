# Changelog

## [Unreleased]

## [0.1.0] - 2026-12-23

Released as `event/v0.1.0`.

### Added

- The module, with what was `github.com/luminyra/till/api/event`, which is gone: change the import path, the names, bodies and subjects are the same. `Type` and `ErrMalformed` are those of dove's envelope module, so that errors now read `malformed event body` without `till/event:`.
- `Subjects`, the filter of the subjects of an app's events, or of every app's.
