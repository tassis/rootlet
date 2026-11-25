# Minecraft Script Launch Brief

## Goal

Support common modpack `run.sh` and `.bat` launchers without forcing Minecraft instances to use the generic custom-process driver.

## Context

- `minecraft-java` currently supports direct JAR and Java argument-file launches.
- Those launch modes let Rootlet select Java, validate versions, apply memory settings, and construct argv directly.
- Many modpack server distributions instead provide shell or batch launchers.
- The custom-process driver can invoke arbitrary executables, but it does not expose Minecraft-specific configuration, EULA, RCON, player, and readiness behavior.

This brief predates `2026-11-23-instance-manifest.md`. That later brief and the
subsequent planning decision supersede two details here:

- Rootlet persists confirmed script paths in `.rootlet/instance.json` and writes
  `instance.toml` only through explicit Export; confirmation never rewrites the
  portable source automatically.
- Schema v1 carries both Unix and Windows targets, but the first Rootlet delivery
  implements Unix script execution only. Windows targets still parse, normalize,
  preview, persist, and export; Windows execution reports a readiness blocker
  until explicit `cmd.exe` semantics are designed and implemented separately.

## Assumptions

- Modpack launch scripts are trusted content supplied by the instance owner.
- A launch script remains in the foreground and owns its Java process lifecycle.
- Minecraft stop behavior can continue to prefer RCON and fall back to stdin.
- A manifest may contain launchers for multiple platforms, but only the current platform must be runnable.

## Scope

- Add an explicit script process type with `kind = "minecraft-java"` as its domain hint.
- Support an explicit Unix shell script path and Windows batch script path.
- Allow a working directory and argument list without accepting an arbitrary shell command string.
- Resolve and display the actual platform-specific interpreter and argv.
- Keep Minecraft-specific readiness and capabilities available in script mode.
- Detect common launcher candidates during setup and ask the user to confirm one.
- Persist the confirmed launcher path in Rootlet local state; include it in `instance.toml` only on explicit Export.
- Attempt forced process-tree termination if graceful shutdown exceeds its deadline, and report best-effort cleanup limitations.

## Non-goals

- Parsing, editing, or rewriting modpack scripts.
- Having Rootlet control Java selection, memory, or JVM flags in script mode.
- Automatically executing the first script found in the instance root.
- Supporting arbitrary shell snippets.
- PowerShell support in the first iteration.
- Inferring successful Minecraft startup from script output.

## Constraints

- Script paths must remain inside the managed root and pass existing symlink-containment checks.
- Unix execution must not use `sh -c`; use a resolved interpreter and argv.
- Windows batch execution is outside the first Rootlet delivery; do not infer or partially implement `cmd.exe` semantics.
- Settings remain editable only while the instance is offline.
- Portable manifest import is read-only; Rootlet persists editable local state atomically in `.rootlet/instance.json`.
- Direct JAR and argument-file behavior must remain unchanged.

## Chosen Direction

Keep top-level `kind = "minecraft-java"` as a domain hint and use `[process.script]` as the process-construction method.

Script mode is pack-managed launch:

- The script owns Java, memory, and JVM arguments.
- Rootlet owns platform selection, process I/O, log capture, lifecycle state, graceful stop, best-effort timeout cleanup, and Minecraft-specific capabilities.
- The Instance editor replaces Java and memory controls with Unix script, Windows script, working directory, and script arguments.
- Quick Setup presents discovered candidates for confirmation rather than selecting or executing one automatically.

## Alternatives Considered

### Use the custom-process driver

Rejected because it drops Minecraft-specific configuration and readiness behavior for instances that are still Minecraft servers.

### Allow arbitrary commands in `minecraft-java`

Rejected because it blurs the direct-Java contract, introduces avoidable quoting and injection ambiguity, and makes resolved execution difficult to explain.

### Let Rootlet inject or rewrite Java settings

Rejected for the first iteration because modpack scripts use inconsistent Java and JVM configuration mechanisms. Script ownership gives the highest compatibility.

## Open Questions

- Which common script names and executable-file signals should discovery rank highest?
- Which supported shebang forms should candidate discovery recognize?
- What exact Windows `cmd.exe` quoting and `call` behavior should define `.bat` and `.cmd` execution?

## Next Step

Review the cross-platform process-tree and interpreter decisions, then write an implementation plan covering manifest schema, launch resolution, lifecycle cleanup, setup discovery, API types, and Instance UI changes.
