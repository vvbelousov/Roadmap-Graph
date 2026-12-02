# Development roadmap

The [repository review](REPOSITORY_REVIEW.md) contains code references, reproduction evidence and validation results. Priorities reflect impact on deployment, Tracker data integrity and roadmap planning. Effort is an estimate in engineering days for one contributor.

The audit follow-up adds loopback Compose publishing, patched Go and frontend dependency versions, versioned conflict decisions, and pull-request verification. The graph view derives scheduling conflicts from its loaded snapshot. The outbox processes bounded batches, publication failures are isolated in the targeted worker, and an unrelated local write no longer invalidates a Tracker selection search.

Between Tracker selection pages, reconciliation now processes one queued field
update before continuing. The emulator verifies request order and checks that old
page data cannot revert the new value. The SQLite verification covers populated
v3/v4/v5 backups and replay against the emulator, plus a v4 upgrade and volume
restore in Docker Compose. Tracker settings and milestone details show active
outgoing requests and scheduled retries.

## Dense timeline and collaborative planning

The dense timeline milestone adds a browser fixture with 30 projects, 300
milestones and 500 dependencies. Markers with intersecting labels use separate
tracks while retaining their date positions. Arrow keys move among milestones
in the current lane and between projects. Tests verify that all 500 edges
remain visible and that keyboard users can select milestones with the same date.
See [browser measurements](TIMELINE_PERFORMANCE.md).

The scenario panel previews coordinated date changes and compares new, cleared
and changed conflicts. Applying a reviewed scenario checks the original graph
snapshot and commits dates, Tracker queue entries and audit events together.
Named sign-in, transactional graph activity and portable workspace files are
available through [the application configuration and settings](../README.md#named-accounts-and-activity).
