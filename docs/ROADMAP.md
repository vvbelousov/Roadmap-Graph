# Development roadmap

The [repository review](REPOSITORY_REVIEW.md) contains code references, reproduction evidence and validation results. Priorities reflect impact on deployment, Tracker data integrity and roadmap planning. Effort is an estimate in engineering days for one contributor.

The audit follow-up adds loopback Compose publishing, patched Go and frontend dependency versions, versioned conflict decisions, and pull-request verification. The graph view derives scheduling conflicts from its loaded snapshot. The outbox processes bounded batches, publication failures are isolated in the targeted worker, and an unrelated local write no longer invalidates a Tracker selection search.

Between Tracker selection pages, reconciliation now processes one queued field
update before continuing. The emulator verifies request order and checks that old
page data cannot revert the new value. The SQLite verification covers populated
v3/v4/v5 backups and replay against the emulator, plus a v4 upgrade and volume
restore in Docker Compose. Tracker settings and milestone details show active
outgoing requests and scheduled retries.

## Near-term improvements

| Priority and item | Problem and impact | Proposed change | Dependencies and effort | Acceptance criteria |
| --- | --- | --- | --- | --- |
| **P2 — Measure and improve dense timeline UX** | The Go analysis benchmark covers neither browser rendering nor same-date collisions. Dense diagrams can hide labels and make keyboard navigation difficult. | Add a deterministic 30-project/300-milestone/500-edge fixture. Measure Fit, hover, filtering and zoom before changing SVG rendering. Address label placement and keyboard navigation first. Add culling only if measurements justify it. | Repeatable browser runner and agreed reference profile. **3–5 days.** | Publish baseline and updated p95 interaction measurements. Meet a p95 hover/filter budget of 100 ms from input to visible response on the documented reference profile. Keyboard users can move between markers and read intentional same-date collisions. Dependencies remain visible and hover highlighting remains correct. |

## Longer-term development

| Priority and item | Problem and impact | Proposed change | Dependencies and effort | Acceptance criteria |
| --- | --- | --- | --- | --- |
| **P2 — Reviewable scenario comparisons** | Current simulation previews one milestone's date. A coordinated release change requires comparing several proposed dates against the same graph. | Add named multi-milestone drafts with original and proposed dates, new versus existing conflicts, and explicit revision-checked apply. | Stable graph snapshots and the dense timeline fixture. **5–8 days.** | Preview sends no mutations. Review shows new and cleared conflicts. Applying a stale scenario rejects it without partial graph or Tracker work. Downstream dates change only when explicitly selected. |
| **P3 — Traceable collaboration and portable data** | Shared auth and in-memory sessions provide no operator attribution. Operators lack a versioned exchange format. | Decide whether to use trusted proxy identity or local identities after piloting. Add an audit trail to the existing mutation transactions, followed by versioned export and validated import. | Stable revision and backup contracts, operator feedback. **7–12 days.** | A pilot can identify who changed graph data. A versioned export/import round trip preserves graph IDs, dates and dependency direction, and rejects invalid imports atomically. Tracker credentials are excluded. |

## Next milestone — Readable dense timelines

Target **3–5 engineering days**. Establish browser measurements on the 30-project
fixture, then improve label placement and keyboard navigation. Keep dependency
edges visible and check that hover and filtering meet the documented p95 budget.
