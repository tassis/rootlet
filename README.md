# Rootlet

Rootlet is a portable game-server management web UI, with a Minecraft Java
provider and generic Java, script, and executable launch support. Put the compiled
binary in a server or modpack root, run it, and open the local URL printed in
the terminal.

The application uses Go, Chi, Huma, TypeScript, and SvelteKit. The production
frontend is embedded in the Go binary, so no runtime assets or Node.js install
are required.

## Development

Requirements:

- Go 1.26.10 or newer
- Node.js 22 or newer
- A compatible Java runtime on the machine or installed from Rootlet's Settings page

```sh
make test
make build
./bin/rootlet
```

By default Rootlet manages its current working directory and listens only on
`127.0.0.1:9090`.

```sh
./rootlet --root /path/to/server --listen 127.0.0.1:9090
```

Run only one Rootlet process for a given `--root`. Instance-state, provider-cache,
and process-lifecycle coordination is process-local; concurrent Rootlet processes
against the same root are unsupported and can race each other's preparation or
runtime ownership.

API documentation is available at `/docs` while Rootlet is running.

### Shutting down Rootlet

`Ctrl+C` (SIGINT) or SIGTERM closes live subscriptions, stops background
observations, rejects new API work and drains already-admitted actions. Rootlet
then stops **the game process it owns**, waits for its process-tree cleanup, and
only afterward closes the shared console connection. An external server observed
through RCON without an owned process is never stopped by Rootlet shutdown.

The game uses the same stop policy as the Stop button: RCON when applicable,
then the configured stdin command or process signal; an explicit `kill` policy
remains immediate. Its grace period uses the captured stop timeout, separately
from the HTTP drain's 10-second budget. Failure to deliver a graceful stop or an
expired grace period forces the owned process tree, closes its stdin and allows
up to five more seconds for reaping. Forced or incomplete shutdown is reported as
an error, not a successful graceful stop. A caller deadline can also require up
to five seconds of forced HTTP cancellation drain before process recovery.

Service supervisors should allow the HTTP drain plus the configured game stop
timeout and recovery time before sending SIGKILL. SIGKILL and crashes cannot run
this graceful sequence. On Windows, use RCON or stdin for graceful stopping;
the `terminate` policy is not supported there and requires forced cleanup.

## Current scope

- Imports and exports a portable `instance.toml` definition while keeping runtime state in `.rootlet/instance.json`
- Supports direct Minecraft Java JAR, Forge/NeoForge argument-file, Unix script, and executable launches
- Validates launch targets, Java availability and version, memory, `server.properties`, and EULA state
- Starts and stops the resolved server process without a shell wrapper
- Streams server output through an incremental cursor API
- Uses RCON for live status, player lists, commands, and graceful shutdown when
  enabled, with stdin fallback for a server started by Rootlet
- Edits common `server.properties` values through an explained Editor or the
  complete UTF-8 file through Raw mode, with stale-write protection
- Stores Rootlet-local preferences in `.rootlet/settings.json`, including the
  managed Java library directory used by the Settings page
- Scans managed and system Java runtimes, installs checksum-verified Temurin
  releases, and selects a portable runtime ID per Minecraft instance
- Serves the responsive three-column management UI from one binary

The web UI uses route-based modules such as `/instance`, `/console`, and
`/configuration`. One SSE connection invalidates independent runtime, log,
instance and preparation snapshots; HTTP fallback is used when the stream is
unavailable. Continuous preparation progress notifications are limited to once
per second, while lifecycle boundaries remain immediate. The
`/api/v1/instance/logs?after=<cursor>` API returns new console lines; clients that
fall behind switch to a snapshot of the latest retained history.

Create Instance first selects the **game**, then its **deployment method**.
Generic/other games offer Script and Executable; normal Minecraft creation offers
Managed, existing JAR and Script. Deployment choices only change the relevant form
fields and process contract, never the selected game. A Minecraft script or
executable wrapper still uses the Minecraft provider's configuration, EULA and
console capabilities, but does not require a direct Java runtime selection.
Managed Minecraft preparation still requires a direct Java process.
Managed creation uses Auto for Java without a version/runtime selector or inventory
scan. Existing JAR creation instead offers a runtime selector with an adjacent
button opening the same runtime library used by Settings, without leaving the
draft. Scans and installations refresh the available choices but do not silently
select a different runtime. Runtime selection remains available after creation;
editing an existing definition preserves its saved selection even when that runtime is
not available on the current machine.
The optional Java compatibility-major hint is separate from the selected runtime;
neither creation nor the Instance editor asks for it manually. Existing hints are
retained when saving other settings, not fabricated from the runtime's major version.

Validation stays visible above the scrolling form and beside the affected fields;
Review issue moves focus to the relevant input. New Managed drafts receive
provider recommendations: a server name, Vanilla, an available stable exact game
version, compatible maintained loader where available, 1G/4G heap, `nogui`, and
Auto runtime. Review memory for the host before saving. Only untouched empty
fields are filled; explicit edits/clears and saved values are preserved. Automatic
version/loader recommendations can be recalculated after a deliberate dependency
change, but background refresh does not replace a selected exact version. An
unavailable catalog never supplies an invented version or authorizes saving.
The underlying external executable capability remains available for authored or
existing declarations; hiding its Minecraft creation card does not rewrite them.
Deployment choices stay compact in one row, including on narrow screens. Controls
and validation feedback reserve their space so errors do not resize nearby inputs.

## Rootlet settings

The Settings page stores machine-local Rootlet preferences inside the managed
instance at `.rootlet/settings.json`. The managed Java directory is optional;
when blank it resolves to `.rootlet/java`. Relative overrides are resolved from
the instance root and must stay inside it, so the default remains portable. An
absolute override is accepted as an explicit portability exception when
multiple instances need to share one managed Java library.

The runtime inventory scans that managed directory plus `JAVA_HOME`, `PATH`,
and common platform locations. It reports each runtime's source, vendor,
version, architecture, executable, and validation status. Scanning is local and
continues to work when the remote Temurin catalog is unavailable.

The install control uses Adoptium's release catalog and marks LTS release lines.
Installation is synchronous: Rootlet downloads the selected platform package,
verifies its SHA-256 checksum, extracts it safely, and atomically activates the
managed `managed:temurin-<major>` slot. Installing the same major again updates
that slot, and the inventory refreshes when installation completes.

## Portable instance manifest

Server-pack authors can ship `instance.toml` in the pack root. In the UI, importing
that file or an uploaded/pasted declaration first loads its parameters into
**Create Instance**. Review or edit them, then explicitly Create; importing,
validating or cancelling the review does not create local authority, run setup,
or start the server. Root declarations carry a revision check so a changed source
cannot be silently adopted after review. Uploaded declarations become detached
editable snapshots. Neither flow rewrites the source file.

Imported parameters keep their explicit empty values, setup hooks, Java argument
files and bundled installer paths instead of receiving new-instance suggestions.
Declaration validation uses the provider codec without needing a live version
catalog. Setup inputs are verified again only when Create commits. The API still
supports explicit first-time bootstrap without requiring UI navigation history;
existing or damaged local authority cannot be re-imported or reset.

Rootlet never watches the TOML or uses it directly when starting the server.

The development format keeps TOML `schema_version = 1` and local JSON
`formatVersion = 2`. Provider fields belong to the table named by `kind`, such as
`[minecraft-java]`; local definitions store canonical provider `config` separately
from private `local.providerState`. This is an unreleased format cutover, not a
migration: old shapes (including `[minecraft]`) are rejected without rewriting
their bytes. Repair or remove incompatible files manually.

Local state also records the server-owned `local.identityLocked` boolean.
It is required in the current development shape: older local JSON without this
execution-history marker is diagnosed rather than silently treated as unused.
The public configuration exposes a read-only `identityLocked` policy flag;
clients cannot write or clear the private marker.

A vanilla, Paper, or Fabric JAR definition can use:

```toml
schema_version = 1
name = "Example Fabric Pack"
kind = "minecraft-java"

[setup]
mode = "external"

[minecraft-java]
platform = "fabric"

[process.java]
mode = "jar"
minimum_version = 17
initial_heap = "1G"
maximum_heap = "4G"
jvm_args = []
jar = "fabric-server-launch.jar"
args = ["nogui"]

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

Forge and NeoForge packs should reference the argument files generated by the
loader instead of wrapping its launch scripts:

```toml
schema_version = 1
name = "Traveler's Echoes"
kind = "minecraft-java"

[setup]
mode = "external"

[minecraft-java]
platform = "forge"

[process.java]
mode = "argfile"
minimum_version = 21
initial_heap = "2G"
maximum_heap = "6G"
jvm_args = ["-XX:+UseG1GC"]
unix_args_file = "libraries/net/minecraftforge/forge/1.20.1-47.4.0/unix_args.txt"
windows_args_file = "libraries/net/minecraftforge/forge/1.20.1-47.4.0/win_args.txt"
args = ["nogui"]

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

Rootlet executes these as separate process arguments and adds the argument-file
`@` prefix itself. Pack-recommended JVM flags belong in `jvm_args`; a separate
`user_jvm_args.txt` is not required.

## Local instance configuration

After Create, Rootlet stores the complete normalized definition and machine-local
selections in `.rootlet/instance.json`. This file is the sole source used by
readiness checks, Start, and the Instance editor. A successful Start snapshots
the stop policy so an owned process can still be stopped if local JSON later
becomes unreadable. Editing or replacing `instance.toml` has no effect on an
initialized Instance.

The Instance page uses revision tokens to reject stale writes and permits changes
only while the process is offline. Quick Setup can create local configuration
without creating a portable manifest. **Creating an Instance is not running its
setup.** Before any setup/execution attempt, its provider, platform, versions,
launch method and targets remain editable through revision-guarded updates. Choosing a
different platform or method keeps compatible typed input and never prompts to
discard it.

Managed/Hook identity is sealed before setup executes, including failed setup
attempts that may have written files. External JAR/script/executable identity
is sealed at first execution, not by a no-op Prepare. A definite failure before
execution restores editability; an uncertain execution result remains sealed.
Names, memory, arguments and permitted runtime settings remain editable while
offline afterward. There is no reset, cleanup, used-instance platform switch,
or world conversion operation, and changing unused configuration never deletes
or converts existing root files.

The Java runtime selector is deliberately local and is never exported. `Auto`
chooses a compatible managed runtime first, then runtimes discovered through
`JAVA_HOME`, `PATH`, and common platform locations. An explicit managed or
system runtime ID remains in local JSON until deliberately changed.

Export always produces canonical portable TOML and excludes local runtime IDs,
Rootlet format metadata, RCON secrets, comments, and source formatting. Download
does not modify disk. Overwriting the managed-root `instance.toml` requires a
separate confirmation and rejects destination or local-configuration races.

If `.rootlet/instance.json` is malformed, Rootlet reports configuration
diagnostics, disables Start and configuration-dependent operations, and does not
fall back to `instance.toml` or repair the file automatically. Repair or delete
the local JSON manually, then reload. Stop remains available for a process that
Rootlet already owns because its successful-start snapshot is retained.

### Script and executable processes

Unix scripts use a constrained shebang resolver. Rootlet invokes the validated
`sh` or `bash` interpreter directly with the script path and arguments as
distinct argv entries; it never builds a `sh -c` command string. Candidate
discovery is deterministic, but Quick Setup always requires explicit selection.
Windows script targets survive import/export; executing them is not supported
yet.

```toml
schema_version = 1
name = "Script Pack"
kind = "generic-server"

[setup]
mode = "external"

[process.script]
unix = "run.sh"
windows = "run.bat"
args = ["--nogui"]

[process.stop]
method = "terminate"
timeout_seconds = 20
```

Executable definitions start a program directly without invoking a shell:

```toml
schema_version = 1
name = "Worker"
kind = "generic-server"

[setup]
mode = "external"

[process.exec]
command = "bin/server"
args = ["--config", "config/server.toml"]

[process.stop]
method = "stdin"
command = "stop"
timeout_seconds = 30
```

RCON can instead be configured entirely through `server.properties`:

```properties
enable-rcon=true
rcon.port=25575
rcon.password=change-me
```

The RCON password is excluded from instance summaries and portable exports.
The intentional operator-facing provider settings editor can read and replace
the full `server.properties` document, including credentials. Binding RCON to
localhost is recommended.

### Provider API

- `GET /api/v1/providers` lists supported kinds and public capabilities.
- `POST /api/v1/onboarding/describe` accepts partial draft parameters, returning
  provider-owned fields/options/diagnostics. It does not initialize, install,
  accept licenses, or start processes; the browser owns navigation order.
- `POST /api/v1/instance/bootstrap` explicitly adopts `root`, `upload`, or a
  structured `guided` draft, once only. An in-flight submission freezes switching.
- `PUT /api/v1/instance/draft` updates an already-created but unused Instance from
  a structured draft and expected revision. It revalidates provider parameters
  and adopted inputs without re-importing, installing or clearing root files.
- `GET/PUT /api/v1/instance/configuration` reads the public common configuration
  and performs revision-guarded configuration updates, never private-state
  writes. Identity changes are accepted only before setup/execution is used.
- `GET/PUT /api/v1/instance/provider` handles provider-owned operational settings
  with their own revision. `POST /api/v1/instance/actions` invokes only named,
  allowlisted actions of the stored provider, such as `accept-eula`.

The former Minecraft versions, `/api/v1/configuration`, and `/api/v1/setup/eula`
endpoints have been removed, without compatibility aliases. Java runtime,
Prepare, Start, Stop, console and log APIs retain their generic responsibilities.

Rootlet currently has no user authentication, so its HTTP listener is restricted
to loopback addresses. Use an authenticated reverse proxy or SSH port forwarding
instead of exposing the management API directly.
