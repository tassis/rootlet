# NeoForge installer provenance

This directory records official current and historical installer runs captured on
2026-11-25. Rootlet does not redistribute or parse generated launch scripts,
argument-file contents, or transitive libraries.

For each run, the installer was downloaded from the exact URL in
`provenance.json`, verified against its published SHA-256 sidecar, and executed
from an empty disposable directory as direct argv:

```text
java -jar <installer>.jar --installServer
```

Both runs completed successfully and produced the coordinate-owned paths recorded
in `provenance.json`. Those paths, not `run.sh`, `run.bat`, or
`user_jvm_args.txt`, form Rootlet's managed launch contract.
