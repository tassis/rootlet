# Rootlet

Rootlet is a portable Minecraft server management web UI. Put the compiled
binary in a server or modpack root, run it, and open the local URL printed in
the terminal.

The application uses Go, Chi, Huma, TypeScript, and SvelteKit. The production
frontend is embedded in the Go binary, so no runtime assets or Node.js install
are required.

## Development

Requirements:

- Go 1.26.10 or newer
- Node.js 22 or newer
- Java available on `PATH`, configured explicitly, or installed under
  `.rootlet/runtime/java` when starting a Minecraft server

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

API documentation is available at `/docs` while Rootlet is running.

## Current scope

- Detects server JARs, `server.properties`, and EULA state
- Starts and stops the server process
- Streams server output through an incremental cursor API
- Uses RCON for live status, player lists, commands, and graceful shutdown when
  enabled, with stdin fallback for a server started by Rootlet
- Edits common `server.properties` values through an explained Editor or the
  complete UTF-8 file through Raw mode, with stale-write protection
- Serves the responsive three-column management UI from one binary

The web UI uses route-based modules such as `/console` and `/server`. Runtime
and player state are polled independently from low-frequency server metadata,
while `/api/v1/server/logs?after=<cursor>` returns only new console lines.

## Server runtime configuration

Rootlet reads optional runtime settings from `.rootlet/config.json` in the
managed server root:

```json
{
  "jar": "server.jar",
  "java": ".rootlet/runtime/java/bin/java",
  "initialMemory": "1G",
  "maxMemory": "2G",
  "extraArgs": [],
  "rconAddress": "127.0.0.1:25575",
  "rconPassword": "change-me",
  "stopTimeoutSeconds": 30
}
```

Settings omitted from this file use their defaults. If `java` is omitted,
Rootlet prefers `.rootlet/runtime/java/bin/java`, then
`runtime/java/bin/java`, then Java from `PATH`.

RCON can instead be configured entirely through `server.properties`:

```properties
enable-rcon=true
rcon.port=25575
rcon.password=change-me
```

The RCON password remains server-side and is never included in the overview
API. Binding RCON to localhost is recommended.

Rootlet currently has no user authentication, so its HTTP listener is restricted
to loopback addresses. Use an authenticated reverse proxy or SSH port forwarding
instead of exposing the management API directly.
