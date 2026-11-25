# Instance Import and Local State Maintenance Plan

**Goal:** Replace the editable `rootlet.toml` runtime contract with one-shot `instance.toml` import, Rootlet-owned `.rootlet/instance.json`, canonical export, and UI flows for import, re-import, local editing, and recovery.
**Current Risk:** The current parser, launch resolver, manager, API, and UI all treat `rootlet.toml` as live editable state, so a partial cutover could start from stale TOML, lose launcher-local Java selection, overwrite source formatting, or leave Start enabled while local JSON is invalid.
**Approach:** Introduce a shared normalized instance model, build fixture-driven portable parsing/export around it, and add an independent atomic local configuration store. Move launch, stop, readiness, and API behavior to local JSON before replacing the frontend contract. Remove the legacy manifest path only after import, local-only setup, export, and configuration-error flows are covered end to end.
**Verification Strategy:** Use golden parser/export fixtures, atomic-store and import transition tests, manager lifecycle tests with real child processes, API contract tests, Svelte checks/builds, and browser scenarios that inspect both UI state and files on disk. Finish with `make test`, `go test ./...`, `git diff --check`, and a clean fixture-based browser run.

---

**Execution State:** `.ramblings/checklists/2026-11-23-instance-import-local-state.yaml`

## Delivery Boundaries

- `instance.toml` is the only portable manifest filename. There is no `rootlet.toml` migration or compatibility reader.
- `.rootlet/instance.json` is the only active editable configuration after import or local-only setup.
- Rootlet never watches or silently rewrites `instance.toml`; only explicit re-import and export touch that boundary.
- Portable Windows script and argument-file targets are parsed, normalized, stored, previewed, and exported. Windows script process execution and quoting semantics are outside this delivery; a Windows host reports a readiness blocker instead of guessing.
- Unix script execution accepts explicit common shebangs (`/bin/sh`, `/bin/bash`, `/usr/bin/env sh`, `/usr/bin/env bash`) and executes the resolved interpreter with argv, never `sh -c`.
- Rootlet application settings remain in `.rootlet/settings.json` and are not merged into instance configuration.
- Existing server properties, EULA, RCON, Java inventory, console, and log-session behavior remain intact.

## API Contract Chosen for This Plan

- `GET /api/v1/instance/configuration` always returns `200`. Its body is `{ state, exists, definition, local, revision, configurationPath, diagnostics }`, where state is `absent`, `valid`, or `error`. Absent returns false plus null definition/local/revision; malformed or unsupported local JSON returns `error`, true, null definition/local, its raw-content revision, and typed path/diagnostics so the UI remains recoverable without treating corrupt data as editable.
- `PUT /api/v1/instance/configuration` accepts `{ expectedExists, revision, definition, local }` and returns the same document shape. Creation requires `expectedExists: false` and `revision: null`; update requires `expectedExists: true` and the current 64-character revision. It validates the complete definition and permits only family-applicable local fields (`local.java.runtime` for Java, no Java local state for script/exec). “Local-only setup” means creating this whole local JSON document without a portable TOML source, not editing only its nested `local` member.
- `POST /api/v1/instance/import/preview` accepts `{ source: "root" }` or `{ source: "upload", content: "..." }` and always returns `200` with `valid`, optional normalized definition, diagnostics, warnings, source revision, current local revision, local-state preservation summary, and host readiness. `400` is reserved for malformed API requests.
- `POST /api/v1/instance/import/confirm` accepts the same source discriminator and uploaded content, plus `sourceRevision`, `expectedLocalExists`, nullable `localRevision`, and `confirmReplace`. It repeats parsing, verifies revisions, applies typed local-state preservation, and atomically writes local JSON while offline.
- `GET /api/v1/instance/export` returns canonical TOML, local configuration revision, destination existence, and destination content revision; the frontend creates the browser download from this payload.
- `POST /api/v1/instance/export` requires `{ localRevision, expectedDestinationExists, destinationRevision, confirmOverwrite: true }`; destination revision is null when absence was previewed. It atomically creates or replaces managed-root `instance.toml` without changing local authority. A created, deleted, recreated, emptied, or changed destination is a conflict even when local JSON is unchanged.
- Import upload content is capped by the existing request-size middleware. Paths always resolve from the managed root, never from a browser filename.

All configuration mutations are Manager-owned transactions. `Start`, local
configuration writes, import confirmation, and export overwrite acquire the same
instance mutation gate before reading runtime status or revisions. The lock order
is mutation gate, then `Manager.mu`; store operations never call back into Manager.
This prevents a check-offline/write race and keeps one store instance authoritative
inside the process.

## Task 1: Freeze the normalized contract and conformance fixtures

**Why:** Every later layer needs one type-safe definition and stable diagnostics; coding storage or UI against the current flat launch structs would preserve the wrong boundary.

**Risk:** High; ambiguous optional values, tagged-union rules, or diagnostic paths would leak incompatible shapes into local JSON and API responses.

**Files:**
- Read: `.ramblings/briefs/2026-11-23-instance-manifest.md`
- Read: `.ramblings/briefs/2026-11-23-minecraft-script-launch.md`
- Create: `internal/instance/model.go`
- Create: `internal/instance/model_test.go`
- Create: `internal/manifest/instance.go`
- Modify: `internal/manifest/manifest.go`
- Modify: `internal/manifest/manifest_test.go`
- Create: `internal/manifest/testdata/valid/`
- Create: `internal/manifest/testdata/invalid/`
- Create: `internal/manifest/testdata/export/`

**Steps:**
1. Define `Definition`, `Process`, `JavaProcess`, `ScriptProcess`, `ExecProcess`, `StopPolicy`, `LocalState`, and `Diagnostic` in `internal/instance`, using camelCase JSON tags and explicit pointer fields for optional normalized values.
2. Add the `instance.toml` parser beside the legacy `[service]`/`[launch]` API so the repository stays build-green until runtime cutover; use distinct exported names that cannot be confused with the legacy document.
3. Materialize only the brief's defaults: working directory `.`, empty process args, and empty Java JVM args.
4. Validate canonical portable paths, heap syntax/order, Java mode fields, script target presence, exec command form, and stop-method field combinations.
5. Convert undecoded TOML keys into ordered `unknown-field` warnings while keeping structural failures as the stable error taxonomy from the brief.
6. Add canonical export that omits schema-default values and serializes only `Definition` using portable snake_case names.
7. Add paired TOML/normalized-JSON fixtures and invalid diagnostic fixtures so field paths and codes are asserted without depending on localized messages.

**Verification:**
- Run: `go test ./internal/instance ./internal/manifest`
- Run: `go test ./internal/manifest -run 'Test.*(Path|Warning|Process|Stop|Export)'`
- Expect: valid fixtures normalize identically, invalid fixtures produce the expected code/path, unknown fields warn without blocking, and exported TOML re-imports to the same normalized definition.

**Completion Criteria:**
- The new portable parser/exporter and fixtures pass while legacy callers continue to compile unchanged.
- Every brief-defined process family and stop method has valid and invalid fixture coverage.

**Re-entry / Idempotence:**
- Run the fixture tests; passing round-trip tests mean the normalized contract is frozen for later tasks.

**Notes / Risks:** Diagnostic ordering must be deterministic so API and UI tests do not depend on map iteration.

## Task 2: Add atomic Rootlet local configuration storage

**Why:** Import and editing need durable local authority that cannot silently fall back to portable TOML when corrupt.

**Risk:** High; an unsafe write or permissive recovery path can destroy the only active configuration.

**Files:**
- Create: `internal/instanceconfig/store.go`
- Create: `internal/instanceconfig/store_test.go`
- Read: `internal/settings/settings.go`
- Read: `internal/minecraft/settings.go`

**Steps:**
1. Define local `Document` with `formatVersion`, complete normalized `definition`, and typed `local` state; set the first supported `formatVersion` to `1` independently of portable schema version.
2. Implement load, create/update, revision hashing, and atomic replacement at `.rootlet/instance.json` with `.rootlet` created as a real contained `0700` directory, new files created as `0600`, existing regular-file mode preserved, final-file and parent symlinks rejected, file and parent-directory sync errors returned, and stale-state rejection. Expected state is the pair `{ exists, revision }`, so absence is distinct from an existing empty file.
3. Decode with strict required local fields while allowing a controlled migration dispatcher for recognized older format versions; version `1` is the only recognized version in this delivery.
4. Return typed not-found, conflict, invalid-document, unsupported-version, and filesystem errors containing the exact configuration path.
5. Preserve malformed or unsupported files byte-for-byte; never reset, repair, or read `instance.toml` as fallback.

**Verification:**
- Run: `go test ./internal/instanceconfig`
- Run: `go test ./internal/instanceconfig -run 'Test.*(Atomic|Conflict|Permissions|Symlink|Malformed|Version)'`
- Expect: interrupted/invalid updates do not replace the prior document; missing-to-created, missing-to-empty, deletion, recreation, and stale-revision races fail safely; malformed local JSON remains unchanged.

**Completion Criteria:**
- A normalized document round-trips with explicit `null` optionals and materialized defaults.
- Configuration errors identify `.rootlet/instance.json` and preserve its bytes.

**Re-entry / Idempotence:**
- Inspect the store tests and rerun the targeted suite; no repository fixture or user file is modified.

**Notes / Risks:** Do not reuse `.rootlet/settings.json`; its lifecycle and schema are independent.

## Task 3: Implement preview, import, re-import, and export services

**Why:** One-shot import semantics, source revision checks, and typed local-state preservation must be centralized rather than duplicated in API handlers.

**Risk:** High; re-import can replace a working definition or incorrectly retain machine-local values across process-family changes.

**Files:**
- Create: `internal/instanceconfig/service.go`
- Create: `internal/instanceconfig/service_test.go`
- Modify: `internal/instanceconfig/store.go`
- Read: `internal/manifest/manifest.go`

**Steps:**
1. Implement preview from managed-root `instance.toml` bytes or uploaded content using the same parser.
2. Return the normalized definition, stable diagnostics, warnings, content hash, current local revision, and a typed preservation summary without writing files; host readiness is added by Manager after Task 4 introduces normalized resolvers.
3. On confirmation, re-read or re-submit source content, verify the previewed content hash and local revision, parse again, and write only when schema-valid.
4. Preserve `local.java.runtime` for Java-to-Java replacement, clear Java-local state for Java-to-script or Java-to-exec replacement, and initialize Java local state to `auto` for a new Java definition.
5. Commit schema-valid imports without starting a process; Manager attaches host readiness after the runtime cutover.
6. Serialize canonical export from local `definition` only. For overwrite, guard local `{ exists, revision }` and destination `{ exists, revision }`, reject source/destination symlinks, preserve an existing regular file's mode, create new files as `0600`, and sync the file plus managed-root directory.

**Verification:**
- Run: `go test ./internal/instanceconfig -run 'Test.*(Preview|Import|Reimport|Preserve|Export)'`
- Expect: invalid import creates nothing, invalid re-import leaves prior JSON untouched, Java local selection follows typed preservation rules, source and destination hash races fail, and export contains no local state.

**Completion Criteria:**
- Preview has no side effects.
- Confirm is repeat-safe under revision guards and never auto-starts.
- Canonical export round-trips to the same `definition`.

**Re-entry / Idempotence:**
- Rerun import tests against temporary roots; each scenario starts from a newly created directory.

**Notes / Risks:** A managed-root source changed between preview and confirm must return conflict, not silently import different bytes.

## Task 4: Move launch, readiness, and stop behavior to local JSON

**Why:** Local JSON is not authoritative until Start, readiness, settings edits, and lifecycle all stop consulting TOML.

**Risk:** High; lifecycle regressions can target the wrong executable, fail to stop a child, or expose Minecraft-only capabilities for unrelated kinds.

**Files:**
- Modify: `internal/minecraft/instance.go`
- Modify: `internal/minecraft/instance_test.go`
- Modify: `internal/minecraft/launch.go`
- Modify: `internal/minecraft/launch_test.go`
- Modify: `internal/minecraft/custom.go`
- Modify: `internal/minecraft/custom_test.go`
- Modify: `internal/minecraft/manager.go`
- Modify: `internal/minecraft/manager_test.go`
- Modify: `internal/minecraft/setup.go`
- Modify: `internal/minecraft/setup_test.go`
- Create: `internal/minecraft/script_unix.go`
- Create: `internal/minecraft/script_unix_test.go`
- Create: `internal/minecraft/script_other.go`
- Create: `internal/minecraft/process_unix.go`
- Create: `internal/minecraft/process_other.go`

**Steps:**
1. Replace `manifest.Document`, legacy `LaunchConfig`, and `CustomLaunchConfig` persistence inputs with `instance.Definition` plus `instance.LocalState` loaded through `instanceconfig.Store`.
2. Resolve Java JAR and argfile modes with exact argument order: portable JVM args, generated heap flags, JAR/argfile target, then process args; use local runtime selection and treat explicit below-minimum runtime as a warning.
3. Resolve exec commands through managed-root containment when path-bearing and through `exec.LookPath` when bare.
4. Resolve Unix scripts from the current-platform target, strip an optional UTF-8 BOM, accept LF or CRLF shebang lines, validate containment and exactly the supported shebang forms, then execute the interpreter and script as distinct argv values. `/usr/bin/env` accepts only one interpreter name and no `-S` or extra arguments. On unsupported hosts, return a readiness blocker without changing schema validity.
5. Replace `stopCommand` and fixed timeout with the normalized stop policy: Minecraft RCON may precede fallback; stdin writes the declared command; terminate requests graceful OS termination and schedules forced cleanup; kill forces immediate cleanup.
6. Use Unix process groups for best-effort script/process-tree termination and log failures or platform limitations instead of reporting unconditional success.
7. Add a Manager-owned mutation gate shared by `Start`, local updates, import confirm, and export overwrite. Hold it across offline-state check, revision check, and atomic replacement; add concurrent Start/mutation tests and document the mutation-gate-to-`Manager.mu` lock order.
8. Snapshot the complete stop policy, Minecraft capability, process-group identity, and timeout at successful Start. Stop uses only that snapshot and never reloads local JSON, so a later malformed file cannot strand an owned child. For configuration-error recovery, “owned” means `m.cmd != nil`; RCON-only observation does not establish ownership.
9. Make `Instance()` distinguish no configuration, import available, committed-but-blocked, valid-ready, and malformed-local-configuration states. Exact local config errors disable Start/config actions while Stop remains available for an owned runtime.
10. Discover script candidates deterministically: rank `run.sh`, `start.sh`, then `server.sh`; then other executable `.sh` files with supported shebangs in lexical order. Report `run.bat`, `start.bat`, and `server.bat` as portable Windows targets but never execute them in this delivery. Candidates require explicit confirmation.
11. Make Quick Setup create local JSON directly when neither file exists and return script candidates for explicit confirmation without executing them.

**Verification:**
- Run: `go test ./internal/minecraft`
- Run: `go test ./internal/minecraft -run 'Test.*(Local|Readiness|Launch|Script|Stop|ConfigurationError)'`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft`
- On Linux run: `GOOS=windows GOARCH=amd64 go test -c -o /tmp/opencode/rootlet-minecraft-instance.test.exe ./internal/minecraft`
- Expect: Start uses only local JSON, source TOML edits after import have no effect, exact argv and cwd are observable, stop policies transition correctly, and Windows compilation succeeds while script execution remains explicitly unsupported.

**Completion Criteria:**
- No manager or resolver loads `instance.toml` during normal Start, readiness, settings edit, or Stop.
- Minecraft capabilities are derived from `kind = "minecraft-java"`, not from Java process family alone.
- Existing log-session, RCON, server-properties, and EULA tests remain green.

**Re-entry / Idempotence:**
- Search for legacy `manifest.Load`, `rootlet.toml`, `LaunchConfig`, and `CustomLaunchConfig` call sites; only historical docs may remain.

**Notes / Risks:** Start must remain blocked on malformed local JSON even when a valid `instance.toml` is present.

## Task 5: Expose configuration, import, and export APIs

**Why:** The frontend needs explicit operations that preserve preview/confirm and local-authority boundaries.

**Risk:** Medium; incorrect status mapping or missing revision fields can turn safe conflicts into destructive writes.

**Files:**
- Modify: `internal/app/app.go`
- Modify: `internal/app/app_test.go`
- Read: `internal/app/app.go`

**Steps:**
1. Replace `/api/v1/instance/settings` request/response structs with the chosen `/api/v1/instance/configuration` contract, including the absent-document `200` response and exact create/update DTO semantics above.
2. Add import preview and confirm handlers for managed-root and uploaded content; require source/local revisions and explicit replacement confirmation when local JSON already exists.
3. Add canonical export preview and confirmed managed-root overwrite handlers.
4. Expand `/api/v1/instance` to report local configuration state, import availability, diagnostics, warnings, and actionable readiness without returning secrets.
5. Return invalid import previews and configuration reads as typed `200` responses, including the explicit local configuration-error shape. Map malformed request bodies and invalid confirm attempts to `400`; stale revisions, online mutation, and attempts to edit/replace malformed local JSON to `409`; filesystem failures to `500`.
6. Keep request size limits and same-origin protections active for uploaded TOML content.

**Verification:**
- Run: `go test ./internal/app`
- Run: `go test ./internal/app -run 'Test.*(Configuration|Import|Export|Instance)'`
- Expect: preview responses expose stable diagnostics even when invalid, confirm conflicts are `409`, malformed requests are `400`, and export never includes runtime IDs or local metadata.

**Completion Criteria:**
- An HTTP test of `GET /openapi.json` asserts that the new endpoints and schemas exist and `/api/v1/instance/settings` is absent.
- API tests cover initial import, re-import, upload, local-only creation, export overwrite cancellation/confirmation, and malformed local JSON.

**Re-entry / Idempotence:**
- Run the targeted API tests; each handler scenario uses a temporary manager root and deterministic revisions.

**Notes / Risks:** Preview may run while online because it is read-only; confirm, local update, and overwrite remain offline-only where they change active configuration.

## Task 6: Replace frontend API and shared state contracts

**Why:** UI components cannot safely migrate while TypeScript still models the legacy driver and flat launch union.

**Risk:** Medium; broad type changes affect layout actions, settings dirty state, readiness, and runtime controls.

**Files:**
- Modify: `web/src/lib/api/rootlet.ts`
- Modify: `web/src/lib/rootlet.ts`
- Modify: `web/src/routes/+layout.svelte`

**Steps:**
1. Add discriminated normalized process types, local state, diagnostics, import preview, preservation summary, and configuration document types matching the Go JSON contract.
2. Replace settings API functions with configuration get/save, import preview/confirm, export preview/overwrite, and browser-download helpers.
3. Replace `manifest`/`driver` setup actions with import, configuration, export, server, EULA, and RCON actions.
4. Update layout refresh and Start gating so only backend-reported committed/ready configuration can start; keep Stop tied to runtime ownership even during configuration error.
5. Route import/export/configuration actions to explicit dialogs or the Instance page without auto-saving or auto-starting.
6. Use the Svelte MCP documentation workflow before changing `+layout.svelte`, then run `svelte-autofixer` until it reports no issues.

**Verification:**
- Run: `npm run check` from `web/`
- Run: `npm run build` from `web/`
- Expect: no legacy settings types or routes remain, Svelte/TypeScript reports zero diagnostics, and the static SPA builds successfully.

**Completion Criteria:**
- `web/src` contains no `MinecraftLaunchSettings`, `CustomLaunchSettings`, `instanceSettings`, or `SetupAction = 'manifest'` references.
- Shared state represents configuration error separately from host readiness.

**Re-entry / Idempotence:**
- Search the removed type and route names before continuing to component work.

**Notes / Risks:** Use package aliases for every cross-directory frontend import; do not add upward `../` imports.

## Task 7: Build import/export dialogs and normalized Instance editing

**Why:** The user must be able to inspect portable data before committing it, edit only Rootlet's local JSON afterward, and understand destructive export overwrite.

**Risk:** High; a confusing flow could imply synchronization, hide warnings, or overwrite source content without informed confirmation.

**Files:**
- Create: `web/src/lib/components/InstanceManifestDialog.svelte`
- Modify: `web/src/lib/components/InstanceSettings.svelte`
- Modify: `web/src/lib/components/QuickSetupDialog.svelte`
- Modify: `web/src/routes/instance/+page.svelte`
- Modify: `web/src/routes/+layout.svelte`
- Modify: `web/src/app.css`

**Steps:**
1. Build one dialog with explicit Import, Re-import, and Export modes; keep preview read-only and show identity, family, target, stop policy, stable diagnostics, unknown-field warnings, readiness, and local-state preservation effects.
2. Support managed-root discovery and `.toml` file selection by reading text in the browser; disable confirm for errors, stale previews, or online runtime state.
3. Add export TOML preview, Blob download, and a separate destructive overwrite confirmation explaining loss of source comments, unknown fields, order, and formatting.
4. Rewrite Instance settings around normalized Java/script/exec families and stop policy. Keep Java runtime selection in local state, omit Java controls in script/exec modes, and show resolved interpreter/command plus exact argv.
5. Update Quick Setup so no-file setup creates local JSON directly, detected `instance.toml` opens Import, and discovered scripts require explicit candidate selection.
6. Present malformed local JSON as a recovery panel with exact path and diagnostics; disable Start and config-dependent actions while preserving Stop for an owned process.
7. Preserve dirty-navigation protection, offline editing lock, revision conflict reload, ellipsis/title tooltips, responsive behavior, and the existing visual language.
8. Use the Svelte MCP workflow before edits and run `svelte-autofixer` on every changed `.svelte` file until it reports no issues.

**Verification:**
- Run: `npm run check` from `web/`
- Run: `npm run build` from `web/`
- Manual: execute the Browser Acceptance Matrix below using temporary managed roots and inspect `.rootlet/instance.json` plus `instance.toml` after each action.
- Expect: preview has no disk side effect, confirm never starts, re-import preservation is visible, download excludes local state, overwrite requires a second confirmation, and mobile/desktop layouts remain usable.

**Completion Criteria:**
- Initial import, upload, invalid import, blocked committed import, local editing, Unix script mode, re-import, malformed JSON recovery, export download, export overwrite, and local-only Quick Setup are demonstrated in browser QA.
- Browser console has no uncaught errors and network responses match the API contract.

**Re-entry / Idempotence:**
- Use a fresh temporary root per browser scenario; the UI must derive its state from files and API responses rather than retained browser state.

**Notes / Risks:** Do not expose local runtime IDs in exported TOML or RCON secrets in import/export previews.

## Browser Acceptance Matrix

1. **Managed-root import:** start with valid `instance.toml` and no local JSON; preview changes no files, confirmation creates local JSON, readiness refreshes, and the process remains offline.
2. **Uploaded import:** select a TOML file outside the managed root; relative paths resolve against the managed root and confirmation re-submits the same content/hash.
3. **Invalid preview:** use unsupported schema, multiple process tables, and invalid paths; preview returns diagnostics, confirm is disabled, and local JSON is absent or byte-identical.
4. **Committed but blocked:** import a definition with a missing JAR/script/runtime; local JSON remains committed, Start is disabled, and readiness names the host blocker.
5. **Local editing:** edit and save offline, verify revision/readiness changes, then modify source TOML and confirm refresh/Start still use local JSON only.
6. **Unix script mode:** import a supported script, verify Java controls are absent and resolved interpreter/exact argv are visible; unsupported shebang stays committed but blocked.
7. **Re-import preservation:** Java-to-Java keeps selected runtime and warns on a new minimum mismatch; Java-to-script clears Java local state; online confirmation is rejected.
8. **Malformed local JSON:** corrupt the file, verify exact path/diagnostics and disabled Start/config actions; if an owned child already exists, Stop still uses its snapshot; deleting JSON returns to discovery.
9. **Export download:** download canonical TOML and confirm it contains only portable definition fields, no runtime IDs, secrets, `formatVersion`, or local state.
10. **Export overwrite race:** preview an existing destination, alter it on disk, and verify confirm conflicts; preview again, cancel without changes, then confirm an atomic overwrite with local JSON still authoritative.
11. **Local-only Quick Setup:** with neither file present, create local JSON without TOML; script candidates are ranked and require explicit selection, and no candidate is executed automatically.

For each scenario record the temporary root setup, API responses, browser result,
relevant file hashes/content, and browser console status in the checklist evidence.

## Task 8: Remove legacy behavior, update documentation, and close verification

**Why:** Leaving old terminology or loaders behind would make the source-of-truth rule ambiguous and create future accidental compatibility paths.

**Risk:** Medium; cleanup can remove a still-used helper or leave documentation describing obsolete behavior.

**Files:**
- Modify: `README.md`
- Delete or reduce: legacy-only code in `internal/manifest/manifest.go`, `internal/minecraft/launch.go`, `internal/minecraft/custom.go`, and their tests
- Verify: all files under `internal/`, `web/src/`, and `README.md`

**Steps:**
1. Remove remaining legacy rootlet manifest structs, routes, UI labels, helper names, and tests after all callers use normalized local configuration.
2. Update README examples and operational guidance for import, local authority, configuration-error recovery, re-import, export, Java local selection, and Unix script support.
3. Search production source and user documentation for `rootlet.toml`, flat `[service]`/`[launch]`, `java_runtime` in portable TOML, and `/api/v1/instance/settings`; retain references only in historical briefs that explicitly mark them superseded.
4. Run focused suites, full cross-stack checks, Windows compile-only checks, whitespace checks, and browser evidence from Task 7.
5. Record commands and observed results in the execution checklist before marking the plan complete.

**Verification:**
- Run: `go test ./internal/manifest ./internal/instance ./internal/instanceconfig ./internal/minecraft ./internal/app`
- Run: `go test ./...`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft ./internal/app`
- Run: `make test`
- Run: `GOOS=windows GOARCH=amd64 go test -c -o /tmp/opencode/rootlet-app.test.exe ./internal/app` (the app test binary compiles its full backend dependency graph)
- Run: `git diff --check`
- Expect: all automated checks pass, browser evidence covers every state transition, and source searches find no live legacy path.

**Completion Criteria:**
- `instance.toml` is import/export-only, `.rootlet/instance.json` is the sole runtime/edit source, and every observable state in the brief has automated or recorded browser evidence.
- Working tree contains only intended implementation and documentation changes, grouped for review by contract/storage, backend/API, frontend, and documentation boundaries.

**Re-entry / Idempotence:**
- Resume from `.ramblings/checklists/2026-11-23-instance-import-local-state.yaml`; rerun the active task's verification before trusting prior status.

**Notes / Risks:** Full Windows script execution remains outside this plan; the portable target survives round-trip and unsupported execution is explicit rather than inferred.

## Evidence Path Summary

- **Claim:** Rootlet imports a portable process contract once, runs and edits only validated local JSON, preserves compatible local state on explicit re-import, and exports portable TOML without local data.
- **Primary evidence:** Golden parser/export fixtures, byte-preservation store tests, import transition tests, manager child-process tests, HTTP contract tests, and disk-inspected browser scenarios.
- **Strongest failure probes:** Mutate source TOML after import, corrupt local JSON while source remains valid, race source/local revisions between preview and confirm, import a missing target, and switch Java to script during re-import.
- **Limitation:** Compile-only Windows evidence proves build integrity and explicit unsupported-state handling, not Windows script execution semantics.
