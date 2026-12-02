# Repository consolidation and code review

**Reviewed 2026-12-02.** The configured primary branch is **master**. Its initial tip was [fe088da9f558ab221e30c5d16010dd92efb0942a](https://github.com/vvbelousov/Roadmap-Graph/commit/fe088da9f558ab221e30c5d16010dd92efb0942a). The application tree reviewed here is [b2ffde7c27c5015878645c8e10454109350c5a65](https://github.com/vvbelousov/Roadmap-Graph/commit/b2ffde7c27c5015878645c8e10454109350c5a65); the documentation PR follows it. See the [prioritized development roadmap](ROADMAP.md).

## Repository state and integration

The initial checkout was clean. The remote advertised four branches and zero tags. GitHub returned zero open PRs, including drafts, and one merged PR. The tracked tree had no AGENTS.md, contribution guide, CI workflows, or standalone lint command. The primary branch was reported unprotected and had no active branch rules. GitHub reported no Actions runs for the repository during the audit. Candidate PRs had no outstanding review feedback or commit status entries.

| Initial branch | Tip | Disposition |
| --- | --- | --- |
| master | fe088da9f558ab221e30c5d16010dd92efb0942a | Configured default and audit baseline. |
| yt_suport | 025957cc67a091c55301ddbcfad33921eb235800 | Already integrated by [PR #1](https://github.com/vvbelousov/Roadmap-Graph/pull/1). The branch tip is a parent of the initial master tip and their trees are identical. |
| fix_sync | 5894557f720149eb4b671f0de0868e16a5b0b9d6 | Integrated first in [PR #2](https://github.com/vvbelousov/Roadmap-Graph/pull/2), merge 9b5b36b87c4cd0a69037a0d22ddbcd842267d531. Adds entity revisions, durable publication recovery, and organization and mapping guards. |
| fix_slow_tracker_sync | 269736436df7e7f1207d497fe0f1321b36e6585d | Integrated second in [PR #3](https://github.com/vvbelousov/Roadmap-Graph/pull/3), merge b2ffde7c27c5015878645c8e10454109350c5a65. PR branch audit/tracker-consolidation carries the original commit and a reviewed follow-up. |

Commit ancestry, patch equivalence via git cherry, and tree diffs established that both fix commits were unique relative to the initial primary branch. The slow-sync branch contains the integrity change as its parent, so #3 reviewed only the worker changes and follow-up after #2 landed. Both PRs were mergeable without conflicts. Each used a regular GitHub merge pinned to its reviewed head. The original source branches were retained. No outstanding initial candidate was excluded as unfinished or blocked.

The consolidated worker persists local edits and uploads from the durable SQLite outbox. For explicit queue membership the field path uses the bound issue's stable ID and a version-checked write. Periodic and manual reconciliation verify arbitrary query membership and synchronize incoming changes. The integration follow-up prevents targeted retries from blocking that full path, preserves legacy link intents when new edge keys are queued, and defers a reverted local link edit if applying it would overwrite an independent remote change. The worker also revalidates the generation and retry eligibility of an operation read from a batch snapshot.

## Confirmed defects and security findings

| Severity | Finding and practical impact | Evidence |
| --- | --- | --- |
| **High** | Compose publishes authenticated HTTP on all host interfaces by default. Both quick-start guides say loopback, and Compose defaults secure cookies to false for local HTTP. An operator relying on the guides may expose credentials or a session on the host network. This configuration predates consolidation. | [Compose port and cookie settings](../docker-compose.yml#L4), [English setup guide](../README.md#L33), [Russian setup guide](../START_HERE_RU.md#L33), [Docker port publishing](https://docs.docker.com/engine/network/port-publishing/). |
| **High** | Conflict resolution can accept a stale decision and apply a remote value the operator has never seen. A milestone revision protects the local entity. The request has no revision or token for the Tracker conflict snapshot itself. Local emulator reproduction changed the remote title twice with an unchanged milestone revision, then submitted the first dialog's decision. The API returned 200 and saved the second remote title. | [Resolve request and revision check](../backend/internal/server/tracker_api.go#L561), [remote value applied from the current conflict](../backend/internal/server/tracker_api.go#L604), [milestone revision trigger](../backend/internal/server/migrations/004_integrity.sql#L8). |
| **High** | The existing Docker Go pin is 1.27.3. Govulncheck using that toolchain reports a reachable net/http availability advisory, GO-2026-6859, fixed in 1.27.4. This is a scanner result against application call paths. The audit did not exercise the failure against a live server. | [Dockerfile backend stage](../Dockerfile#L8), [request body limit](../backend/internal/server/server.go#L78), [Go advisory](https://pkg.go.dev/vuln/GO-2026-6859). |
| **Medium** | The frontend lockfile resolves ws 8.22.0. Full npm audit flags a high-severity availability advisory. The dependency is in the development toolchain, and the production-only audit reports zero advisories. The lockfile predates consolidation. | [ws lock entry](../frontend/package-lock.json#L2238), [GitHub advisory](https://github.com/advisories/GHSA-37g9-w4hg-h9qr). |

## Risks and improvement opportunities

| Severity | Observed code and risk | Evidence |
| --- | --- | --- |
| **High** | Any authenticated write increments one global Tracker epoch. Broad runs discard results when that epoch changes, and periodic scheduling advances to the normal interval after an aborted run. Sustained unrelated writes can delay incoming reconciliation. The race tests cover protection from stale writes, while fairness under sustained changes remains unmeasured. | [HTTP write epoch](../backend/internal/server/server.go#L147), [network boundary and validation](../backend/internal/server/tracker_worker.go#L37), [poll scheduling](../backend/internal/server/tracker.go#L660). |
| **Medium** | A worker sweep reads all due outbox rows, and a publication dispatch calls a project-wide publication function that reads the graph and processes multiple journal entries. A large backlog raises per-sweep overhead and a failure can delay other publication intents. Individual issue updates pass the targeted request-count test. | [Outbox sweep](../backend/internal/server/tracker_worker.go#L125), [publication dispatch](../backend/internal/server/tracker_worker.go#L205), [project publication loop](../backend/internal/server/tracker_sync.go#L577). |
| **Medium** | Startup applies migrations through v5 transactionally for v4/v5, while there is no upper-version check. The publication journal and pending operation recovery need an operator-tested volume restore and downgrade contract. Restart and migration fixtures cover only application-level recovery. | [Startup migration flow](../backend/internal/server/db.go#L26), [publication journal migration](../backend/internal/server/migrations/004_integrity.sql#L3), [outbox generation migration](../backend/internal/server/migrations/005_tracker_generation.sql#L1), [populated migration fixture](../backend/internal/server/integrity_test.go#L179). |
| **Medium** | The UI loads graph and scheduling conflicts concurrently through distinct API calls. Their SQLite snapshots can disagree across an intervening write. The browser also rerenders SVG marks and edges from the loaded graph, and full target-size rendering, same-date collisions and keyboard navigation remain unmeasured. | [Frontend refresh](../frontend/src/App.svelte#L215), [conflict endpoint](../backend/internal/server/server.go#L187), [SVG marker and edge derivation](../frontend/src/App.svelte#L154). |
| **Medium** | No automated PR feedback existed during the audit. Validation depends on local toolchain availability and operators following the verification guide. The review also found obsolete reorder-request and polling descriptions in the backend guide, corrected alongside this report. | [Main API contract](API.md#entity-revision-contract-migration-4), [backend guide](../backend/README.md), [prior verification](VERIFICATION.md). |
| **Low** | Shared auth and in-process sessions are consistent with the small-team model. Multi-user attribution and a portable graph schema would require explicit product decisions. The current single-process SQLite and Tracker design fits the demonstrated workload. | [Authentication architecture](ARCHITECTURE.md#authentication-and-security), [startup and database lifecycle](../backend/cmd/roadmap/main.go#L39). |

## Validation

Checks used disposable local SQLite databases, the existing Go Tracker emulator and browser fixtures. The per-stage backend suites used Go 1.24.9. The consolidated native binary and vulnerability scan also used the Dockerfile's Go 1.27.3. Frontend tests used Node.js 24 and the existing lockfile. Chromium 158 provided the browser fallback after the system launcher and standard Playwright download failed in the audit environment.

| Check | Initial master | After #2 | After #3 |
| --- | --- | --- | --- |
| Go race suite and server statement coverage | Passed, 77.2% | Passed, 76.5% | Passed, 78.3% |
| go vet and native backend compile | Passed | Passed | Passed |
| npm ci, frontend type check and production build | Passed | Passed | Passed |
| Frontend unit tests | 25 passed | 30 passed | 30 passed |
| Native executable smoke, including restart and persistence | Passed | Passed | Passed |
| Isolated Playwright browser tests | 4 passed | 5 passed | 5 passed |
| Git whitespace and merged tree verification | Clean checkout | Passed, merge tree matched fix_sync | Passed, merge tree matched the validated PR head |
| Full npm audit / production-only npm audit | 1 high dev advisory / 0 advisories | Dependency files unchanged | Same lock, 1 high dev advisory / 0 advisories |
| Go vulnerability scan with deployment toolchain | Deployment pin existed at baseline | Deployment pin unchanged | 1 reported reachable standard-library advisory |

The final Tracker request-count test recorded GET, PATCH, GET for one issue in a 120-issue fixture, with zero searches and zero link requests. The dependency tests verify that lost-response recovery uses only affected endpoints. The deferred-intent regression tests cover old link payloads, query-only and mixed selections, and a reverted link edit. The Go 300-milestone/500-edge in-memory conflict and reachability benchmark ran at **0.27–0.44 ms/op** in three samples. It excludes SQLite, HTTP and browser rendering.

**Unverified:** Docker build/runtime and Docker volume restore, due to the unavailable container engine. Timing of the dense 30-project SVG timeline and acceptance against a real Tracker organization remain open. No application deployment or release was performed.
