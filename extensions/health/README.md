# Health

The standalone Health extension package. This first stage contains the package
root, its declarative home page, and the private seams that the intake,
strength, archive and device slices implement independently.

## Current scope

- One `home` navigation page in `en`, `ja` and `zh-Hans`.
- Compatibility parsing for the previous intake and strength page-state shapes.
- No hub permissions, tools, schedules, background jobs or record writes.
- No live health data source. An unavailable area is labelled **Not connected**
  or **Unavailable**, never shown as a zero total.
- Every rendered Health view is marked `no_cache`.

The package is not added to a default installation or an essentials collection.
Merging its source does not publish it; publication remains a separate explicit
market release step after the feature slices and host capability checks exist.

## Private feature contract

`internal/healthapi` is private to this module. Feature slices register:

- a `Page` for their area, and optionally a `StatusProvider` for its home row;
- a `WriteCapability` method on pages with mutations.

The root refuses to forward a write action unless the configured `Access` allows
that capability. Production currently uses `NoAccess`; the integration stage
constructs access from verified host support and the bound installation.
`internal/healthtest` contains deterministic clocks, fakes and shared route
fixtures for parallel slice tests.

Feature state stays opaque to the root. The root only reads `page` to choose an
area, preserves the original state for the feature, and bounds it to 16 KiB.
