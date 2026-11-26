# Rootlet Product Foundation Mission

## Goal

Deliver Rootlet as a local-first, single-binary Minecraft server manager that is trivial to deploy, minimizes time to first successful launch, reduces routine operating effort, and makes maintenance changes safe and recoverable.

## Success criteria

- [ ] A user can place one Rootlet binary in a server directory, start it, and open the embedded management UI without deploying a separate frontend, database, or control service.
- [ ] Existing Server Packs and newly created servers have clear paths to a successful first start without requiring users to manually construct Java commands.
- [ ] Common server lifecycle, configuration, player-access, scheduling, log, and diagnostic operations are available through Rootlet with clear failure states.
- [ ] Backup, restore, maintenance, and Pack-update operations have explicit safety boundaries and a practical recovery path.
- [ ] Rootlet remains understandable as one local manager for one server directory and one owned server process.
- [ ] Product features remain organized under the four mission goals rather than promoting implementation mechanisms into independent product goals.

## Non-goals/constraints

- Non-goal: Build a multi-host fleet manager, hosted control plane, or general-purpose process orchestrator.
- Non-goal: Build a generic desired-state reconciliation engine, resource graph, or arbitrary workflow platform.
- Non-goal: Require Pack authors or server operators to hand-author low-level launch commands as the normal path.
- Non-goal: Prohibit an embedded SQLite database forever; introduce it only when durable operational history or querying justifies it.
- Constraint: Rootlet must require no external database or service for its baseline operation.
- Constraint: Distribution remains a single Go binary with the static Svelte UI embedded.
- Constraint: One Rootlet manages one server root and one owned server process.
- Constraint: Configuration and execution retain direct argv, path-containment, atomic-write, revision-guard, process-ownership, and operation-serialization guarantees.
- Constraint: Prefer fixed, linear user and preparation flows over generalized orchestration abstractions.
- Constraint: Each phase must establish an accepted brief before implementation planning begins.

## Current status

**Current status:** paused

- Phase deferred: Phase 2 — Instance Declaration Cutover (Tasks 13-14 deferred pending the planned frontend/backend refactor and real-world testing)

## Phase overview

The four product goals are not delivery phases. Phase 1 established the shared instance declaration contract. Phase 2 replaces the development-era contract across storage, setup, runtime, API, and UI.

## Phase 1 — Instance Declaration Contract

**Outcome-level goal:**
- [x] `instance.toml` has one accepted purpose, ownership model, schema boundary, and lifecycle that can support fast first launch without binding the product to premature implementation architecture.

**Active plans:**
- none

**Exit condition:**
- An accepted brief defines who produces and consumes `instance.toml`, when it is read or generated, its portable and launcher-local boundaries, required and optional content, validation and compatibility rules, representative examples, and the information explicitly excluded from it.

## Phase 2 — Instance Declaration Cutover

**Outcome-level goal:**
- [ ] The accepted declaration contract is the only active end-to-end manifest, local-state, setup, launch, API, and UI behavior, with automatic first adoption and no development-era compatibility path.

**Active plans:**
- `.ramblings/plans/2026-11-24-instance-declaration-cutover.md`

**Exit condition:**
- Strict manifest and local-state contracts, automatic adoption, setup-before-Start, managed/Hook/external execution, fixed-root process handling, API/UI flows, and cross-platform verification all satisfy the accepted Phase 1 brief; the linked checklist is complete.

## Progress summary

- Completed phases: Phase 1 — Instance Declaration Contract
- Blocked: no blocker; remaining Phase 2 closure work was deferred by operator decision
- Next phase: define the frontend/backend refactor, then decide whether to resume Phase 2 Tasks 13-14 against the resulting implementation

## Key decisions

- Minimum deployment cost is the first product goal because it is a prerequisite for fast startup and every later user flow.
- Fast first start, low-cost daily operation, and recoverable maintenance are the remaining top-level product outcomes.
- Instance manifests, readiness, Java and Loader preparation, hooks, player tools, backups, and updates are supporting mechanisms or features, not peer product goals.
- Baseline operation requires no external database; local files remain sufficient initially, while embedded SQLite remains available for future activity history, scheduling, indexes, or diagnostic queries.
- Rootlet will favor specific linear flows for known server-management work instead of importing a broad declarative orchestration architecture.
- The existing overall UI design remains the product baseline; later work may adjust presentation and interaction details to fit accepted flows, but does not begin with a broad visual redesign.
- Historical briefs and plans were archived before this mission so they do not silently constrain the redefinition.
- The accepted portable contract uses one-time adoption, strict setup/process unions, fixed-root paths, canonical export, and an incompatible strict local `formatVersion: 2` boundary.

## Related artifacts

- Parent / linked mission context: none
- Linked plan(s): `.ramblings/plans/2026-11-24-instance-declaration-cutover.md`
- Checklist(s): `.ramblings/checklists/2026-11-24-instance-declaration-cutover.yaml`
- Accepted Phase 1 brief: `.ramblings/briefs/2026-11-23-instance-declaration.md`
- Historical archive: `.ramblings/archive/2026-11-23-pre-redefinition-history/`

## Resume here

- Continue from: the planned frontend/backend refactor; afterward reassess deferred Phase 2 Tasks 13-14 in `.ramblings/plans/2026-11-24-instance-declaration-cutover.md` using the linked checklist as execution truth.
