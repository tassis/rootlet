# Linear Instance Preparation Brief

## Goal

Let Rootlet prepare a declared Minecraft Java environment during Start without introducing a general desired-state reconciliation platform.

## Context

- Users may place the Rootlet binary in an existing Server Pack and expect one Start action to make the server launchable.
- Some Server Packs contain complete loader artifacts, some contain an installer, and some require a custom setup script.
- New-server creation should eventually let users choose Minecraft, Fabric, NeoForge, or Forge versions instead of manually constructing Java argv.
- Pack authors should not be expected to hand-author loader argument-file paths or installer commands.
- The previous instance-manifest brief was superseded because its process-only purpose did not account for environment preparation.
- A general declarative desired-state architecture was considered and rejected as disproportionate to the linear setup problem.

## Assumptions

- Environment preparation is ordered and finite rather than a resource dependency graph.
- One Start action may prepare the environment and then launch the server.
- Preparation failures stop Start and leave the runtime offline with actionable diagnostics.
- Repeated Start operations must skip preparation that is already complete and still valid.
- Rootlet remains responsible for executing one concrete process after preparation succeeds.
- Pack authors normally use Rootlet UI, CLI, or future build-tool integration to generate a canonical manifest; hand-authoring remains possible but secondary.

## Scope

- Define three Minecraft Java setup modes: managed, hook, and external.
- Add a fixed preparation stage before concrete process resolution and launch.
- Let managed setup declare exact Minecraft and loader versions.
- Support a bundled installer or a Rootlet-acquired installer for managed setup.
- Let hook setup run one platform-specific, versioned preparation script.
- Persist a small local preparation ledger based on mode and input fingerprint.
- Verify expected launch artifacts after preparation.
- Report preparation progress as phases of the existing Start operation.
- Keep Readiness limited to declaration validity and supported configuration combinations.
- Keep direct JAR, argument-file, script, and executable launch contracts for externally prepared instances.

## Non-goals

- Building a generic desired-state or resource reconciliation engine.
- Building a dependency graph, general planner, or arbitrary sequence of setup steps.
- Supporting multiple pre-install and post-install hooks in the first version.
- Treating the whole instance directory as Rootlet-owned state.
- Automatically deleting unknown files or restoring the directory to an exact filesystem image.
- Solving Pack updates, backup, rollback, or arbitrary configuration merging in this feature.
- Making preparation happen during passive Readiness inspection.
- Automatically retrying failed installers or hooks without another explicit Start attempt.

## Constraints

- Readiness performs no downloads, installer execution, hook execution, or other mutation.
- Start holds the existing mutation and lifecycle gate for the entire preparation and launch operation.
- A configuration revision change invalidates an in-progress Start before launch.
- Commands use exact argv and never use shell command strings, interpolation, globbing, or pipes.
- Installer, hook, script, JAR, argument-file, executable, and working-directory paths remain contained within the instance root unless a managed Rootlet runtime is explicitly selected.
- Hook targets are relative, platform-specific instance files.
- A preparation ledger entry is written only after the step succeeds and required outputs verify.
- A matching ledger fingerprint does not override missing required artifacts; missing outputs require preparation or produce a failure.
- Managed setup persists exact versions. UI choices such as latest or recommended must resolve before saving or export.
- Rootlet must not overwrite worlds, user configuration, unknown mods, or other unrelated Pack content as part of preparation.
- Existing atomic local storage, revision guards, direct process execution, process ownership, stop snapshots, logs, and path-safety guarantees remain in force.

## Chosen Direction

### Setup modes

Minecraft Java configuration has exactly one setup mode.

#### Managed

Rootlet prepares a standard Minecraft environment from exact declared versions.

Illustrative shape:

```toml
[minecraft.setup]
mode = "managed"
minecraft_version = "1.21.1"
loader = "neoforge"
loader_version = "21.1.207"
```

The managed provider follows one fixed path:

1. Ensure a compatible Java runtime is available.
2. Resolve a bundled or provider-supplied installer or launcher artifact.
3. Download when necessary and verify available integrity metadata.
4. Run the loader-specific installation procedure.
5. Verify the expected JAR or argument files.
6. Produce the concrete process specification.

Rootlet owns generated loader launch fields in this mode. Users may configure supported overrides such as memory, extra JVM args, and server args, but may not simultaneously replace managed JAR, classpath, argument-file, or installer fields.

#### Hook

A Pack-provided script performs custom environment preparation.

Illustrative shape:

```toml
[minecraft.setup]
mode = "hook"
id = "pack-setup"
revision = 1
unix = "setup.sh"
windows = "setup.bat"
timeout_seconds = 600
required_outputs = ["libraries/example/launch.txt"]
```

The hook path is linear:

1. Select the current platform target.
2. Compare its input fingerprint with the local successful ledger entry.
3. Run it when pending.
4. Record success only after exit and output verification.
5. Resolve and verify the separately declared concrete process.

Complex custom preparation remains inside the single script. Rootlet does not model the script's internal steps.

#### External

The Pack or operator has already prepared the environment.

Illustrative shape:

```toml
[minecraft.setup]
mode = "external"
```

Rootlet performs no preparation and resolves the explicit JAR, argument-file, script, or executable process during Start.

### Readiness

Readiness answers whether Rootlet understands a valid declaration.

It validates:

- the selected setup mode;
- required and mutually exclusive fields;
- exact version syntax;
- supported managed loader combinations;
- safe hook targets and arguments;
- explicit process shape where required;
- Java, memory, argv, and stop-policy values.

It does not require the environment, installer output, hook output, Java runtime, JAR, or argument files to exist before Start.

### Start pipeline

Start follows a fixed sequence:

1. Load and validate the selected configuration revision.
2. Ensure Java needed by the selected setup path.
3. Run the managed, hook, or external preparation branch.
4. Resolve and verify the concrete process against the prepared host.
5. Handle required consent such as the Minecraft EULA.
6. Start the process and retain the existing successful-start stop snapshot.

Preparation is represented as phases of Start rather than as a separate user operation. The runtime may remain in its existing busy or starting state while exposing a specific phase such as preparing Java, installing NeoForge, running setup hook, resolving launch, or launching.

No server PID is reported until the server process exists.

### Failure and retry

- Any preparation, verification, consent, or resolution failure prevents launch.
- Runtime returns to offline and retains the failing stage, diagnostics, and logs.
- Rootlet does not automatically continue or skip a failed required step.
- The next explicit Start reevaluates the preparation fingerprint and retries from a safe boundary.
- Installer and hook implementations should be idempotent where possible, but Rootlet does not promise transactional rollback of arbitrary external scripts.

### Local preparation ledger

The ledger is execution metadata, not portable configuration. It records only what is needed to skip a completed linear step, such as:

- setup mode;
- managed Minecraft and loader fingerprint, or hook ID, revision, script digest, platform target, and argv digest;
- success status;
- completion time;
- verified required outputs.

Changing the relevant declaration, target content, platform input, or required outputs makes the step pending again.

### Authoring

Rootlet authoring surfaces present high-level choices and produce canonical configuration:

- Managed: Minecraft version, loader, loader version, installer source policy, Java requirement, memory, and supported overrides.
- Hook: platform scripts, revision, timeout, required outputs, and explicit final process.
- External: explicit final process only.

Existing Server Pack detection and empty-directory creation are future entry flows over these same three modes, not separate runtime models.

## Alternatives Considered

### General declarative desired-state reconciliation

Rejected. Resource graphs, ownership planners, drift repair, and generalized reconciliation add operational concepts that are not required for a fixed environment-setup sequence.

### Hook-only preparation

Rejected as the primary model. It handles arbitrary Packs but gives Rootlet poor visibility into standard loader installation, compatibility, progress, integrity, and generated launch parameters.

### Managed-only preparation

Rejected. Rootlet cannot model every custom Server Pack installer or preprocessing requirement, so one constrained hook escape hatch remains necessary.

### Separate Prepare action

Rejected for the normal workflow. Users should press Start once; preparation progress and failures remain visible within that operation.

### Environment preparation inside Readiness

Rejected. Readiness remains mutation-free and validates configuration only.

## Open Questions

- What final TOML nesting and names best distinguish Minecraft setup intent from the concrete process contract?
- Does the first managed release support Vanilla, Fabric, and NeoForge only, or include Forge immediately?
- Which official metadata, checksum, and installer sources are acceptable for each managed provider?
- Should the existing runtime status gain a distinct `preparing` value, or retain `starting` with a preparation phase?
- How does first-start EULA confirmation pause and resume the same Start operation?
- Does canonical export include generated concrete process fields for managed setup, or only the managed declaration?
- What is the exact first-run authority relationship between a discovered `instance.toml` and `.rootlet/instance.json`?
- Where should the preparation ledger live, and how is it invalidated when local state is deleted or imported again?

## Next Step

Write a mission that sequences the contract revision, linear Start pipeline, managed loader providers, constrained hook support, and authoring entry flows before producing implementation plans.
