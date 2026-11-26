# Forge installer provenance

This directory records a real official Forge server installation captured on
2026-11-25. The installer was downloaded from the exact URL in
`provenance.json`, verified against its published SHA-1 sidecar and an
independently computed SHA-256, then executed from an empty disposable
directory as direct argv:

```text
java -jar forge-1.20.1-47.2.0-installer.jar --installServer
```

The sanitized tree retains only the coordinate-owned Unix and Windows argument
files plus decoy launcher files. Argument-file contents are intentionally
opaque placeholders: Rootlet validates their exact paths and filesystem safety,
but does not parse or redistribute Forge-owned launch arguments or libraries.
