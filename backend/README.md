# Backend

Go standard HTTP server, SQLite via `mattn/go-sqlite3` (CGO), bcrypt local authentication.

```sh
export ROADMAP_PASSWORD='replace-with-a-long-unique-password'
export ROADMAP_COOKIE_SECURE=false # local HTTP only; production HTTPS defaults true
export ROADMAP_DEMO=true          # optional; unlocks explicit empty-database demo init
export ROADMAP_STATIC=../frontend/dist
go run ./cmd/roadmap
```

`ROADMAP_ADDR` defaults `:8080`; `ROADMAP_DB` defaults `data/roadmap.db`. Database directory is created mode 0700; DB mode 0600. Use a dedicated user. SQLite WAL/SHM files reside with DB and need the same private directory. One SQLite connection, WAL mode, foreign keys enabled, 5s busy timeout. Application writes are serialized to make hard-dependency cycle checks atomic within this process. Run one application process per SQLite database.

Authentication: `POST /api/auth/login {"password":"..."}` sets HttpOnly `rg_session`, SameSite=Strict, 12-hour lifetime and returns `{authenticated:true,csrf_token}`. `GET /api/auth/session` returns current state. All other API endpoints require the session cookie; writes require `X-CSRF-Token`. Logout is `POST /api/auth/logout`. Sessions are memory resident and restart invalidates them. Password is supplied by deployment environment, bcrypt-hashed at process start and never stored in SQLite; do not commit environment secrets. Production requires HTTPS with the secure cookie default. Login rate limit is 15 failed attempts per network peer per 15 minutes; behind a reverse proxy this limit is shared by its peer address (forwarded headers are deliberately not trusted).

API errors are `{error:{code,message}}`. List routes return JSON arrays; create and update return entities. Input body limit 1 MiB. Unknown fields, malformed JSON, invalid calendar dates, unsafe external URL schemes, missing references, duplicate edges and hard cycles are rejected. Project and milestone PATCH require the editing revision and accept changed mutable fields. A missing or stale revision returns 409. Use empty strings to clear optional text values.

- `/api/projects` GET/POST; `/{id}` GET/PATCH/DELETE. `PUT /api/projects/order {"ids":["p1","p2"],"revisions":{"p1":3,"p2":8}}` atomically reorders all lanes and returns the sorted project array; Supply every project ID once with its expected revision. Incomplete, duplicated, unknown or stale entries leave the order unchanged.
- `/api/milestones` GET/POST; `/{id}` GET/PATCH/DELETE. GET filters `project_id`, `status`, `milestone_type`, `q`, `from`, `to`.
- `/api/dependencies` GET/POST; `/{id}` DELETE. Fields `prerequisite_milestone_id`, `dependent_milestone_id`, `dependency_type` (`requires` or `related_to`). Arrow is prerequisite → dependent.
- `/api/graph` GET `{projects,milestones,dependencies}` in a consistent read transaction.
- `/api/analysis/conflicts` GET conflicts array `{prerequisite_milestone_id,dependent_milestone_id,days,category}`.
- `/api/milestones/{id}/impact` GET `{direct,transitive,prerequisites,conflicts,existing_conflicts,new_conflicts}`. ID arrays; transitive excludes direct. Optional `planned_date=YYYY-MM-DD` previews without saving. Conflicts lists cover the full graph; direct/transitive/prerequisites are hard dependency traversal only.
- `/api/settings` GET/PUT string map, persisted transactionally; PUT merges keys.
- `/api/demo` POST only with `ROADMAP_DEMO=true`, only if zero projects. Inserts fictional demo transactionally.
- `/healthz` GET unauthenticated database liveness.

Conflict semantics: only hard edges constrain scheduling. Availability is prerequisite `completed_date` for completed milestones, otherwise its `planned_date`. Completed milestones require actual completion date. Completed dependents and cancelled endpoints do not create scheduling conflicts. Completing a prerequisite does not change descendants. Impact identifies possible effects; it does not propagate predicted dates or automatically move milestones.

Embedded SQL migrations are recorded in `schema_migrations`. The current schema is v7. Migration v4 adds project and milestone revisions, outbox organization context, and the Tracker publication journal. Migration v5 adds outbox generations. Migration v6 adds the transactional graph audit. Migration v7 separates unlinking from Tracker import exclusion and keeps existing exclusions. Back up the SQLite database before upgrading. Startup initializes the schema without inserting demo data and rejects databases with newer schema versions before running migrations.

```sh
go test ./...
go test -race -cover ./...
go vet ./...
go test ./internal/server -run '^$' -bench . -benchmem
```

## Optional Yandex Tracker

Migration v2 adds connection metadata, stable issue baselines/conflicts, the durable outbox, dependency baselines, import previews and retry cooldowns. Migration v3 splits shared connection settings from revisioned `tracker_project_config`, assigns stable selection IDs and project-owned outbox/preview records, and preserves legacy identity/retry state transactionally. Ambiguous legacy destinations are retained with review warnings and paused. All execution paths resolve the milestone/project owner’s configuration; cross-project hard dependencies belong to the prerequisite project. Shared connection APIs and project-scoped mapping/import/sync APIs are separate, and stale saves return 409. `StartTracker(ctx)` runs targeted outbox uploads and periodic or manual reconciliation in the existing process. Configure `ROADMAP_TRACKER_TOKEN` only in the backend environment; no token or custom API destination is accepted by integration endpoints. The connection is disabled by default. See [Tracker setup and recovery](../docs/TRACKER.md), [API routes](../docs/API.md), and [executed checks](../docs/VERIFICATION.md).
