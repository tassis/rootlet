# Fabric installer fixture provenance

`provenance.json` and `real-output/` were captured from the official Fabric installer run described in the provenance record. Binary server and dependency JARs are not checked in. The sanitized manifest and loader metadata preserve the discovery inputs used by offline tests.

To reproduce the complete fixture:

1. Download the installer and `.sha256` URLs recorded in `provenance.json` and verify the digest.
2. Run the recorded invocation with the recorded Java major in a disposable directory.
3. Verify the server, launcher, loader, and intermediary identities against `provenance.json`.
4. Run `ROOTLET_LIVE_PROVIDER_TESTS=1 ROOTLET_FABRIC_FIXTURE_ROOT=/absolute/output go test ./internal/minecraft/managed -run TestLiveFabricInstallFixture -count=1 -v`.
5. Set `ROOTLET_JAVA_EXECUTABLE` as well and run `go test ./internal/minecraft -run TestLiveFabricStagedLaunchClosure -count=1 -v` to prove Rootlet's staged closure reaches the EULA stop.
