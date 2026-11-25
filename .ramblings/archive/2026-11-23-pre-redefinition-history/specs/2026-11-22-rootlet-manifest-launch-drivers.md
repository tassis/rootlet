# Rootlet Manifest and Launch Drivers Brief

> **Superseded:** This historical design was replaced by `.ramblings/briefs/2026-11-23-instance-manifest.md`. It does not describe the current runtime contract.

## Goal

Define a versioned `rootlet.toml` contract that server-pack authors can ship so a Rootlet binary placed in the pack root can start and manage the server without guessing a JAR name or wrapping the pack's launch scripts.

Keep process supervision generic while allowing each supported game type to own the meaning, validation, and UI representation of its launch parameters.

## Context

Rootlet currently assumes Minecraft Java Edition and constructs one fixed command shape:

```text
java -Xms... -Xmx... <extra args> -jar <jar> nogui
```

This does not represent modern Forge and NeoForge packs, which normally launch through generated Java argument files. Executing `run.sh` or `run.bat` would add an unnecessary wrapper and can prevent Rootlet from tracking the actual JVM PID, stdin, exit status, and crash lifecycle reliably.

Pack authors should be able to opt into Rootlet support by adding a manifest with known-good defaults and launch metadata. Rootlet should use the manifest as the primary contract rather than relying on heuristic discovery.

## Assumptions

- A Rootlet instance manages one long-running server process rooted in one directory.
- `rootlet.toml` is authored and distributed by the server-pack author.
- Rootlet's first built-in driver is `minecraft-java`.
- The supervisor can remain game-agnostic after a driver resolves its configuration into a concrete executable and argv.
- Forge and NeoForge generated `unix_args.txt` and `win_args.txt` files are loader artifacts, not user configuration, and can be referenced directly.
- User-specific overrides must survive pack updates and therefore do not belong in `rootlet.toml`.
- A valid Rootlet instance and selected driver exist conceptually before any game-server configuration becomes available.

## Scope

- Introduce a versioned `rootlet.toml` manifest at the managed root.
- Use `[service].type` to select the driver responsible for parsing and validating `[launch]`.
- Keep `[launch]` conceptually common but make its field schema driver-specific.
- Support Minecraft Java `jar` and `argfile` launch types first.
- Resolve Forge and NeoForge platform argument files without parsing or copying their contents.
- Keep JVM memory, recommended JVM flags, loader invocation, and server arguments in one `[launch]` table.
- Execute the resolved command directly through argv without a shell.
- Validate paths, files, memory values, platform compatibility, and Java major version before launch.
- Preserve a separate local override file for machine- and user-specific settings.
- Keep Minecraft-only behavior such as EULA, `server.properties`, RCON, players, and access control in the Minecraft driver or integration layer.
- Surface manifest identity, resolved launch method, validation failures, and editable driver-supported overrides in the Web UI.
- Make instance configuration the first-level UI concept and present game-server configuration only after the selected driver is valid.
- Build driver-specific navigation and readiness indicators from reported capabilities instead of hardcoding Minecraft modules in the application shell.

## Non-goals

- A generic `[[input]]` schema or universal form/template DSL.
- Parsing arbitrary shell command strings, pipes, redirects, or command chains.
- Treating `run.sh` or `run.bat` as the preferred launch mechanism.
- Parsing or reproducing Forge and NeoForge generated argument-file contents.
- Maintaining `user_jvm_args.txt` as a second user-editable configuration source.
- Managing multiple dependent processes or replacing systemd, Docker Compose, or a general workflow runner.
- Implementing additional game drivers in the first delivery.
- Defining backup, player-management, or world-management features in this work.

## Constraints

- Rootlet remains a portable single Go binary with the SvelteKit SPA embedded.
- The default managed root remains the current working directory.
- Launch paths supplied by the manifest must resolve safely within the managed root where applicable.
- Rootlet must retain the actual managed process PID, stdin, stdout, stderr, and exit status.
- Rootlet adds the Java argument-file `@` prefix; manifests store plain relative file paths.
- `jvm_args` are inserted before the JAR or argument file.
- `server_args` are inserted after the JAR or argument file.
- Pack manifests must not contain local absolute Java paths, RCON passwords, or other machine secrets.
- Platform selection must support Windows and Unix-like systems without shell-specific quoting.
- Unsupported manifest schema versions and unsupported driver launch types must fail with actionable errors rather than falling back silently.

## Chosen Direction

### Responsibility boundary

The generic supervisor receives only a resolved process specification:

```go
type LaunchSpec struct {
	Command string
	Args    []string
	Dir     string
	Env     []string
	Stop    StopSpec
	Ready   ReadySpec
}
```

The selected game driver owns:

- Decoding and validating its `[launch]` fields.
- Applying driver defaults and local overrides.
- Resolving the current platform's launch artifacts.
- Producing the final `LaunchSpec`.
- Describing editable settings and status for its Web UI integration.

The generic supervisor owns:

- Starting the process directly without a shell.
- Capturing logs and stdin.
- Tracking lifecycle, PID, exit state, and timeouts.
- Applying the resolved stop and readiness behavior.

### Manifest shape

The service metadata and driver selector are explicit:

```toml
schema_version = 1

[service]
name = "Traveler's Echoes"
version = "1.0.0"
type = "minecraft-java"
```

`name` is shown in the Web UI and falls back to the managed directory name. `version` is optional display metadata. `type` has runtime meaning because it selects the parser and integration behavior.

### Minecraft argfile launch

Forge and NeoForge packs use a flat `[launch]` table because every field contributes to command construction:

```toml
[launch]
type = "argfile"
java_version = 21
initial_memory = "2G"
maximum_memory = "6G"
jvm_args = [
  "-XX:+UseG1GC"
]
unix_args_file = "libraries/net/minecraftforge/forge/1.20.1-47.4.0/unix_args.txt"
windows_args_file = "libraries/net/minecraftforge/forge/1.20.1-47.4.0/win_args.txt"
server_args = ["nogui"]
```

On Unix, Rootlet resolves this as distinct argv values equivalent to:

```text
java -Xms2G -Xmx6G -XX:+UseG1GC @libraries/net/minecraftforge/forge/1.20.1-47.4.0/unix_args.txt nogui
```

`user_jvm_args.txt` is intentionally excluded. Pack-recommended JVM flags are stored in `jvm_args`, and local user changes are stored in Rootlet's override file. This leaves one source of truth for editable JVM settings.

### Minecraft JAR launch

Vanilla, Paper, and Fabric packs can use the same driver with a different launch type:

```toml
[launch]
type = "jar"
java_version = 17
initial_memory = "1G"
maximum_memory = "4G"
jar = "fabric-server-launch.jar"
jvm_args = []
server_args = ["nogui"]
```

Rootlet resolves this as distinct argv values equivalent to:

```text
java -Xms1G -Xmx4G -jar fabric-server-launch.jar nogui
```

### Manifest ownership

`rootlet.toml` is the sole source of instance launch configuration. The Instance page edits the selected driver's complete launch section directly, using revision checks, an offline write guard, and atomic replacement. Rootlet does not maintain a second machine-local launch override file.

### Future drivers

Future game types such as Factorio can define their own `[launch]` fields and compile them into the same `LaunchSpec`. The initial `custom` driver provides a direct-process escape hatch with `command`, ordered `args`, a root-contained `working_directory`, and a single-line stdin `stop_command`; it never invokes a shell.

### Instance-first UI architecture

The Web UI must reflect the runtime dependency order:

```text
Rootlet instance
  -> selected driver
    -> validated launch configuration
      -> managed server process
        -> game-specific server configuration
```

Core navigation is always available:

```text
INSTANCE
[Instance] [Console]
```

The `Instance` module owns the distributed manifest, local overrides, runtime selection, memory, resolved command preview, launch validation, and process readiness. `Console` remains a generic supervisor capability for process output and stdin.

Once `minecraft-java` is selected and valid, the driver contributes its own capability-based navigation:

```text
MINECRAFT
[Configuration] [Players]
[Access] [Worlds]
[Backups]
```

`Configuration` is the current Editor/Raw `server.properties` experience. It must not be labeled as instance or runtime setup. Backups remain driver-scoped initially because a reliable Minecraft backup needs game-aware save flushing.

Rootlet-wide application settings remain separate from both layers:

```text
ROOTLET
[Settings]
```

Driver modules are selected from capabilities reported by the backend rather than a frontend list that assumes Minecraft. A representative response shape is:

```json
{
  "driver": "minecraft-java",
  "capabilities": [
    "configuration",
    "players",
    "access",
    "worlds",
    "backups"
  ]
}
```

When `rootlet.toml` is missing or invalid, the Web UI must still load into `Instance`, show actionable validation errors, and disable launch-dependent actions. Driver-specific navigation remains hidden or unavailable until a driver and launch configuration resolve successfully.

Readiness is split by ownership. Core instance readiness covers manifest validity, driver availability, executable/runtime availability, launch-target availability, and resolved-command validity. Minecraft readiness covers EULA, `server.properties`, and RCON state. The application shell renders both sets without encoding Minecraft-specific checks itself.

The intended route semantics are:

```text
/instance       Rootlet manifest, overrides, launch and readiness
/console        Generic process console
/configuration  Driver-provided server configuration
/players        Driver-provided player management
/access         Driver-provided access control
/worlds         Driver-provided world management
/backups        Driver-aware backups
/settings       Rootlet application settings
```

The current `/server` page should become `Configuration`; it edits server configuration and is downstream of a valid instance rather than being the owner of runtime setup.

## Alternatives Considered

### Continue JAR discovery

Rejected as the primary contract. It cannot reliably represent modern Forge and NeoForge invocation and requires Rootlet to guess among unrelated JAR files.

### Execute pack scripts

Rejected as the preferred path. Scripts add platform-specific shell behavior and may spawn the actual server as a child, weakening lifecycle ownership.

### Generic command string

Rejected. Shell strings introduce quoting, injection, portability, and process-tracking problems. Rootlet should execute a command with an explicit argv array.

### Generic `[[input]]` declarations

Rejected. This creates a universal form and template DSL with weak game semantics. Each driver should define and validate its own parameter model.

### Copy Forge argument-file contents into the manifest

Rejected. Generated argument files contain loader-controlled classpath, module, and main-class details that should remain synchronized with the installed loader.

### Keep `user_jvm_args.txt`

Rejected. It duplicates memory and JVM settings already represented by Rootlet and creates multiple editable sources of truth.

## Open Questions

- What duration syntax and defaults should be used for stop and readiness timeouts?
- Should readiness be fully driver-owned in the first version, or should the root manifest expose an optional override?
- Is a generic `process` driver part of the first public manifest version or deferred until a second concrete game driver exists?

## Next Step

Write an implementation plan that maps the manifest parser, driver boundary, supervisor extraction, configuration API, Web UI launch settings, compatibility decision, and verification fixtures onto the existing Go and SvelteKit codebase.
