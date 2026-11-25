# Readiness-Guided Setup Brief

## Goal

Turn the existing readiness checks and setup actions into one discoverable, sequential setup flow without adding a second configuration model or a separate wizard state machine.

## Context

- Rootlet already reports local configuration, launch, `server.properties`, EULA, and RCON readiness.
- Existing readiness actions open instance configuration, manifest import, Quick Setup, EULA acceptance, and RCON setup.
- Users can resolve each check today, but must discover and sequence the actions themselves.
- `.rootlet/instance.json` remains the sole launch-definition authority. `instance.toml` remains an explicit import/export format.
- Backend and frontend currently block Start on invalid local configuration or unresolved launch only. An unaccepted Minecraft EULA is visible but does not block Start, so Minecraft may start and immediately exit.

## Assumptions

- The primary setup goal is the shortest understandable path from an unpacked server or modpack to a successful first start.
- Setup remains useful for experienced operators but must not interrupt an already configured server.
- Readiness remains the source of truth for completed, unresolved, optional, and inapplicable checks.
- Existing revision guards, offline mutation rules, transaction locking, and malformed-local-state recovery remain authoritative.
- Minecraft-specific steps apply only when the normalized instance kind supports them. Generic processes keep their existing launch behavior.

## Scope

- Add an explicit Start setup or Continue setup trigger to the readiness experience.
- Guide the user through the next unresolved readiness action in sequence.
- Re-evaluate readiness after every successful action instead of persisting duplicate step completion state.
- Distinguish required, recommended, optional, and recovery-only checks.
- Require EULA acceptance before starting a Minecraft server.
- Let a missing `server.properties` file use Minecraft defaults or be configured before first start.
- Keep RCON optional.
- Finish the flow with a reviewed preflight state and an explicit Start action.
- Preserve direct access to all existing configuration pages and dialogs outside setup mode.

## Non-goals

- Adding a dedicated `/setup` route or full-screen wizard.
- Adding a backend setup session.
- Persisting a second copy of readiness or wizard progress.
- Automatically importing `instance.toml`, accepting the EULA, changing server properties, or starting the server.
- Treating RCON as a launch requirement.
- Requiring users to configure every `server.properties` field.
- Repairing malformed `.rootlet/instance.json` automatically.
- Adding whitelist, operator, ban, backup, update, or maintenance workflows in this feature.

## Constraints

- The root layout's existing instance snapshot and server context remain the shared frontend state.
- Setup actions must reuse the existing import, instance configuration, Quick Setup, EULA, server settings, and lifecycle APIs.
- Import and local configuration mutations retain explicit confirmation, revision checks, and offline-only rules.
- A malformed local configuration must enter the existing recovery experience without falling back to `instance.toml` or entering normal setup sequencing.
- Stop must remain available for a Rootlet-owned process even if the current configuration later becomes invalid.
- Setup guidance must not hide diagnostics or replace specific readiness actions with generic failure messages.
- Optional or inapplicable checks must never prevent flow completion or Start.

## Chosen Direction

Use the existing readiness surface as a lightweight setup orchestrator.

### Entry behavior

- When local configuration is absent, emphasize and initially expand readiness with a primary **Start setup** action.
- When required checks are unresolved, show **Continue setup**.
- When local configuration is malformed, show the existing configuration recovery action instead of setup progression.
- When all required checks are ready, remove the setup CTA and retain normal readiness details.
- Do not automatically reopen setup merely because a configured server is offline.

### Setup sequence

The flow selects the first relevant unresolved stage after each readiness refresh:

1. **Configuration**
   - Offer explicit manifest import when `instance.toml` is available.
   - Otherwise open local instance configuration.
2. **Launch**
   - Resolve Java, JAR, argument-file, script, executable, working-directory, or argv problems through existing configuration actions.
3. **Server defaults**
   - For Minecraft, offer Quick Setup when `server.properties` is absent.
   - Permit the user to continue with generated defaults.
4. **EULA**
   - Require explicit acceptance for Minecraft before Start becomes available.
5. **Optional integrations**
   - Offer RCON setup without blocking completion.
6. **Preflight and Start**
   - Summarize required, recommended, optional, and inapplicable checks.
   - Start only after explicit user action.

### Progression behavior

- Entering setup mode is explicit through Start setup or Continue setup.
- Completing an action refreshes the authoritative instance snapshot.
- While setup mode remains active, the readiness surface identifies the next action and keeps it prominent.
- Navigation, cancellation, or reload may leave setup mode without losing real progress because completion is derived from readiness.
- No action is silently executed while advancing the guide.

### Readiness semantics

The setup presentation needs stable semantics equivalent to:

- **Required**: blocks setup completion and Start.
- **Recommended**: shown in setup but can be skipped.
- **Optional**: available without affecting completion.
- **Recovery**: requires explicit repair and does not participate in normal progression.
- **Inapplicable**: omitted or visibly skipped for the current process kind.

The contract may represent these semantics with explicit metadata or a stable frontend mapping, but it must not infer them from localized labels or free-form detail text.

For Minecraft, required Start conditions are:

- valid local instance configuration;
- resolved launch readiness; and
- accepted EULA.

Missing `server.properties` and inactive or blocked RCON do not block Start. Generic process kinds do not acquire a Minecraft EULA requirement.

## Alternatives Considered

### Dedicated `/setup` wizard

Rejected for the initial version. It would provide a stronger visual journey but risks duplicating route orchestration, component-local drafts, revision handling, and readiness state already owned by the root layout and existing pages.

### Readiness as a passive checklist

Rejected. It preserves the current implementation but leaves sequencing and discovery to the user, which does not sufficiently reduce time to first successful start.

### Require all server settings before Start

Rejected. Minecraft can generate valid defaults, and forcing choices such as port, online mode, or RCON adds friction without making launch intrinsically safer.

### Keep EULA advisory only

Rejected. Starting with an unaccepted EULA predictably produces a failed first-run experience. The EULA is a meaningful Minecraft launch prerequisite, unlike optional server customization.

## Open Questions

- Should advancing to the next action happen automatically after a successful save, or should the readiness surface present an explicit Next action?
- Should skipped recommended steps remain visibly marked as skipped during the current setup session, or simply remain recommended in readiness?
- Should the final first-start experience wait only for process start, or for a stronger Minecraft-ready signal when one is available?

## Next Step

Write an implementation plan grounded in the existing root-layout readiness dispatcher, shared server context, Quick Setup dialog, instance configuration route, backend Start guard, and their current tests.
