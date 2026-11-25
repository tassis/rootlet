# Instance Declaration Cutover Maintenance Plan

**Goal:** Replace the development-era instance manifest and local configuration with the accepted one-time declaration, setup, launch, API, and UI contract.
**Current Risk:** High. The shared model crosses parser, strict local JSON, runtime, API, and frontend boundaries; setup adds long-running commands, verified-byte execution, provider trust, and cross-platform behavior.
**Approach:** Make the initial Go cutover one buildable checkpoint that updates every direct consumer, then add preparation and provider adapters behind stable interfaces. Keep provider transport, each platform adapter, manager integration, API, and UI as separate reviewable tasks. Preserve atomic writes, revision guards, operation serialization, process ownership, static SPA output, and single-binary deployment.
**Verification Strategy:** Use golden schema/local-state fixtures, temporary-root lifecycle tests, adversarial file-replacement tests, fake HTTP/installers, race tests, Windows CI execution, frontend checks/build, and an operator-driven `agent-browser` matrix. Unit tests never require live services; a concrete opt-in provider smoke records either immutable evidence or network unavailability.
**Parent Mission:** Rootlet Product Foundation
**Parent Phase:** Phase 2 — Instance Declaration Cutover

---

**Execution State:** `.ramblings/checklists/2026-11-24-instance-declaration-cutover.yaml`

## Evidence path and threat boundary

The change is established only when a clean root is initialized once, incomplete setup is safely prepared by Start, and later manifest changes cannot replace local authority. `instance.toml` is an optional import source: detecting it is read-only, import requires an explicit operator action, and the guided flow can create local authority without writing TOML. Negative evidence must show that malformed/format-v1 local state blocks fallback, changed setup bytes do not execute, partial preparation is not marked complete, stale provider metadata cannot alter a retry, generated state never exports, and adoption identity cannot be edited in place.

The Instance root is operator-controlled, not a hostile multi-tenant sandbox. One Rootlet process per root is supported; in-process lifecycle/configuration races must be serialized, while a second independent Rootlet process for the same root is rejected or documented as unsupported. The stronger setup-code guarantee still applies: Hook and installer bytes are opened without a final symlink, verified, copied into a private Rootlet-owned staging file, and executed from that verified copy. Final process targets receive descriptor-backed/no-follow containment checks where the host supports them; bare `PATH` commands retain their explicitly weaker host-resolution contract.

## Task 1: Perform one buildable backend contract cutover

**Why:** Replacing shared fields piecemeal breaks every Go package. This task is deliberately one atomic backend checkpoint, with internal substeps but no intermediate release or compatibility reader.

**Risk:** High; it changes the model, parser, persistence, adoption, and all direct Go consumers together.

**Files:**
- Modify: `internal/instance/model.go`
- Modify: `internal/instance/model_test.go`
- Modify: `internal/manifest/instance.go`
- Modify: `internal/manifest/instance_test.go`
- Create: `internal/manifest/diagnostics.go`
- Create: `internal/manifest/path.go`
- Create: `internal/manifest/export.go`
- Replace: `internal/manifest/testdata/valid/`
- Replace: `internal/manifest/testdata/invalid/`
- Replace: `internal/manifest/testdata/export/`
- Modify: `internal/instanceconfig/store.go`
- Modify: `internal/instanceconfig/store_test.go`
- Modify: `internal/instanceconfig/service.go`
- Modify: `internal/instanceconfig/service_test.go`
- Create: `internal/instanceconfig/shape.go`
- Create: `internal/instanceconfig/fingerprint.go`
- Create: `internal/instanceconfig/adoption.go`
- Modify: `internal/minecraft/configuration.go`
- Create: `internal/minecraft/configuration_test.go`
- Modify: `internal/minecraft/instance.go`
- Modify: `internal/minecraft/process.go`
- Modify: `internal/minecraft/process_test.go`
- Modify: `internal/minecraft/manager.go`
- Modify: `internal/minecraft/manager_test.go`
- Modify: `internal/app/app.go`
- Modify: `internal/app/app_test.go`
- Modify when startup assertions change: `internal/cli/root_test.go`

**Steps:**
1. Replace the normalized Go model with the accepted identity, Minecraft, setup, process, stop, and local unions; remove version, portable working directory, and process-level args.
2. Replace portable parsing/export, fatal unknown-field handling, defaults, diagnostics, and fixtures. Canonical export reads local normalized authority only.
3. Set strict local `formatVersion: 2`; reject format 1 without migration/fallback; preserve existing atomic replacement, mode, fsync, symlink, revision, and lock guarantees in `store.go`, `file_unix.go`, and `file_windows.go`.
4. Use one local-authority read path from Configuration, Instance, and Start. Inspect root `instance.toml` separately and read-only while local authority is absent; only explicit root import or upload/guided bootstrap may create local authority. Its in-process lock order is `instanceMu → store lock → manifest lock`, and explicit import snapshots setup inputs through descriptor-backed reads before `saveLocked`.
5. Remove replacement/re-import/preservation behavior. Upload is bootstrap-only while local state is absent; permitted edits use revision guards and adoption-identity edits return reset-required.
6. Mechanically cut all Go consumers and tests to the new fields in this same task. External authored process launch remains functional; Hook/managed Start returns typed setup-incomplete/unsupported behavior until later tasks rather than using old semantics.
7. Instrument tests to prove detection does not write local state, explicit import is required, the manifest is not read after any local file exists, and concurrent initialization cannot mix manifest/setup-input revisions.

**Verification:**
- Run: `gofmt -w internal/instance internal/manifest internal/instanceconfig internal/minecraft internal/app internal/cli`
- Run: `go test ./...`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft ./internal/app`
- Expect: all Go packages compile at this checkpoint; accepted schema/local fixtures pass; format 1 and the old grammar fail explicitly; external process behavior remains testable.

**Completion Criteria:**
- The repository has one active Go model/parser/store contract, every direct consumer compiles against it, and no runtime path reads development-era fields.

**Re-entry / Idempotence:**
- Resume within this task until `go test ./...` passes; do not mark internal substeps complete independently.

## Task 2: Review the backend authority cutover

**Why:** Adoption ordering, strict shape, and persistence are too costly to defer to final review.

**Risk:** High; an authority or locking flaw can invalidate every later task.

**Files:**
- Review: files changed by Task 1
- Review: `.ramblings/briefs/2026-11-23-instance-declaration.md`

**Steps:**
1. Obtain read-only external review of schema coverage, lock order, descriptor lifetime, no-fallback behavior, edit invalidation, and canonical export authority.
2. Correct every blocking/high finding and rerun Task 1 verification.
3. Record findings and corrections in the checklist evidence.

**Verification:**
- Run: `go test ./...`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft ./internal/app`
- Expect: review reports no remaining blocking/high backend-authority issue.

**Completion Criteria:**
- Backend authority cutover has explicit review evidence and passing full Go/race checks.

**Re-entry / Idempotence:**
- Resume from unresolved review findings, not from a new design pass.

## Task 3: Add verified preparation and responsive lifecycle locking

**Why:** Start must execute Hook/bundled bytes exactly as adopted without making Runtime unresponsive or allowing concurrent mutations.

**Risk:** High; file replacement races, long-running setup, cancellation, and lock inversion can execute wrong bytes or deadlock the manager.

**Files:**
- Create: `internal/minecraft/preparation.go`
- Create: `internal/minecraft/hook.go`
- Create: `internal/minecraft/hook_test.go`
- Create: `internal/minecraft/verifiedexec_unix.go`
- Create: `internal/minecraft/verifiedexec_windows.go`
- Create: `internal/minecraft/verifiedexec_test.go`
- Modify: `internal/minecraft/manager.go`
- Modify: `internal/minecraft/manager_test.go`
- Modify: `internal/minecraft/instance.go`
- Modify: `internal/minecraft/setup.go`
- Modify: `internal/minecraft/setup_test.go`
- Modify: `internal/minecraft/script_unix.go`
- Modify: `internal/minecraft/script_unix_test.go`

**Steps:**
1. Open selected Hook/bundled input through no-follow descriptor traversal, verify regular-file identity/containment/digest on the open object, copy those bytes to a private 0700 Rootlet staging directory with a non-reused file, execute the copy, and remove it after exit.
2. Add adversarial tests that replace the source or swap a symlink after verification; only staged verified bytes may execute.
3. Hold `instanceMu` across adopt/prepare/resolve/spawn. Hold `mu` only to set/read `preparing` and to attach successful process ownership; never hash, perform HTTP, discover Java, or execute commands while holding `mu`.
4. Make Start context-cancellable during preparation. Launch setup commands in a Unix process group or Windows Job Object and terminate/reap the whole descendant tree on timeout/cancellation. Runtime remains readable; concurrent Start and configuration edits cannot enter; Stop during preparation returns typed operation-in-progress because no process is owned.
5. Commit Hook completion against the loaded local revision only after successful exit. Failure/cancellation leaves completion unchanged and retryable.
6. Support external mode without execution. For Hook, enforce exact argv/root cwd/timeout/host target and the accepted four shebangs, optional UTF-8 BOM, and LF/CRLF behavior.

**Verification:**
- Run: `go test ./internal/minecraft -run 'Test.*(Preparation|Verified|Hook|External|Digest|Replace|Symlink|Timeout|Cancel|Responsive|Concurrent)'`
- Run: `go test -race ./internal/minecraft ./internal/instanceconfig`
- Expect: blocked fake Hooks leave Runtime responsive; changed Pack bytes never execute; failed/cancelled setup retries; successful completion prevents rerun.

**Completion Criteria:**
- Hook/external lifecycle, verified-byte staging, manager state transitions, and revision-guarded completion match the accepted contract.

**Re-entry / Idempotence:**
- A successful Hook execution-count test remains at one across later Starts; incomplete tests identify the next failure mode.

## Task 4: Establish provider transport, cache, and trust policy

**Why:** Every managed adapter needs one reproducible resolution and integrity boundary before platform logic is added.

**Risk:** High; redirects, mutable metadata, weak sidecars, retries, and oversized bodies can subvert or destabilize setup.

**Files:**
- Create: `internal/minecraft/managed/contract.go`
- Create: `internal/minecraft/managed/http.go`
- Create: `internal/minecraft/managed/cache.go`
- Create: `internal/minecraft/managed/http_test.go`
- Create: `internal/minecraft/managed/cache_test.go`
- Create fixtures under: `internal/minecraft/managed/testdata/transport/`

**Steps:**
1. Allow HTTPS only and explicit hosts: Mojang piston metadata/data hosts, `meta.fabricmc.net`, `maven.fabricmc.net`, `maven.neoforged.net`, and `maven.minecraftforge.net`. Follow at most three redirects and reject a final or intermediate host outside the allowlist.
2. Use separate metadata and artifact clients: 15-second metadata timeout with 2 MiB body limit; 10-minute artifact timeout with 512 MiB limit; require 2xx status and expected media/body shape.
3. Resolve a provider artifact to stable `id`, final URL, and published SHA-1/SHA-256. Store that record revision-guardedly in local state before first execution.
4. Cache verified bytes under `.rootlet/cache/setup/<algorithm>-<digest>` with private permissions. Retry reuses the locked record/cache or downloads the same URL and verifies the same digest; changed metadata cannot replace it.
5. Document that same-origin sidecars detect corruption but are not an independent authenticity root. Provider installers' transitive network behavior is trusted provider behavior in v1; Rootlet verifies its own downloaded installer but does not claim to attest every installer-downloaded dependency.
6. Test host/redirect substitution, rollback/digest change, timeout, truncation, wrong status/type, size overflow, cache corruption, and concurrent resolution.

**Verification:**
- Run: `go test ./internal/minecraft/managed -run 'Test.*(HTTP|Redirect|Limit|Timeout|Integrity|Cache|Retry|Concurrent)'`
- Run: `go test -race ./internal/minecraft/managed`
- Expect: only allowlisted exact artifacts reach the verified cache and retries cannot drift.

**Completion Criteria:**
- Provider adapters can consume one locked, verified artifact abstraction without implementing independent HTTP or retry policy.

**Re-entry / Idempotence:**
- Repeated resolution with changed fixture metadata returns the locked record or a typed conflict, never a replacement artifact.

## Task 5: Implement the Vanilla adapter

**Why:** Vanilla provides the simplest managed path and validates the provider-neutral contract.

**Risk:** Medium; Mojang metadata varies across historical versions.

**Files:**
- Create: `internal/minecraft/managed/mojang.go`
- Create: `internal/minecraft/managed/mojang_test.go`
- Create fixtures under: `internal/minecraft/managed/testdata/mojang/`

**Steps:**
1. Resolve exact Minecraft version through Mojang version manifest/version JSON and require server URL/SHA-1.
2. Stage the verified server JAR in the local cache and return one contained generated jar launch target with no installer execution.
3. Consume published Java major metadata only when present; absence remains unknown local readiness, not an invented requirement.

**Verification:**
- Run: `go test ./internal/minecraft/managed -run 'Test.*Mojang|Test.*Vanilla'`
- Expect: representative old/current fixtures, missing server downloads, digest mismatch, and Java-metadata absence are deterministic.

**Completion Criteria:**
- Exact Vanilla declarations produce one verified jar launch or a typed provider failure.

**Re-entry / Idempotence:**
- Fixture identity and cached digest identify a completed resolution.

## Vertical-slice execution override: deploy and start Vanilla before other adapters

The operator-approved execution order is now: Vanilla adapter → Vanilla managed runtime/start → deployment/start API → deployment/start UI → truthful preparation planning/progress → real Vanilla smoke → Fabric/NeoForge/Forge. The later full API/frontend tasks remain responsible for final cross-platform contract closure.

### Task 5A: Integrate Vanilla managed preparation and launch

- Wire the Vanilla adapter into Start, commit its locked artifact/generated JAR/completion revision-guardedly, carry the locked Java requirement into readiness, and launch from the fixed Instance root without installer execution.
- Verify first preparation, cache reuse, cancellation/conflict, EULA/readiness, Start/Stop, and no repeated provider resolution.

### Task 5B: Expose the Vanilla deployment/start API slice

- Expose sanitized uninitialized, preparing, provider-failure, EULA-blocked, ready, starting, online, stopping, and offline states needed by the deployment workflow.
- Expose optional-manifest initialization as `empty`, `manifest-detected`, `local-error`, or `ready`; root import is explicit and guided/upload bootstrap creates only local JSON authority.
- Expose a dedicated Prepare operation that commits managed setup without checking EULA or creating a server process. Keep Start and Stop as separate lifecycle operations.
- Preserve the later Task 11 responsibility for complete API/OpenAPI closure.

### Task 5C: Build the Vanilla deployment/start UI slice

- Make `/console` the default route and replace the development-era launch path with a focused Vanilla deployment/start experience: read-only optional-manifest detection/import, explicit initialization consent before the game/launch-method wizard when no files exist, an uninitialized Instance empty state, preparation progress, explicit EULA consent, Start/Stop, retry, and actionable failures.
- Capture initial and maximum heap during guided initialization so the first local declaration already contains the operator's RAM policy.
- Keep Start exclusively in the global toolbar. Give Instance the same fixed title/status header structure as Settings, followed by a scrollable overview of identity and one combined launch/shutdown contract; each editable area opens a focused modal. Readiness owns EULA and preparation, with EULA presented before setup and incomplete setup opening a safe parameter preview before Prepare. During long downloads/installers the modal is non-dismissible and shows backend-derived operation/byte progress; opaque work remains at its current percentage rather than inventing elapsed-time progress.
- Treat a managed launch target that does not exist until preparation as pending rather than a configuration failure. Managed launch review shows a sanitized command shape and runtime/RAM/JVM/server arguments without exposing or editing Rootlet-owned generated targets.
- Follow the mandatory Svelte documentation/autofixer/check/build workflow. Preserve the later Task 12 responsibility for all-platform editing/export polish.

### Task 5C2: Expose truthful preparation planning and progress

**Why:** The preparation preview currently describes broad work but cannot report which conditional actions are needed, and its animated bar does not represent backend progress.

**Risk:** Medium-high; download/install instrumentation crosses manager locking, provider cache integrity, Java installation, API serialization, polling, and modal accessibility.

**Files:**
- Create: `internal/minecraft/preparation_progress.go`
- Create: `internal/minecraft/managed/progress.go`
- Create: `internal/java/progress.go`
- Modify: `internal/minecraft/manager.go`
- Modify: `internal/minecraft/preparation.go`
- Modify: `internal/minecraft/managed.go`
- Modify: `internal/minecraft/instance.go`
- Modify: `internal/minecraft/managed/mojang.go`
- Modify: `internal/minecraft/managed/cache.go`
- Modify: `internal/minecraft/managed/http.go`
- Modify: `internal/java/install.go`
- Modify: `internal/app/app_test.go`
- Modify: `internal/minecraft/managed_test.go`
- Modify: `internal/minecraft/managed/http_test.go`
- Modify: `internal/java/install_test.go`
- Modify: `web/src/lib/rootlet.ts`
- Modify: `web/src/routes/+layout.svelte`
- Modify: `web/src/lib/components/PreparationPreviewDialog.svelte`

**Steps:**
1. Add a sanitized backend preparation plan to the Instance snapshot. For managed Vanilla it must distinguish required work, conditional cache/download work, Java reuse versus exact-major installation, and the explicitly skipped modloader-installer operation.
2. Add a manager-owned preparation snapshot to Runtime with one active step, backend activity text, step states, byte counters where a trustworthy total exists, and a monotonic percentage based only on completed planned operations plus measured transfer bytes.
3. Instrument Mojang metadata resolution, server-cache checks, server artifact transfer/verification, Java inventory, Temurin transfer/extraction/validation/activation, generated launch, and durable commit. Opaque operations remain at their current percentage until they actually complete.
4. Keep the synchronous Prepare endpoint and existing operation serialization. Publish progress under the manager runtime lock so two-second Runtime polling stays responsive while `instanceMu` is held.
5. Render the backend plan before confirmation and the backend progress/current activity while running. Remove timer-driven progress animation while retaining accessible live text, determinate progressbar attributes, non-dismissible busy behavior, and reduced-motion-safe status affordances.

**Verification:**
- Run: `go test ./internal/minecraft/managed ./internal/java ./internal/minecraft ./internal/app`
- Run: `go test -race ./internal/minecraft/managed ./internal/java ./internal/minecraft ./internal/app`
- Run: `GOOS=windows GOARCH=amd64 go test -exec=true ./internal/minecraft ./internal/java ./internal/app`
- Run from `web/`: `npm run check && npm run build`
- Run: Svelte autofixer on `web/src/routes/+layout.svelte` and `web/src/lib/components/PreparationPreviewDialog.svelte` until it reports no actionable issue.
- Run: `make test`
- Run: `git diff --check`
- Manual fallback: use a delayed fake provider response to verify plan decisions, increasing backend percentage, current-operation text, terminal 100%, failure retention, and 390x844 containment with a clean browser console.

**Completion Criteria:**
- The preview explains which conditional operations will run or be skipped, including Java and the Vanilla modloader-installer decision, and preparation displays only backend-derived percentage/activity with 100% reserved for durable completion.

**Re-entry / Idempotence:**
- Runtime snapshots and focused tests distinguish an incomplete implementation from a complete one; reruns replace the prior terminal operation snapshot when the next serialized preparation begins.

### Task 5C3: Keep preparation completion visible and stack Instance identity

- Keep the preparation modal open after a successful operation, retain the terminal 100% backend snapshot, and replace the action footer with an explicit Done control so the operator chooses when to close it.
- Stack the Instance identity heading and summary table as separate full-width rows instead of splitting the card into two columns.
- Remove the duplicate Refresh Java action from the Launch & Shutdown overview; keep Java refresh in the Review modal where runtime selection is edited.
- Route successful detected `instance.toml` import into the same post-initialization guidance used by guided creation, choosing EULA/RCON/preparation only when applicable to the imported Instance.
- Verify with Svelte autofixer, frontend check/build, `make test`, and desktop/mobile browser evidence with no horizontal overflow.

### Task 5D: Prove the real Vanilla vertical slice

- Run the single-binary/static-SPA deployment locally against a disposable Instance, perform an opt-in real Mojang provider smoke when network is available, and use browser automation for desktop/mobile deployment and Start/Stop evidence.
- Record network-unavailable disposition rather than substituting live calls into unit tests.

### Task 5E: Make incomplete setup re-enterable and simplify Instance editing

- When required readiness is not READY, expose an accessible restart-wizard icon beside the readiness status and reopen the guided flow at its first step with current values loaded.
- Permit setup identity fields such as Minecraft version, platform, and platform version to change while managed/Hook setup remains incomplete. Rebuild Rootlet-owned pending setup state on such a change, but retain the destructive-reset guard after setup completion.
- Let the guided flow select Vanilla, Fabric, NeoForge, or Forge and collect the required platform version for existing-JAR launches. Keep unsupported managed adapters visibly unavailable until their provider tasks land rather than persisting an impossible managed setup.
- Replace JSON-array argument textareas with a shell-like command-line input that tokenizes whitespace, quotes, and escapes into exact argv without invoking a shell.
- Reduce the Identity editor to the editable name field, and rename the generic launch card/dialog to Execution with Edit actions.
- When Start has to prepare an incomplete Instance, navigate to Console immediately and render the backend-owned preparation action and percentage there so the operator can see why launch is taking time.
- Verify pre-completion mutation/reset and post-completion rejection in Go tests; run Svelte autofixer, frontend check/build, `make test`, and desktop/mobile browser evidence for wizard re-entry, argument round-tripping, and compact editor labels.

### Task 5F: Refresh setup discovery, version selection, and preparation visibility

- Refresh the Instance snapshot before restarting the setup wizard and inspect the optional root `instance.toml` even when local authority already exists. Show a newly detected file before guided setup without adding a re-import/replacement path for initialized Instances.
- Expose an official Mojang release catalog through the backend provider transport, cache successful results in memory with bounded freshness, and retain a stale successful catalog if a later refresh fails.
- Replace the free-text Minecraft version field with a release dropdown. Preserve an existing configured version even when it is not in the current catalog, use Mojang's declared latest release for new setup, and surface catalog loading/failure without making existing setup uneditable.
- Move backend-derived preparation progress to the top of the modal scroll body and keep it sticky while the plan scrolls, preserving non-dismissible busy behavior, terminal 100%/Done, accessibility, and reduced-motion handling.
- Verify manifest detection with and without local authority, catalog parsing/cache/API failure behavior, Svelte autofixer, frontend check/build, `make test`, and desktop/mobile browser evidence for restart detection, version selection, and sticky progress.

### Task 5G: Simplify existing-JAR declaration fields

- Remove the steady successful Mojang catalog helper copy so the two-column details grid remains aligned; keep only loading, stale, and failure feedback when actionable.
- In existing-JAR mode, keep Platform as persisted classification but remove Minecraft version and platform-version inputs. Keep JAR path, RAM, Java compatibility/runtime controls, and exact argv behavior.
- Extend strict portable/local validation and canonical export so external Minecraft Java declarations may contain platform-only metadata, while managed setup still requires exact Minecraft and provider versions.
- Preserve complete version metadata when editing existing declarations that already have it, but new existing-JAR declarations must not invent hidden version values.
- Verify parser/export/local-state compatibility, managed validation invariants, frontend tests/check/build, Svelte autofixer, `make test`, and desktop/mobile browser alignment.

## Task 6: Implement the Fabric adapter

**Why:** Fabric needs deterministic loader and installer resolution without leaking installer-version churn into portable TOML.

**Risk:** High; the metadata API and generated server output have different integrity properties.

**Files:**
- Create: `internal/minecraft/managed/fabric.go`
- Create: `internal/minecraft/managed/fabric_test.go`
- Create fixtures under: `internal/minecraft/managed/testdata/fabric/`

**Steps:**
1. Validate exact Minecraft/loader compatibility through the Fabric Metadata API.
2. At first resolution select the highest stable installer version returned by the official installer catalog, lock its Maven coordinate/URL/published digest in `providerArtifact`, and reuse it on retry.
3. Invoke the verified installer noninteractively with exact versions and discover/validate the generated server launch JAR rather than assuming a permanent filename.
4. Verify Mojang base-server downloads through Mojang metadata. Use generated-output digest/identity only as attempt-local discovery evidence; do not add it to strict local JSON or turn it into a later launch integrity lock.
5. Store a provenance record beside fixtures with the real installer version, exact invocation, capture date, and sanitized generated tree used to validate discovery behavior.

**Verification:**
- Run: `go test ./internal/minecraft/managed -run 'Test.*Fabric'`
- Expect: compatibility, stable-installer selection, metadata drift, fake installer output, missing/conflicting output, and retry fixtures pass.

**Completion Criteria:**
- Exact Fabric declarations deterministically lock installer identity and produce one contained launch target.

**Re-entry / Idempotence:**
- The persisted installer coordinate/digest, not a newly returned catalog order, controls retry.

## Task 7: Implement the NeoForge adapter

**Why:** NeoForge uses exact Maven installer coordinates and generated launch scripts/argfiles.

**Risk:** High; generated paths must be discovered rather than constructed from versions.

**Files:**
- Create: `internal/minecraft/managed/neoforge.go`
- Create: `internal/minecraft/managed/neoforge_test.go`
- Create fixtures under: `internal/minecraft/managed/testdata/neoforge/`

**Steps:**
1. Resolve the exact declared NeoForge coordinate from official Maven metadata and require a published SHA-256 or SHA-1 sidecar.
2. Run the verified installer with `--installServer` and discover Unix/Windows argfile targets from generated scripts/files.
3. Validate that discovered targets are contained, structurally consistent with the exact declaration, and not unrelated stale output.
4. Store a provenance record beside fixtures with the real installer coordinate, exact invocation, capture date, and sanitized generated tree used to validate discovery behavior.

**Verification:**
- Run: `go test ./internal/minecraft/managed -run 'Test.*NeoForge'`
- Expect: exact coordinate, digest, script/argfile discovery, stale output, escaped output, and partial install fixtures pass.

**Completion Criteria:**
- NeoForge returns one valid platform argfile contract or a typed preparation failure.

**Re-entry / Idempotence:**
- The locked Maven coordinate/digest and validated output fingerprint identify completion.

## Task 8: Implement the Forge adapter

**Why:** Forge has similar installer output but a distinct coordinate and integrity source.

**Risk:** High; exact artifact discovery must avoid HTML/latest scraping and weak implicit assumptions.

**Files:**
- Create: `internal/minecraft/managed/forge.go`
- Create: `internal/minecraft/managed/forge_test.go`
- Create fixtures under: `internal/minecraft/managed/testdata/forge/`

**Steps:**
1. Construct the exact official Maven coordinate from declared Minecraft and Forge versions and require its published SHA-1 sidecar; do not scrape latest/recommended pages.
2. Run the verified installer with `--installServer`, then discover and validate generated scripts/argfiles.
3. Reject missing, conflicting, escaped, or stale-unrelated output and preserve retry safety after partial installation.
4. Store a provenance record beside fixtures with the real installer coordinate, exact invocation, capture date, and sanitized generated tree used to validate discovery behavior.

**Verification:**
- Run: `go test ./internal/minecraft/managed -run 'Test.*Forge'`
- Expect: coordinate, digest, discovery, stale/partial output, and retry fixtures pass without live network.

**Completion Criteria:**
- Exact Forge declarations produce one contained argfile contract or a typed failure.

**Re-entry / Idempotence:**
- The locked coordinate/digest and output validation identify completion.

## Task 9: Integrate managed preparation, process resolution, and stop ownership

**Why:** Provider adapters become product behavior only when Start commits generated launch safely and launches from the fixed root.

**Risk:** High; stale output, local revision conflicts, cross-platform target choice, and stop escalation meet here.

**Files:**
- Create: `internal/minecraft/managed.go`
- Create: `internal/minecraft/managed_test.go`
- Modify: `internal/minecraft/process.go`
- Modify: `internal/minecraft/process_test.go`
- Modify: `internal/minecraft/script_windows.go`
- Modify: `internal/minecraft/process_unix.go`
- Modify: `internal/minecraft/process_windows.go`
- Modify: `internal/minecraft/launch.go`
- Modify: `internal/minecraft/instance.go`
- Modify: `internal/minecraft/manager.go`
- Modify: `internal/minecraft/manager_test.go`
- Modify: `internal/minecraft/rcon_test.go`

**Steps:**
1. Persist provider artifact lock before installer execution; after success commit generated launch/completion against the same local revision lineage.
2. Snapshot candidate outputs before installer execution. Accept new/changed output, or unchanged output only when adapter-specific content proves it matches the exact locked declaration; reject unrelated stale/no-op results. Candidate identities and digests are attempt-local evidence only and are not persisted in `instance.json`.
3. Resolve managed Java from local generated launch and Hook/external targets from definition; fixed Instance root is the only cwd.
4. Preserve exact JVM/heap/target/application argv ordering, family-owned script/exec args, controlled Unix shebang invocation, Windows script unsupported capability, and bare exec `PATH` behavior.
5. Apply the fixed 30-minute managed-installer timeout and Start cancellation through process-group/Job-Object termination; reap descendants and leave setup retryable.
6. Distinguish adoption/setup/provider/final-target readiness. Compute stop policy before spawn and attach it only with successful process ownership; stdin/terminate timeout escalates once to kill.

**Verification:**
- Run: `go test ./internal/minecraft/managed ./internal/minecraft -run 'Test.*(Managed|Resolve|Readiness|Launch|Script|Stop|Ownership|Stale|Partial|Timeout|Cancel|Descendant)'`
- Run: `go test -race ./internal/minecraft/managed ./internal/minecraft ./internal/instanceconfig`
- Expect: every platform and setup mode reaches the expected staged state; failed spawn has no ownership/snapshot; retry cannot change locked provider identity.

**Completion Criteria:**
- Start implements managed/Hook/external preparation and all final process families without development-era runtime semantics.

**Re-entry / Idempotence:**
- Resume from the failing setup/platform matrix row; completed preparation does not redownload or rerun.

## Task 10: Review managed trust and lifecycle integration

**Why:** Provider and installer behavior is the highest-cost new security and reliability boundary.

**Risk:** High.

**Files:**
- Review: `internal/minecraft/managed/`
- Review: Task 3 and Task 9 manager/storage changes

**Steps:**
1. Obtain read-only external review of allowlists, redirect policy, artifact locking, cache verification, staged execution, stale output rejection, manager responsiveness, and commit atomicity.
2. Correct blocking/high findings and rerun managed/race/full Go tests.
3. Record review evidence and any explicit provider trust limitations in the checklist.

**Verification:**
- Run: `go test ./...`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft/managed ./internal/minecraft ./internal/app`
- Expect: no remaining blocking/high trust or lifecycle issue.

**Completion Criteria:**
- Provider trust and preparation integration have explicit review approval.

**Re-entry / Idempotence:**
- Resume from unresolved review findings.

## Task 11: Finalize API contracts and error bodies

**Why:** API clients need typed authority/setup state and sanitized failures without initialized-instance re-import.

**Risk:** Medium-high; OpenAPI and frontend depend on exact union/nullability behavior.

**Files:**
- Modify: `internal/app/app.go`
- Modify: `internal/app/app_test.go`
- Modify: `internal/minecraft/configuration.go`
- Modify: `internal/minecraft/instance.go`

**Steps:**
1. Expose read-only optional-manifest detection, explicit root import, uninitialized-only upload/guided bootstrap, revision-guarded allowed edits, setup status, staged readiness, and local-definition export.
2. Remove replacement confirmation, preservation, and Re-import API contracts.
3. Map static validation, stale/reset-required, operation-in-progress, unsupported capability, provider, and internal failures to stable status/error bodies.
4. Assert responses never expose Java executable paths, provider cache paths, private staging names, or unsanitized filesystem/internal errors.
5. Assert OpenAPI positive union shapes and negative removed fields/routes.

**Verification:**
- Run: `go test ./internal/app -run 'Test.*(Instance|Configuration|Adoption|Bootstrap|Start|Export|Error|Sanitize|OpenAPI)'`
- Run: `go test -race ./internal/app`
- Expect: absent/adopted/malformed/format-v1/preparing/unsupported/ready/conflict cases have exact status and body assertions.

**Completion Criteria:**
- API and OpenAPI match the accepted lifecycle and leak no host-private execution details.

**Re-entry / Idempotence:**
- OpenAPI negative assertions and table-driven error-body tests identify remaining cases.

## Task 12: Update frontend contracts and Instance flows

**Why:** The UI must support explicit initialization/preparation and only allowed edits while preserving the existing design baseline.

**Risk:** Medium-high; stale unions or action routing can expose destructive behavior or disable valid Start.

**Files:**
- Modify: `web/src/lib/rootlet.ts`
- Modify: `web/src/lib/api/rootlet.ts`
- Modify: `web/src/lib/components/InstanceConfiguration.svelte`
- Modify: `web/src/lib/components/InstanceManifestDialog.svelte`
- Create: `web/src/lib/components/InstanceOnboarding.svelte`
- Create: `web/src/lib/components/InstanceSetupConfiguration.svelte`
- Create: `web/src/lib/components/InstanceProcessConfiguration.svelte`
- Modify: `web/src/routes/instance/+page.svelte`
- Modify: `web/src/routes/+layout.svelte`
- Modify: `web/src/routes/+page.ts`

**Steps:**
1. Replace TypeScript contracts with API setup/process/local unions and exact nullability.
2. Default `/` to `/console`; when uninitialized, ask whether to initialize before opening the game/launch-method wizard, allow dismissal while keeping an Initialize readiness action, and show a Console-style empty state on the Instance page. Preserve read-only detected-manifest confirmation, an explicit detected-root import action after dismissal, and remove Re-import from initialized flows.
3. After guided Minecraft initialization, open a separate EULA confirmation dialog. Keep consent unchecked by default and never write acceptance until the operator explicitly checks and confirms it.
4. Capture initial/maximum heap in guided setup and show managed metadata/setup status, Hook digest/completion, generated-target summary without editable local paths, staged readiness, and typed preparation errors in the readiness flow.
5. Keep the only Start/Stop affordance in the global toolbar. Route Prepare through readiness and use section-specific Instance modal editors, with launch and stop policy edited together.
6. Before Prepare, open a modal that previews game/platform/version/setup mode and sanitized launch/RAM/argument parameters. Keep it open with an indeterminate progress bar while synchronous preparation may download or run an installer.
7. For managed launch, let Rootlet own target/environment resolution while the editor reviews a sanitized command shape and exposes only supported runtime, heap, JVM argument, and server argument controls.
8. Restrict fields to the local editing boundary and surface reset-required conflicts without implicit reset.
9. Enable Start for valid adopted-but-incomplete setup; represent its generated launch as pending rather than blocked, keep Stop tied to owned process state, and show preparing without freezing status polling.
10. Preserve the existing layout, scroll fix, single Save action, package aliases, static SPA build, and embedded assets.

**Verification:**
- Before Svelte edits: use Svelte MCP `list-sections`, then fetch every relevant Svelte 5/SvelteKit section.
- Run `svelte-autofixer` on every changed `.svelte` file until no issue or suggestion remains.
- Run from `web/`: `npm run check`
- Run from `web/`: `npm run build`
- Operator-driven browser evidence with `agent-browser`: disposable roots cover `/` → `/console`, initialization consent/decline/recovery, the uninitialized Instance empty state, guided bootstrap without TOML, unchecked/explicit EULA confirmation, read-only manifest detection, dismiss/reopen/explicit root import, invalid manifest, format-v1 no-fallback error, preparing status polling, Hook digest mismatch, managed failure/retry, immutable setup, allowed edit/save, export, no Re-import, and desktop/mobile scrolling. Record commands/outcomes in checklist evidence; this is acceptance evidence, not a checked-in automated regression suite.

**Completion Criteria:**
- TypeScript/Svelte checks pass and the complete browser matrix has recorded evidence with a clean console.

**Re-entry / Idempotence:**
- Resume from the first missing browser matrix row after rerunning `npm run check`.

## Task 13: Add Windows execution evidence and close the cutover

**Why:** Compile-only checks cannot establish Windows storage and unsupported-capability behavior required by Phase 2.

**Risk:** Medium-high; filesystem replacement and process behavior differ materially on Windows.

**Files:**
- Create: `.github/workflows/test.yml`
- Modify: `README.md`
- Verify: `web/embed.go`
- Modify or delete obsolete tests/fixtures under: `internal/manifest/`, `internal/instanceconfig/`, `internal/minecraft/`, `internal/app/`

**Steps:**
1. Add Ubuntu and Windows CI jobs that run Go tests; Windows must execute instanceconfig, managed, minecraft, and app suites rather than only compile them. Keep frontend check/build on Ubuntu.
2. Remove obsolete working-directory, process-level args, warning-only unknown field, format-v1, replacement import, preservation, and Re-import code/tests.
3. Update README for deployment, optional manifest detection and explicit import, direct guided initialization, setup-before-Start, local authority, editing, export, reset, provider trust boundary, and recovery.
4. Add opt-in provider smoke `ROOTLET_LIVE_PROVIDER_TESTS=1 go test ./internal/minecraft/managed -run 'TestLiveProviderMetadata|TestLiveManagedInstall' -count=1 -v`. Metadata cases record provider/version/digest; managed-install cases use disposable roots to exercise real invocation and output discovery for Fabric, NeoForge, and Forge. Record results or explicit network/resource-unavailable disposition; checked-in provenance fixtures remain required.
5. Run source searches, full tests, browser evidence review, and embedding/build checks without modifying generated output by hand.

**Verification:**
- Run: `go test ./...`
- Run: `go test -race ./internal/instanceconfig ./internal/minecraft/managed ./internal/minecraft ./internal/app`
- Run: `make test`
- Run: `git diff --check`
- Require: a completed Windows CI run for the relevant commit, or keep Phase 2 incomplete and record the unavailable external CI blocker.
- Expect: no active development-era symbol/route/label remains; static frontend embeds; provider smoke disposition and browser matrix are recorded.

**Completion Criteria:**
- Full local verification passes, Windows tests executed in CI, browser/provider evidence is recorded, README matches behavior, and obsolete active behavior is absent.

**Re-entry / Idempotence:**
- Resume from the first missing checklist evidence item, not from already passing suites.

## Task 14: Final security and mission review

**Why:** Phase 2 should close only after evidence is checked against the accepted contract, not merely after tests are green.

**Risk:** High if skipped.

**Files:**
- Review: `.ramblings/briefs/2026-11-23-instance-declaration.md`
- Review: `.ramblings/missions/2026-11-23-rootlet-product-foundation.md`
- Review: this plan and its checklist
- Review: final implementation diff

**Steps:**
1. Obtain final read-only external review of contract coverage, setup-code execution, provider trust, locking, sanitization, Windows/browser evidence, and obsolete-path removal.
2. Correct all blocking/high findings and rerun affected focused checks plus `make test`.
3. Audit checklist evidence. Mark complete only with concrete command/review/browser/CI results; otherwise record the blocker and keep Phase 2 in progress.
4. Synchronize mission Phase 2 status only after the checklist reaches `completed`.

**Verification:**
- Run: `make test`
- Run: `git diff --check`
- Expect: final review has no blocking/high issue and every checklist evidence gate is satisfied.

**Completion Criteria:**
- Checklist is complete with auditable evidence and the mission exit condition is met.

**Re-entry / Idempotence:**
- Resume from unresolved final findings or missing evidence.

## Implementation recommendation

Execute in task order and do not release or treat intermediate provider tasks as a complete Phase 2. Task 1 is intentionally broad because the current shared model cannot be replaced while leaving direct consumers buildable. Tasks 2, 10, and 14 are mandatory review gates. Do not add a dual-reader migration layer, do not run uncontrolled live HTTP in unit tests, and do not claim cross-platform completion from compilation alone.
