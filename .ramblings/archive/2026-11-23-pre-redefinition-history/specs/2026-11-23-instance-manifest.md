# Instance Manifest Brief

> **Status: Superseded (2026-11-23).** Do not use this brief as current design guidance. It defines `instance.toml` primarily as a portable process contract and assumes host launch resolution is part of readiness. The active direction instead treats configuration as declarative desired state: readiness validates the declaration, while Start reconciles managed or externally prepared environments before resolving and launching the process. A replacement brief has not yet been written.

## Goal

Define a small, product-neutral `instance.toml` import schema that describes one managed server process and can be consumed by multiple launcher implementations.

## Context

- One Rootlet or compatible launcher instance manages one server rooted in one directory.
- Rootlet is unreleased, so the first public schema can be a clean break without legacy filename or field compatibility.
- The current `rootlet.toml` combines identity, driver selection, launch construction, and stop behavior in a flat driver-specific shape.
- Script launch support would add more unrelated fields to that flat shape.
- This brief supersedes the filename and schema-shape decisions in `2026-11-22-rootlet-manifest-launch-drivers.md`; that brief remains historical context for driver and UI architecture.

## Assumptions

- Rootlet is the first implementation and reference consumer, not a product encoded into the format.
- One manifest describes one active process contract, not multiple profiles or dependent services.
- Launchers may support only a subset of process families, but must reject process behavior they cannot execute safely.
- Domain-specific integrations are optional enhancements and do not gate process launch.
- Launcher-local runtime selections, secrets, and host policy remain outside the portable manifest.
- The manifest and referenced scripts or executables are trusted instance content, not a sandbox boundary.
- Rootlet imports the portable manifest once into launcher-owned local state; the manifest is not a continuously merged runtime configuration.

## Scope

- Use `instance.toml` as the only manifest filename.
- Keep optional identity and domain metadata at the top level.
- Describe process construction under `[process]` and its matching tagged-union subtable.
- Describe graceful shutdown under `[process.stop]`.
- Support Java, script, and direct executable process families.
- Support Java JAR and platform argument-file modes.
- Keep only portable Java requirements in the manifest.
- Define diagnostic parsing, safe defaults, portable path syntax, a normalized import model, and conformance fixtures.
- Define canonical export from Rootlet's local normalized definition without including launcher-local state.

## Non-goals

- Supporting or migrating `rootlet.toml`.
- Renaming the Rootlet product or executable.
- Defining multi-service dependencies, profiles, or orchestration.
- Persisting Rootlet runtime inventory IDs, absolute Java paths, or secrets.
- Standardizing process environment construction or environment overrides in schema v1.
- Providing implementation-specific extension namespaces in schema v1.
- Allowing arbitrary shell command strings.
- Requiring every launcher to provide domain integrations for every `kind`.
- Automatically editing, synchronizing, or rewriting `instance.toml` without an explicit import or export action.

## Constraints

- `schema_version` is required and unsupported versions are rejected.
- Manifest paths use UTF-8 and `/` separators on every platform.
- Leading slashes, drive letters, UNC paths, backslashes, and `.` or `..` segments are invalid; `working_directory = "."` is the sole dot-segment exception.
- Paths must already be canonical: repeated separators, trailing separators, empty segments, and other forms requiring normalization are rejected rather than rewritten.
- Paths resolve from the instance root and must remain contained after symlink resolution.
- JAR, script, argument-file, and executable paths always resolve from the instance root. `working_directory` changes only the child process cwd and never rebases manifest paths.
- Argument arrays are exact argv with no splitting, interpolation, globbing, or shell expansion.
- Inactive tagged-union tables and wrong-mode fields are invalid.
- Unknown fields produce visible import warnings and are ignored in the normalized process contract.
- Unsupported schema versions, unknown Java modes, unknown stop methods, missing or multiple recognized construction subtables, inactive known tables, and invalid required values remain errors.
- Shared diagnostics standardize a stable machine-readable code and manifest field path; human-readable and localized messages remain launcher-owned.
- Unknown `kind` values remain launchable when the process contract is understood.
- Validation has two phases: schema validity covers document structure and values; host readiness covers platform target availability, file resolution, Java compatibility, PATH lookup, and other machine state.

## Chosen Direction

Use this overall shape:

```toml
schema_version = 1

name = "Example Server"
version = "1.0.0"
kind = "minecraft-java"

[process]
working_directory = "."
args = ["nogui"]

[process.java]
mode = "jar"
minimum_version = 21
initial_heap = "2G"
maximum_heap = "6G"
jvm_args = []
jar = "server.jar"

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

### Top-level metadata

- `schema_version` is a required integer and v1 accepts only `1`.
- `name` is an optional non-empty display string.
- `version` is an optional opaque non-empty release string; it is not required to be SemVer.
- `kind` is an optional lowercase kebab-case domain hint such as `minecraft-java` or `factorio`.
- Unknown `kind` values do not block launch. A launcher that recognizes the value may provide additional domain-specific capabilities.

### Common process fields

```toml
[process]
working_directory = "."
args = ["nogui"]
```

- `working_directory` defaults to `"."`.
- `args` defaults to an empty array and contains exact application argv values.
- Process family is inferred from exactly one required construction subtable: `[process.java]`, `[process.script]`, or `[process.exec]`.

### Java process

JAR mode:

```toml
[process]
args = ["nogui"]

[process.java]
mode = "jar"
minimum_version = 21
initial_heap = "2G"
maximum_heap = "6G"
jvm_args = ["-XX:+UseG1GC"]
jar = "fabric-server-launch.jar"
```

Argument-file mode:

```toml
[process.java]
mode = "argfile"
minimum_version = 21
jvm_args = ["@user_jvm_args.txt"]
unix_args_file = "libraries/net/neoforged/neoforge/21.1.207/unix_args.txt"
windows_args_file = "libraries/net/neoforged/neoforge/21.1.207/win_args.txt"
```

Rules:

- `mode` is required and selects `jar` or `argfile`.
- JAR mode requires `jar` and forbids argument-file target fields.
- Argfile mode requires at least one platform target and forbids `jar`.
- Only the current platform target must exist for readiness.
- `minimum_version` is optional and guides launcher-local automatic Java selection. Omission lets Auto select any otherwise valid runtime.
- `jvm_args` defaults to an empty array and precedes generated heap flags, which then precede the JAR or loader argument file. Explicit `initial_heap` and `maximum_heap` therefore win over conflicting values supplied through JVM arguments or nested Java argument files.
- `initial_heap` and `maximum_heap` are optional and map only to `-Xms` and `-Xmx`.
- Heap values use a positive integer followed by canonical uppercase `K`, `M`, or `G`, interpreted as binary units.
- When both heap values exist, initial heap cannot exceed maximum heap.
- Omitting a heap field means the corresponding JVM flag is not added.
- Java executable and managed runtime selection are launcher-local concerns. An explicit local runtime selection overrides Auto filtering; a probed version below `minimum_version` produces a warning but does not block launch.

### Script process

```toml
[process]
args = []

[process.script]
unix = "run.sh"
windows = "run.bat"
```

Rules:

- At least one platform target is required.
- Only the current platform target must exist for readiness.
- The manifest declares the target path and logical args, not interpreter selection, command-line encoding, or operating-system process APIs.
- The script owns Java selection, heap, and JVM arguments.
- `[process.java]` and `[process.exec]` are invalid in script mode.

### Direct executable process

```toml
[process]
working_directory = "worker"
args = ["serve", "--config", "config/server.toml"]

[process.exec]
command = "bin/server"
```

Rules:

- A command containing a path separator resolves relative to the instance root.
- A bare command name resolves through the launcher host PATH.
- Absolute commands are invalid in the portable manifest.

### Stop policy

Stdin command:

```toml
[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

- `command` is required, non-empty, and single-line.
- `timeout_seconds` is a required positive integer.

Graceful termination request:

```toml
[process.stop]
method = "terminate"
timeout_seconds = 30
```

- `command` is forbidden.
- `timeout_seconds` is a required positive integer.

Immediate forced termination:

```toml
[process.stop]
method = "kill"
```

- `command` and `timeout_seconds` are forbidden.

`[process.stop]` is required. A domain-aware launcher may try a stronger channel such as Minecraft RCON before the declared fallback. Process-tree cleanup is best effort; launchers choose their platform mechanism and report failures or limitations rather than silently claim success.

### Defaults and validation

Safe schema defaults are limited to:

- `process.working_directory = "."`
- `process.args = []`
- `process.java.jvm_args = []`

Metadata, Java requirements, and heap fields may be omitted without guessed values being written back. Exactly one construction subtable, its target or mode, and stop policy remain explicit.

Normalized decoders materialize safe defaults in memory. Canonical export omits fields whose values equal schema defaults rather than expanding them into the TOML.

Shared normalized JSON fixtures use explicit `null` for omitted optional values. Fields with schema defaults use their normalized value, such as `[]` for omitted argv, rather than `null`.

Shared parser diagnostics use a small stable taxonomy: `unsupported-schema-version`, `missing-field`, `invalid-field-type`, `invalid-value`, `invalid-path`, `missing-process-family`, `multiple-process-families`, `inactive-table`, `conflicting-fields`, and warning `unknown-field`. Field paths carry rule-specific location detail.

Unknown fields do not block import when the known process contract remains complete and valid. Launchers must surface them as import warnings rather than debug-only messages. Rootlet never rewrites the source TOML, so its original unknown data, comments, ordering, spacing, and formatting remain untouched.

A structurally valid manifest may be not ready on the current host. Missing files, an unavailable current-platform target, symlinks resolving outside the instance root, absent PATH commands, and unavailable compatible Java are readiness blockers rather than schema parse errors.

### Rootlet import boundary

- When `instance.toml` exists but local JSON does not, Rootlet auto-detects it, parses the schema, and opens an import dialog with normalized identity, process, target, stop policy, and warnings.
- Import also accepts an explicitly uploaded TOML file. Uploaded and managed-root manifests have identical semantics: all manifest paths still resolve from the managed instance root, never from the client's upload location.
- The Import dialog is read-only preview and diagnostics. Invalid manifests cannot be confirmed; warnings may be accepted. Configuration edits happen after import in the Instance page.
- User confirmation materializes the complete instance into `.rootlet/instance.json`; detection alone never writes local state or starts the server.
- Schema-invalid initial imports never create local JSON. Schema-invalid re-imports leave the current local JSON unchanged.
- `.rootlet/instance.json` becomes Rootlet's sole editable source of truth and may include launcher-local values such as the selected Java runtime.
- Rootlet JSON separates an editable normalized `definition` from machine-specific `local` state. Re-import replaces `definition`; typed compatibility rules decide which `local` values survive.
- Rootlet-owned JSON uses camelCase independently from the portable TOML's snake_case naming.
- Rootlet persists the complete normalized JSON shape: schema defaults are materialized and omitted optional fields are stored as explicit `null` values.
- Rootlet immediately runs host readiness against the imported local config but does not automatically start the server.
- A successful import remains committed when readiness is blocked. The Instance UI guides the user through missing runtime, files, EULA, or other host requirements.
- Rootlet does not monitor or automatically re-read `instance.toml` after local state exists.
- Re-import is an explicit user action with a preview and confirmation step. Confirmation regenerates the local JSON rather than merging continuously with the source TOML.
- Re-import replaces all import-derived fields while preserving structurally applicable Rootlet-local fields through typed rules. A selected Java runtime survives Java-to-Java re-import even when the new minimum changes, then readiness reports any mismatch as a non-blocking explicit-override warning. Java-local state is cleared when the imported process changes to script or exec.
- Initial import and re-import are allowed only while the managed process is offline.
- Rootlet's JSON schema evolves independently and is not part of the portable Instance Manifest specification.
- Rootlet local JSON names its independent storage version `formatVersion`, not `schemaVersion`, to avoid implying lockstep evolution with TOML `schema_version`.
- `.rootlet/instance.json` is Rootlet-owned but human-readable storage. UI and API are the supported editing surfaces; direct manual-edit compatibility is not a public contract.
- Malformed local JSON, unsupported `formatVersion`, missing required local fields, or failed migration puts Rootlet into a configuration-error state. Rootlet does not reset, overwrite, fall back to TOML, or auto-repair the file.
- Known older local `formatVersion` values use validated automatic migrations and atomic replacement. Only unsupported versions or failed migrations require manual recovery.
- Configuration error keeps the Web UI available with the exact file path and diagnostics and disables Start plus other config-dependent actions. Stop remains available when Rootlet already owns a running process. Recovery requires the user to repair or delete the JSON on disk and retry; deletion returns Rootlet to first-setup/import discovery.
- Supported UI/API writes use revision guards and atomic replacement to minimize local-state corruption.
- When neither file exists, Quick Setup may create a local-only `.rootlet/instance.json` directly; Rootlet does not generate a TOML file merely to import itself.
- A later explicit Import into a local-only instance follows the same preview, offline guard, definition replacement, and compatible-local-state preservation rules as Re-import.

Representative local shape:

```json
{
  "formatVersion": 1,
  "definition": {
    "name": "NeoForge 1.21.1 Server",
    "version": "1.0.0",
    "kind": "minecraft-java",
    "process": {
      "family": "java",
      "workingDirectory": ".",
      "args": ["nogui"],
      "java": {
        "mode": "argfile",
        "minimumVersion": 21,
        "initialHeap": null,
        "maximumHeap": null,
        "jvmArgs": ["@user_jvm_args.txt"],
        "jar": null,
        "unixArgsFile": "libraries/net/neoforged/neoforge/21.1.207/unix_args.txt",
        "windowsArgsFile": "libraries/net/neoforged/neoforge/21.1.207/win_args.txt"
      },
      "stop": {
        "method": "stdin",
        "command": "stop",
        "timeoutSeconds": 30
      }
    }
  },
  "local": {
    "java": {
      "runtime": "auto"
    }
  }
}
```

### Rootlet export boundary

- Explicit export serializes only local JSON `definition` into canonical Instance Manifest TOML.
- Export excludes `local`, Rootlet JSON schema metadata, selected runtime IDs, secrets, and other launcher-owned state.
- The Export dialog offers browser download or destructive overwrite of managed-root `instance.toml`.
- Overwrite requires content preview and explicit confirmation that unknown source fields, comments, ordering, and formatting will be replaced.
- Overwrite uses atomic replacement and does not change the running process or switch Rootlet away from local JSON as its source of truth.
- Successful overwrite does not create a persistent link or synchronization state between local JSON and the exported TOML.

### Conformance profiles

- Every compliant implementation supports the core parser and normalized-model fixtures.
- Canonical export is an optional conformance profile. Implementations that advertise export support must pass normalized-definition-to-canonical-TOML fixtures; import-only launchers do not need a writer.

## Alternatives Considered

### Separate `instance`, `service`, `launch`, and `lifecycle` tables

Rejected as over-structured for one launcher instance managing one server process.

### Independent `[launch]` and `[stop]` tables

Rejected because stop policy belongs to the same managed process contract and appears disconnected as a top-level peer.

### Put stop fields directly in `[process]`

Rejected because prefixed fields such as `stop_method` mix process construction and lifecycle details in one flat table.

### Keep the existing flat launch table

Rejected because Java, script, executable, and stop-specific fields would continue accumulating in one union.

### Keep runtime IDs in the portable manifest

Rejected because managed IDs and system paths are implementation- or machine-specific. The portable contract expresses only Java requirements.

### Continuously merge TOML with launcher-local overrides

Rejected because base updates, tagged-union changes, arrays, and local edits create ambiguous merge and conflict semantics. One-shot import keeps the portable source and launcher-owned state clearly separated.

### Use `compose.toml`

Rejected because the schema describes one process and has no dependency graph or multi-service orchestration model.

## Open Questions

- How should launchers expose that graceful termination or process-tree cleanup is only best effort on their platform?
- Which stable diagnostic codes and normalized model fields should shared parser fixtures assert?

## Next Step

Finalize parser fixtures, stable diagnostic codes, normalized import examples, and explicit re-import behavior, then write a phased mission or implementation plan for the importer, local JSON schema, backend resolver, settings API, UI, documentation, and tests. Host-readiness conformance remains launcher-specific.
