# Instance Declaration Brief

## Goal

Define a small portable `instance.toml` declaration that a Server Pack can provide so Rootlet can adopt the expected setup, launch, and stop contract without coupling portable configuration to host-local execution state.

## Context

- This brief is the accepted contract from Phase 1 and the design authority for Phase 2 of `.ramblings/missions/2026-11-23-rootlet-product-foundation.md`.
- A Rootlet binary is expected to manage the Server Pack directory in which it is placed.
- Pack updates must not silently replace launch parameters already adopted and edited by the server operator.
- Pack authors should normally use Rootlet or future Pack tooling to generate the manifest rather than manually constructing platform-specific Loader paths and Java commands.
- Earlier process-manifest, import/local-state, readiness, and preparation directions are historical only under `.ramblings/archive/2026-11-23-pre-redefinition-history/`.

## Assumptions

- One manifest describes one server root and one final server process.
- The manifest directory is the fixed Instance root.
- Setup and the final server process run from the Instance root.
- Most Server Packs use the root directly; exceptional nested-directory behavior does not justify a portable working-directory field in v1.
- Rootlet can support a generic process core while providing Minecraft-specific setup metadata when `kind = "minecraft-java"`.

## Scope

- Minimal identity and schema compatibility metadata.
- Explicit setup mode selection.
- Managed Minecraft platform declarations.
- One-time Pack-provided setup Hook.
- Externally prepared environments.
- Java, script, and executable process families.
- Family-owned exact argv.
- Portable stop policy.
- Strict portable relative paths.
- Automatic one-time adoption when no local configuration exists.
- Canonical import/export boundaries between portable and host-local state.

## Non-goals

- Continuously synchronizing `instance.toml` into active local configuration.
- Merging a portable manifest and local overrides at runtime.
- Re-importing, adopting later Pack configuration changes, or migrating prior manifest and local-state formats.
- Defining the future Server Pack upgrade transaction, release diff, backup, or rollback workflow.
- Storing runtime history, execution results, or Hook completion in TOML.
- Storing `server.properties`, EULA acceptance, RCON credentials, player access, worlds, mods inventory, backups, schedules, or update policy.
- Storing Java executable paths, Rootlet runtime IDs, absolute host paths, or secrets.
- Supporting environment-variable overrides in v1.
- Supporting arbitrary download URLs, shell command strings, multiple setup Hooks, or setup dependency graphs.
- Adding a portable working-directory option in v1.

## Constraints

- `instance.toml` is a one-time portable input. After adoption, `.rootlet/instance.json` is runtime and edit authority.
- When local configuration is absent and a valid root manifest exists, Rootlet adopts it automatically without executing setup or starting the server.
- Configuration reads, Instance snapshots, and Start all pass through one `EnsureAdopted` boundary. It inspects local state first; any existing local file, including malformed or unsupported content, prevents a manifest read or fallback.
- Once local configuration exists, Rootlet ignores `instance.toml`; there is no comparison, update notification, merge, or re-import path in v1.
- Reusing the current manifest requires an explicit destructive reset or deletion of local configuration, followed by normal first adoption.
- Import is a bootstrap operation only and is not presented as an action for an initialized Instance.
- Server Pack version changes belong to a separate future Upgrade workflow. If an Upgrade changes the local launch contract, that change is owned by the Upgrade transaction rather than by Import.
- Malformed local state never falls back to the portable manifest.
- Existing development-era manifest and local-state formats receive no compatibility reader or migration path.
- All commands use exact argv with no splitting, interpolation, globbing, pipes, or shell command strings.
- All portable paths are canonical relative paths rooted at the Instance directory and must remain contained after runtime symlink resolution.
- Setup, launch, and stop retain existing operation serialization, process ownership, and successful-start stop snapshots.
- Generated managed launch targets and execution ledgers remain local-only.

## Chosen Direction

### Identity

The minimal v1 identity is:

```toml
schema_version = 1
kind = "minecraft-java"

name = "Example Pack"
```

- `schema_version` and `kind` are required.
- `name` is optional.
- No stable global Pack or Instance ID is required in v1.
- Pack release version is intentionally excluded and belongs to the future Upgrade workflow.
- Schema version is parser compatibility, not an execution or Pack revision.
- Unknown fields are fatal validation errors within a supported schema version. Rootlet does not silently ignore or preserve unknown keys during adoption or canonical export.

### Setup modes

`setup` is a required tagged union:

```toml
[setup]
mode = "managed" # managed | hook | external
```

#### Managed

- Available in v1 only for `kind = "minecraft-java"`.
- Requires `[process.java]`; managed setup cannot be combined with the script or exec process families.
- Requires exact Minecraft platform declarations.
- May name a bundled relative installer path.
- Uses the bundled installer when declared; otherwise Rootlet obtains the exact version through its official provider integration.
- Managed installer execution has a fixed v1 timeout of 30 minutes. Timeout or Start cancellation terminates the installer process tree, leaves setup incomplete, and permits retry.
- Does not accept arbitrary download URLs.
- Does not contain generated JAR or argument-file targets.
- `[process.java]` still carries portable Java, heap, and application argv, but omits `mode`, `jar`, `unix_args_file`, and `windows_args_file`.
- Adoption records the managed inputs but does not execute an installer or require a launch target to exist.
- Successful managed preparation derives and atomically saves the concrete local launch contract; that target is never exported to TOML.
- A managed installer adapter derives its generated launch target from the adapter's exact locked identity. It does not inspect generated shell or batch launchers to rediscover information already fixed by that identity.
- Managed Forge-family adapters treat their coordinate-specific `unix_args.txt` and `win_args.txt` as opaque installer-owned launch targets. Rootlet checks only that each expected contained path is a regular non-symlink file, records the paths, and selects the current-host target at launch.
- Generated `run.sh`, `run.bat`, and `user_jvm_args.txt` files are not managed-launch inputs. Rootlet's Java heap and JVM argv remain authoritative for managed launch.
- Operators who want a pack-provided launcher, including its `user_jvm_args.txt` behavior or other wrapper logic, choose the explicit script process family; managed adapters never silently switch to or parse that script.

Illustrative content:

```toml
[setup]
mode = "managed"
installer = "installers/neoforge-installer.jar"

[minecraft]
version = "1.21.1"
platform = "neoforge"
platform_version = "21.1.207"
```

#### Hook

- Declares at most one setup script with platform targets, exact args, and a positive timeout.
- Has no authored `revision` field.
- Rootlet derives a local Hook fingerprint from the adopted declaration and script input.
- Hook execution and completion are local execution state.
- Hook setup is independent of the final process family. Java, script, and exec are all valid final process families.
- Hook `args` is optional on input and defaults to an empty array.
- Adoption requires every declared Hook target to exist as a contained regular file and snapshots every declared target, including a target for the non-host platform.
- A fresh Instance with no Hook target for the current host adopts successfully but cannot prepare or start on that host; the operation returns a typed unsupported-capability failure.
- A changed Pack script is never executed merely because Pack files changed. Using changed setup requires a destructive local reset and a new first adoption.

Illustrative content:

```toml
[setup]
mode = "hook"
unix = "setup.sh"
windows = "setup.bat"
args = ["--server"]
timeout_seconds = 600
```

#### External

- Rootlet performs no environment preparation.
- The manifest provides a complete concrete process contract whose target is verified during Start.

```toml
[setup]
mode = "external"
```

Inactive mode fields are invalid rather than ignored.

### Minecraft metadata

- Managed setup requires exact `version`, `platform`, and non-Vanilla `platform_version` values.
- `platform = "vanilla"` forbids `platform_version`.
- The standardized v1 platform values are `vanilla`, `fabric`, `neoforge`, and `forge`.
- Quilt and Bukkit-derived server distributions such as Paper, Purpur, and Spigot are outside v1.
- Dynamic values such as `latest` and `recommended` are resolved by authoring UI before saving or export.
- Hook and external setup may carry Minecraft metadata for display and capability hints, but their explicit process contract remains authoritative.
- `[minecraft]` is valid only with `kind = "minecraft-java"`; that kind always requires the Java process family even when setup is Hook or external.
- The platform field intentionally describes only the standardized v1 Minecraft environment choices and does not predefine future Paper, Purpur, or other server-distribution semantics.

### Instance root and paths

- There is no portable `working_directory` field.
- The managed root, manifest location, `.rootlet` location, setup cwd, and server-process cwd are the same Instance root.
- Setup Hook, bundled installer, JAR, argument-file, process script, and path-containing executable targets resolve from that root.
- Portable paths use UTF-8 and `/`, reject absolute paths, drive letters, UNC paths, backslashes, `.` and `..` segments, repeated separators, and trailing separators.
- Rootlet does not normalize non-canonical paths silently.
- Lexical path validation occurs while parsing. Adoption additionally resolves every declared Hook target and bundled installer, requires it to be a regular file, rejects containment escapes through symlinks, and records its digest.
- Final process targets may be absent during adoption because a Hook or managed adapter may create them. External targets are checked during Start; Hook and managed targets are checked after successful preparation before launch and on every later Start.
- Every path-containing target is resolved and containment-checked again immediately before use. Bare exec names are the only targets that may be resolved through the controlled host `PATH`.

### Process families

Exactly one family subtable is present:

- `[process.java]`
- `[process.script]`
- `[process.exec]`

Each family owns its own `args` array.

Family `args` and Java `jvm_args` are optional on input and default to empty arrays; canonical export writes the arrays explicitly.

`process` remains a structural namespace only. There is no standalone `[process]` table, no scalar field directly under it, and no separate process-family discriminator. The one present family subtable determines the process family; `[process.stop]` remains the sibling lifecycle contract.

#### Java

- `args` means application/server argv after the JAR or argument-file target.
- `jvm_args` means exact JVM argv before generated heap flags and target.
- Optional initial and maximum heap values use positive integers with canonical uppercase `K`, `M`, or `G`; initial cannot exceed maximum.
- `minimum_version` is portable; actual Java runtime selection and executable path are local-only.
- Managed setup forbids authored JAR and argument-file targets.
- Hook and external setup require explicit `jar` or `argfile` mode and the corresponding target fields.
- `jar` mode requires exactly one `jar` path and forbids argument-file paths.
- `argfile` mode requires at least one of `unix_args_file` and `windows_args_file`, forbids `jar`, and selects only the current host target.
- Argument-file contents are owned by the producer that created them. Rootlet contains and stages the selected target but does not reinterpret loader classpaths, module paths, main classes, or transitive library trees.
- A missing current-host argument file is a typed unsupported-capability launch failure, not a fallback to the other platform target.

#### Script

- Declares Unix and/or Windows script targets plus one exact script-args array.
- At least one platform target is required; Rootlet selects only the current platform target for execution.
- Script paths resolve from the fixed Instance root.
- Rootlet owns the controlled interpreter invocation so Pack authors do not need to encode `sh`, `cmd.exe`, batch flags, or platform quoting in the process declaration.
- Rootlet invokes Unix scripts through its controlled script adapter without constructing a shell command string.
- v1 accepts exactly `#!/bin/sh`, `#!/bin/bash`, `#!/usr/bin/env sh`, and `#!/usr/bin/env bash`, with an optional UTF-8 BOM and either LF or CRLF line ending. Shebang arguments and every other interpreter form are rejected.
- Windows script targets are parsed, adopted, retained, and canonically exported in v1, but Rootlet v1 does not execute them.
- A Windows host reports a typed unsupported-capability launch failure for a process script instead of guessing batch invocation or falling back to another platform target.
- No authored shell command string is accepted on any platform.

#### Exec

- Declares an executable path or bare executable name plus exact argv.
- Path-containing commands resolve from the Instance root; bare names may use the controlled host PATH.
- Absolute commands are not portable and are invalid.
- Rootlet does not infer script type, select an interpreter, inspect shebangs, or provide platform-specific alternatives.
- Operators who require a script explicitly select its interpreter as the executable and pass the script path through exact args, such as `command = "sh"` with `args = ["run.sh"]` or `command = "cmd.exe"` with explicit batch arguments.
- Any shell or batch semantics resulting from an explicitly selected interpreter belong to the operator-provided exec contract, not to Rootlet.

### Stop policy

- Supported methods are `stdin`, `terminate`, and `kill`.
- `stdin` requires a non-empty single-line command and a positive timeout.
- `terminate` requires a positive timeout and forbids a command.
- `kill` forbids command and timeout fields.
- Minecraft Java may omit the stop section and receives the safe default `stdin`, `stop`, 30 seconds.
- "Minecraft Java" means `kind = "minecraft-java"` with the required Java family; the default applies equally to managed, Hook, and external setup.
- Other kinds must declare stop behavior explicitly.
- A `stdin` timeout starts after the stop command is written; a `terminate` timeout starts after the terminate signal/request is issued. Expiry escalates once to `kill` and reports that graceful shutdown timed out.
- The effective policy, including the Minecraft default, is captured in the successful-start stop snapshot so a later configuration edit cannot change how the owned process is stopped.

### Adoption, preparation, and Start lifecycle

1. Adoption parses, validates, snapshots declared setup inputs, and writes local authority. It never executes setup or starts the server.
2. Start checks whether setup is complete. When setup is incomplete, Start performs the active managed or Hook preparation before resolving and launching the final process; there is no required separate Prepare step in v1.
3. External setup is always preparation-free and Start proceeds directly to target validation.
4. Failed preparation remains incomplete and is retryable by a later Start. Generated launch state and completion state are committed only after successful preparation.
5. Immediately before every setup execution, Rootlet opens a bundled installer or selected Hook target without following a final symlink, verifies containment and the adopted digest on the opened bytes, copies those verified bytes into a private Rootlet-owned temporary executable, and executes that private copy. Provider artifacts are integrity-verified and staged through the same private execution boundary. The verified bytes, not a subsequently reopened Pack path, are executed.
6. After successful preparation, Start validates the resulting final target and computes the effective stop snapshot before spawn. It commits that snapshot atomically with successful process ownership; a failed launch leaves no successful-start snapshot. A setup failure never falls through to launching a stale or partial target.

### Import and local-state boundary

- First adoption normalizes the portable declaration and creates local runtime/edit authority.
- Successful managed preparation derives the concrete local launch contract without writing that generated target back into the portable definition.
- `.rootlet/instance.json` records the adopted normalized definition, Java selection, generated launch details, Hook fingerprint/completion, and installer input snapshot.
- Process ownership, successful-start stop snapshots, operation state, and execution history are Rootlet-local runtime records but are not part of the `instance.json` declaration contract. Their storage remains a later implementation decision.
- Adoption snapshots SHA-256 digests for declared Hook scripts and bundled installers into local state; those digests are not authored TOML fields.
- The preparation step refuses to execute adopted setup code when its current bytes differ from the local adopted digest. Rootlet does not adopt the replacement automatically; the operator must restore the adopted bytes or destructively reset local configuration and initialize again.
- Provider-acquired managed installers use integrity information supplied by the provider integration rather than a portable local-file digest field.
- Ordinary server JAR and Pack-content replacement is not blocked by the setup-code snapshot rule.
- Manifest changes after first adoption are outside the active runtime contract and are ignored.

### Normalized local JSON contract

- The replacement local document uses `formatVersion: 2`. The development-era `formatVersion: 1` shape is incompatible and is not read or migrated.
- JSON is strict: unknown properties are rejected, required properties must be present, nullable scalar values are explicit `null`, arrays are never `null`, and inactive tagged-union objects are omitted.
- `definition` contains only adopted portable authority in normalized camelCase form. It does not contain `schema_version`, generated managed targets, digests, Java runtime selection, or completion state.
- Both `definition.setup` and `definition.process` have a required discriminator and exactly one matching active object.
- `local.setup.mode` must equal `definition.setup.mode` and has exactly one matching active object.
- A local relative path follows the same canonical path rules as a portable path. SHA-256 values are lowercase 64-character hexadecimal strings.

Required normalized `definition` shapes:

| Object | Required properties | Null and omission rules |
| --- | --- | --- |
| `definition` | `name`, `kind`, `setup`, `process` | `name` is explicit `null` when absent; `minecraft` follows the rule below |
| `minecraft` | `version`, `platform`, `platformVersion` | Required for managed setup; optional for Hook/external `minecraft-java`; omitted for every other kind; `platformVersion` is `null` only for Vanilla |
| `setup.managed` | `installer` | `installer` is a canonical path or `null`; Hook/external objects are omitted |
| `setup.hook` | `unix`, `windows`, `args`, `timeoutSeconds` | Missing platform alternatives are explicit `null`; args is never null; managed/external objects are omitted |
| `setup.external` | no properties | Present as `{}`; managed/Hook objects are omitted |
| managed `process.java` | `minimumVersion`, `initialHeap`, `maximumHeap`, `jvmArgs`, `args` | Nullable scalars are explicit `null`; authored mode and target properties are omitted |
| Hook/external `process.java` | `mode`, `minimumVersion`, `initialHeap`, `maximumHeap`, `jvmArgs`, `jar`, `unixArgsFile`, `windowsArgsFile`, `args` | All target properties are present; inactive targets and optional scalars are explicit `null` |
| `process.script` | `unix`, `windows`, `args` | Missing platform alternatives are explicit `null`; inactive family objects are omitted |
| `process.exec` | `command`, `args` | Inactive family objects are omitted |
| `process.stop` | `method`, `command`, `timeoutSeconds` | `stdin` uses both values; `terminate` has `command: null`; `kill` has both nullable values set to `null` |

The following managed example fixes the required envelope and union shape. Nullable values shown here remain present in local JSON even when absent from TOML:

```json
{
  "formatVersion": 2,
  "definition": {
    "name": "Example Pack",
    "kind": "minecraft-java",
    "minecraft": {
      "version": "1.21.1",
      "platform": "neoforge",
      "platformVersion": "21.1.207"
    },
    "setup": {
      "mode": "managed",
      "managed": {
        "installer": "installers/neoforge-installer.jar"
      }
    },
    "process": {
      "family": "java",
      "java": {
        "minimumVersion": 21,
        "initialHeap": null,
        "maximumHeap": "4G",
        "jvmArgs": [],
        "args": ["--nogui"]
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
    },
    "setup": {
      "mode": "managed",
      "managed": {
        "installerInput": {
          "source": "bundled",
          "path": "installers/neoforge-installer.jar",
          "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
          "providerArtifact": null
        },
        "generatedLaunch": null,
        "completed": false
      }
    }
  }
}
```

Additional union rules:

- Before managed preparation, `local.setup.managed.generatedLaunch` is `null` and `completed` is `false`. Successful preparation atomically stores the local-only Java `jar` or `argfile` target and changes `completed` to `true`; a failed attempt leaves both pre-success values unchanged.
- A provider-managed `installerInput` uses `source: "provider"`, `path: null`, `sha256: null`, and nullable `providerArtifact`. Before first provider execution, Rootlet resolves, downloads, verifies, and revision-guardedly stores `providerArtifact`; failed installer execution does not discard or replace that lock, and retries reuse the same identity and integrity.
- `providerArtifact` contains `id`, `url`, and `integrity`. `id` is the provider-stable artifact coordinate/version, `url` is the resolved allowed HTTPS URL, and `integrity` contains `algorithm` (`sha1` or `sha256`) plus a lowercase hexadecimal `value` of the matching length.
- Managed platform adapters must integrity-verify the exact acquired input and produce exactly one contained Java `jar` or `argfile` contract. No target, conflicting targets, or an escaped target is a typed preparation failure.
- Digests or file identities used to distinguish fresh, changed, or stale generated output are attempt-local discovery evidence. They are not additional `instance.json` fields, do not become launch-time integrity locks, and do not block ordinary server JAR replacement after setup.
- `local.setup.hook` requires `fingerprint`, `unixSha256`, `windowsSha256`, and `completedFingerprint`. Missing platform digests and incomplete completion are explicit `null`. The fingerprint is lowercase SHA-256 over the canonical normalized Hook declaration followed by declared platform/path/content-digest records in `unix`, then `windows` order. Successful setup copies the current `fingerprint` into `completedFingerprint`; failure leaves it unchanged.
- `local.setup.external` is an empty object; Rootlet performs no preparation and stores no fabricated completion state.
- `local.java` is required for a Java process and is `null` for script or exec. Its `runtime` identifies Rootlet's local Java selection, including the existing `auto` selection.

Required normalized `local` shapes:

| Object | Required properties | Null and omission rules |
| --- | --- | --- |
| `local` | `java`, `setup` | Both keys are always present |
| `local.java` | `runtime` | Object is required for Java and explicit `null` otherwise; `runtime` is `auto` or a non-empty Rootlet runtime-selection ID, never an executable path |
| `local.setup` | `mode` and one active object | Mode equals `definition.setup.mode`; inactive setup objects are omitted |
| `local.setup.managed` | `installerInput`, `generatedLaunch`, `completed` | `generatedLaunch` is `null` exactly while `completed` is false |
| `installerInput` | `source`, `path`, `sha256`, `providerArtifact` | Bundled uses non-null path/digest and null provider artifact; provider uses null path/digest and nullable provider artifact |
| `providerArtifact` | `id`, `url`, `integrity` | Object is null before provider resolution and required before provider input execution; URL must satisfy the managed provider trust policy |
| `providerArtifact.integrity` | `algorithm`, `value` | Algorithm and lowercase hexadecimal length must agree |
| `generatedLaunch` | `mode`, `jar`, `unixArgsFile`, `windowsArgsFile` | All target keys are present; jar/argfile exclusivity matches authored Java targets |
| `local.setup.hook` | `fingerprint`, `unixSha256`, `windowsSha256`, `completedFingerprint` | Undeclared platform digests and incomplete completion are explicit `null`; successful completion fingerprint equals fingerprint |
| `local.setup.external` | no properties | Present as `{}` with no completion state |

Hook fingerprint framing is format-compatible, not implementation-defined. SHA-256 hashes a concatenation of length-prefixed UTF-8 fields, where each field is encoded as its decimal byte length, `:`, then its bytes. Fields are ordered: `rootlet-hook-v1`, Unix path or empty, Windows path or empty, decimal args count, each arg in order, decimal timeout, Unix digest or empty, Windows digest or empty.

### Local editing boundary

- v1 permits revision-guarded atomic edits to `name`, Java minimum/heap/JVM args/application args, Hook/external authored final-process targets, script or exec args, stop policy, and local Java runtime selection.
- `kind`, `minecraft`, `setup`, process family, and every setup input are adoption identity and are not editable in place in v1. Managed generated targets and all digest/completion fields are never directly editable.
- An attempted in-place change to adoption identity returns a reset-required conflict. The operator must destructively reset and adopt again, which reconstructs all setup snapshots and completion state.
- An allowed final-process edit never marks setup incomplete because it does not alter the adopted setup code or inputs. Normal readiness and Start validation still apply to the edited target.

### Canonical export

- Canonical export emits every effective portable value explicitly rather than omitting schema defaults.
- Empty `args` and `jvm_args` arrays are written explicitly.
- The effective Minecraft stop policy is written even when the input omitted it.
- Canonical export writes only the adopted portable `minimum_version`. Provider- or adapter-derived runtime requirements remain local and never alter portable export.
- Optional metadata and absent alternatives remain omitted; generated managed launch targets and all host-local values remain excluded.
- Equivalent normalized declarations produce byte-stable canonical TOML.
- Tables and fields use one fixed serializer order: root identity, setup, Minecraft metadata, active process family, then stop policy. Canonical export is parse-export idempotent.
- Export serializes the authoritative local `definition`, never the current root `instance.toml` and never the `local` object.

### Canonical examples

Managed Minecraft with a bundled installer; preparation will later record the generated local target:

```toml
schema_version = 1
kind = "minecraft-java"
name = "Example Pack"

[setup]
mode = "managed"
installer = "installers/neoforge-installer.jar"

[minecraft]
version = "1.21.1"
platform = "neoforge"
platform_version = "21.1.207"

[process.java]
minimum_version = 21
maximum_heap = "4G"
jvm_args = []
args = ["--nogui"]

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

Hook-prepared Minecraft using platform argument files:

```toml
schema_version = 1
kind = "minecraft-java"

[setup]
mode = "hook"
unix = "setup.sh"
windows = "setup.bat"
args = ["--server"]
timeout_seconds = 600

[minecraft]
version = "1.21.1"
platform = "fabric"
platform_version = "0.16.10"

[process.java]
mode = "argfile"
minimum_version = 21
unix_args_file = "run/unix_args.txt"
windows_args_file = "run/win_args.txt"
jvm_args = []
args = ["nogui"]

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

External generic executable:

```toml
schema_version = 1
kind = "generic-server"

[setup]
mode = "external"

[process.exec]
command = "bin/server"
args = ["--config", "server.conf"]

[process.stop]
method = "terminate"
timeout_seconds = 30
```

Hook-prepared generic script:

```toml
schema_version = 1
kind = "generic-server"

[setup]
mode = "hook"
unix = "prepare.sh"
args = []
timeout_seconds = 300

[process.script]
unix = "run.sh"
windows = "run.bat"
args = ["--foreground"]

[process.stop]
method = "kill"
```

### Validation and diagnostics contract

- Parse results use stable diagnostics with `severity`, `code`, `path`, and `message`.
- Validation diagnostics are sorted deterministically by path, severity, code, and source occurrence. Human-readable message wording is not a sorting or compatibility key. A declaration is valid only when it has a normalized definition and no error diagnostics.
- v1 emits errors, not warnings, for unsupported or unknown declaration content.
- Paths use TOML dotted names such as `setup.installer` and `process.java.jar`; whole-document syntax errors use `$`.
- Stable validation codes are `syntax-error`, `unsupported-schema-version`, `missing-field`, `invalid-field-type`, `invalid-value`, `invalid-path`, `unknown-field`, `missing-process-family`, `multiple-process-families`, `inactive-field`, `inactive-table`, `conflicting-fields`, and `unsupported-combination`.
- Static declaration failures are parse/schema diagnostics. Adoption filesystem failures and preparation/Start failures are typed operation errors and do not reuse manifest diagnostic codes.

Failure stages are distinct:

| Stage | Examples |
| --- | --- |
| Parse and schema validation | malformed TOML, wrong type, unknown field, invalid lexical path, invalid union or setup/process combination |
| Adoption | declared Hook or bundled-installer file missing, not regular, escaped through a symlink, or unreadable for digesting |
| Preparation | changed setup digest, missing host Hook target, provider integrity failure, adapter produced no/conflicting/escaped launch target |
| Start after preparation | missing final target, missing host process target, unsupported Windows process script, non-executable target, launch failure |

Required validation coverage:

| Area | Valid cases | Invalid cases |
| --- | --- | --- |
| Identity | required integer `schema_version = 1`; kebab-case `kind`; absent or non-empty `name` | missing/unsupported schema; missing or malformed kind; empty name; unknown root field |
| Setup union | exactly one valid `mode`; only fields active for that mode | missing/unknown mode; inactive mode fields; arbitrary URL; non-positive Hook timeout |
| Managed | `minecraft-java` + Minecraft metadata + Java family; bundled installer absent or canonical | non-Minecraft kind; script/exec family; authored Java mode or target; missing platform data; bad installer path |
| Hook | one or both platform targets; exact args; Java/script/exec final family | no target; inactive field; invalid lexical path |
| External | no preparation fields; complete explicit Java/script/exec target | Hook/installer field present; incomplete process target |
| Minecraft | exact supported version/platform values; Vanilla without platform version; Loader with platform version | dynamic values; unsupported platform; Vanilla with platform version; Loader without platform version; metadata on another kind |
| Process union | exactly one family; family-owned non-null args | missing/multiple family; scalar fields directly under `process`; inactive family table; null args |
| Java | managed target omitted; authored jar or argfile contract for Hook/external; valid heaps | mixed/missing authored targets; invalid heap/unit/order; non-positive minimum version |
| Script | one or both canonical targets; exact args | no target; invalid lexical path |
| Exec | non-empty bare name or canonical relative path; exact args | absolute/UNC/drive path; empty command; shell command string represented as one command |
| Stop | valid stdin/terminate/kill shape; omitted only for Minecraft Java | forbidden/missing command or timeout; newline command; non-positive timeout; omitted for another kind |
| Canonicalization | omitted arrays become `[]`; omitted Minecraft stop becomes explicit; optional alternatives stay absent | export of an invalid normalized union; generated/local state leaked to TOML; parse-export changes on second pass |

### Deliberate compatibility break

The replacement contract is intentionally incompatible with the development-era grammar even though both files used `schema_version = 1`. The earlier grammar was never a supported product contract; this brief defines the sole supported meaning of portable schema version 1. Before implementation lands, the development-era parser and fixtures are disposable and receive no migration path. Portable manifest failures use `unsupported-schema-version`; incompatible local JSON uses a distinct `unsupported-format-version` error. The implementation plan must replace, not extend, these assumptions:

- `[setup]` and optional `[minecraft]` are new required semantic boundaries.
- Process `args` moves from `[process]` into the active family table, and `working_directory` is removed.
- Unknown fields change from warnings to fatal errors.
- Managed Java omits authored target fields and stores generated targets only in local state.
- Minecraft Java gains an omittable stop section with a canonical default.
- `.rootlet/instance.json` moves from strict `formatVersion: 1` to the incompatible strict `formatVersion: 2` shape above.
- Existing local files must produce an explicit unsupported-version error; Rootlet must not reinterpret them as the replacement contract or fall back to `instance.toml`.

## Alternatives Considered

### Continuously authoritative manifest

Rejected because Pack updates could silently replace administrator launch parameters and setup behavior.

### Manifest plus local overlay

Rejected because merge precedence, field deletion, Pack-update conflicts, and source attribution add complexity without a current product need.

### Re-import and Pack-configuration adoption

Rejected for v1. Rootlet does not compare or merge later manifest changes. An operator who deliberately wants to start over resets local configuration and goes through first adoption again.

### Using Import for Server Pack upgrades

Rejected. Import initializes an Instance once. Pack file changes, release transitions, launch-contract changes, backup, and rollback belong to a dedicated Upgrade workflow under the maintenance product goal.

### Minecraft-only manifest

Rejected because the Java, script, and executable process core remains useful, while Minecraft-specific managed setup can be an explicit extension.

### Generic process-only manifest

Rejected because it forces Pack authors or users to construct platform-specific Loader paths and commands, undermining fast first start.

### Exec-only process family

Rejected. Requiring Pack authors to encode `sh`, `cmd.exe`, batch flags, shebang expectations, and platform-specific argv makes common Server Pack launch scripts harder to declare. A separate script family keeps those execution details inside Rootlet's controlled platform adapters.

### Portable working directory

Rejected for v1. Rootlet's primary use places one binary and manifest in the Server Pack root; fixed-root semantics are simpler and safer.

### Authored Hook revision

Rejected. Execution tracking and fingerprints belong to local state, not the portable declaration.

## Open Questions

- None. The contract passed contradiction and implementation-risk review and is accepted as the Phase 1 planning input.

## Next Step

Execute `.ramblings/plans/2026-11-24-instance-declaration-cutover.md` only after implementation is authorized, using its checklist as execution truth. The cutover must replace the development-era schema rather than preserve compatibility with it.
