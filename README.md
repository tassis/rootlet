# Rootlet

A game server panel focused on fast Minecraft server deployment.
Ships as a single executable — download it, run it, and manage your server.

## Already have a modpack?

1. [Download Rootlet](https://github.com/tassis/rootlet/releases) for your operating system.
2. Place the executable in the root of your extracted Minecraft server pack.
3. Run Rootlet and open the address shown in the terminal.
4. Follow the panel to confirm the pack's launch settings and start the server.

## Starting from scratch?

1. Create an empty folder and place the Rootlet executable inside it.
2. Run Rootlet, open the panel, and create a Minecraft Instance.
3. Choose the Minecraft version and server type, then set the server name and memory.
4. Follow the setup steps, let Rootlet prepare the server, and start playing.

## Development

Requires Go 1.26.10+ and Node.js 22+.

```sh
make test
make build
./bin/rootlet
```
