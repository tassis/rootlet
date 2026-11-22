# Rootlet Agent Guidelines

## Frontend imports

- Use package import aliases for code that crosses directories.
- Use `#components/*` for files under `web/src/lib/components/`.
- Use `#lib/*` for shared frontend state, types, and utilities under `web/src/lib/`.
- Do not add authored source imports that traverse upward with `../`. Same-directory `./` imports are acceptable.
- Do not edit generated imports under `web/.svelte-kit/` or `web/dist/`; they are build output and are exempt from this rule.

## Svelte workflow

- Use the project Svelte MCP before making Svelte or SvelteKit changes: discover relevant documentation, read the applicable sections, then run `svelte-autofixer` on every changed Svelte file.
- Follow Svelte 5 runes and SvelteKit 3 filesystem routing conventions.
- Preserve the static SPA build in `web/dist` and the single-binary Go embedding contract.

## Verification

- Run `npm run check` and `npm run build` from `web/` after frontend changes.
- Run `go test ./...` after API, embedding, or backend changes.
- Run `make test` before considering cross-stack work complete.
