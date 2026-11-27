# Build-time Minecraft catalog

Rootlet embeds `internal/provider/minecraft/catalog-data.json` when present.
This generated file is ignored by Git. A clean checkout instead embeds the small
tracked `catalog-default.json`, a historical fallback. Ordinary `make build`
and `make test` do not refresh metadata. An invalid generated file does not
silently fall back to the default. Release generation and validation check that
the generated snapshot retains the default's exact version choices.

In an isolated release checkout:

```sh
make release-build
```

This refreshes and validates the catalog before building the binary. For a CD
matrix, run `make release-catalog` **once**, retain the resulting JSON and its
SHA-256, and transfer the same artifact to
`internal/provider/minecraft/catalog-data.json` in each build job. Verify its hash,
then run `make validate-catalog` and `make build` (or the corresponding target
platform Go build after building the frontend). Do not fetch separate catalogs
for different platform binaries. No release publication is performed here.

To inspect metadata without changing the embedded file:

```sh
make versions
go run ./cmd/version-report --minecraft 1.21.1
```

Both print formatted JSON; targeted reports are marked partial and cannot be
injected as a complete release catalog. Failed refreshes return nonzero and leave
the previous file intact. Do not continue a release using the historical file
after a failed refresh.

`platforms` contains exact versions ordered newest first: Fabric's stable flag
and unqualified numeric Maven candidates (not an official stability guarantee).
`previews` includes nonrecommended Fabric entries, including older formerly
recommended releases, and qualified NeoForge entries. They are not recommended
by default. `unmapped` records Maven versions the current adapters cannot map,
including qualified Forge and newer game-version naming unsupported by those
adapters. These are not selectable based on the catalog alone.

Version discovery does not prove installation compatibility. Prepare/Start still
resolve and verify artifacts against the existing policies and locked instance
authority. Existing saved instances and installer inputs are not rewritten.
