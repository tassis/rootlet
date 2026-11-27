package managed

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/server"
)

const (
	forgeMavenRoot         = "https://maven.minecraftforge.net/net/minecraftforge/forge/"
	forgeArtifactIDPrefix  = "forge-installer:v1:"
	forgeArgumentFileLimit = 8 << 20
)

type ForgeSnapshot struct {
	Minecraft  string `json:"minecraft"`
	Version    string `json:"version"`
	Coordinate string `json:"coordinate"`
	URL        string `json:"url"`
	SHA1       string `json:"sha1"`
	JavaMajor  int    `json:"javaMajor"`
	Schema     int    `json:"schema"`
}

type ForgeLaunch struct {
	UnixArgsFile    string
	WindowsArgsFile string
	Fingerprint     string
}

type forgeCoordinate struct {
	Version      string
	Coordinate   string
	InstallerURL string
}

type ForgeAdapter struct{}

func (ForgeAdapter) Resolve(ctx context.Context, acquirer *Acquirer, request ResolveRequest) (Resolution, error) {
	coordinate, err := forgeCoordinateFor(request.MinecraftVersion, request.PlatformVersion)
	if err != nil {
		return Resolution{}, err
	}
	if request.InstallerInput.Source == "bundled" {
		if request.InstallerInput.Path == nil || request.InstallerInput.SHA256 == nil || request.JavaMinimum == nil || *request.JavaMinimum <= 0 {
			return Resolution{}, &PolicyError{Message: "bundled Forge setup requires an adopted installer path, SHA-256, and exact Java minimum"}
		}
		integrity := Integrity{Algorithm: IntegritySHA256, Value: *request.InstallerInput.SHA256}
		if err := validateIntegrity(integrity); err != nil {
			return Resolution{}, err
		}
		major := *request.JavaMinimum
		resolution := Resolution{State: request.Expected, JavaMajor: &major, Minecraft: request.MinecraftVersion, Platform: request.PlatformVersion}
		if !request.Completed {
			resolution.Installer = &ResolvedInstaller{Source: "bundled", Path: *request.InstallerInput.Path, Integrity: integrity}
		}
		return resolution, nil
	}
	if request.InstallerInput.Source != "provider" {
		return Resolution{}, &PolicyError{Message: "Forge installer source must be provider or bundled"}
	}
	if acquirer == nil {
		return Resolution{}, errors.New("Forge provider acquirer is not configured")
	}
	var snapshot ForgeSnapshot
	if request.Locked != nil {
		snapshot, err = DecodeForgeArtifactID(request.Locked.ID)
		if err != nil {
			return Resolution{}, err
		}
		if err := validateForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
			return Resolution{}, err
		}
		if err := validateLockedForgeArtifact(snapshot, *request.Locked); err != nil {
			return Resolution{}, err
		}
		if request.Completed {
			major := snapshot.JavaMajor
			return Resolution{
				Acquisition: Acquisition{Artifact: *request.Locked, State: request.Expected, LockReused: true},
				State:       request.Expected, JavaMajor: &major, Minecraft: request.MinecraftVersion, Platform: request.PlatformVersion,
			}, nil
		}
	}
	acquisition, err := acquirer.AcquireValidated(ctx, request.Expected, request.Locked, func(ctx context.Context) (Artifact, error) {
		resolved, artifact, resolveErr := resolveForgeArtifact(ctx, acquirer.HTTP, request, coordinate)
		if resolveErr == nil {
			snapshot = resolved
		}
		return artifact, resolveErr
	}, func(candidate Artifact) error {
		candidateSnapshot, err := DecodeForgeArtifactID(candidate.ID)
		if err != nil {
			return err
		}
		return validateLockedForgeArtifact(candidateSnapshot, candidate)
	})
	if err != nil {
		return Resolution{}, err
	}
	if snapshot.Schema == 0 {
		snapshot, err = DecodeForgeArtifactID(acquisition.Artifact.ID)
		if err != nil {
			return Resolution{}, err
		}
	}
	if err := validateForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return Resolution{}, err
	}
	if err := validateLockedForgeArtifact(snapshot, acquisition.Artifact); err != nil {
		return Resolution{}, err
	}
	major := snapshot.JavaMajor
	return Resolution{
		Acquisition: acquisition,
		State:       acquisition.State,
		JavaMajor:   &major,
		Installer:   &ResolvedInstaller{Source: "provider", Path: acquisition.CachePath, Integrity: acquisition.Artifact.Integrity},
		Minecraft:   request.MinecraftVersion,
		Platform:    request.PlatformVersion,
	}, nil
}

func (ForgeAdapter) Prepare(ctx context.Context, resolution Resolution, request PrepareRequest) (rootletinstance.GeneratedLaunch, error) {
	snapshot, err := forgeResolutionSnapshot(resolution)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if resolution.Installer == nil {
		launch, err := InspectForgeLaunch(request.Root, snapshot)
		if err != nil {
			return rootletinstance.GeneratedLaunch{}, err
		}
		return forgeGeneratedLaunch(launch), nil
	}
	if request.JavaExecutable == "" || request.InstallerPath == "" || request.Run == nil {
		return rootletinstance.GeneratedLaunch{}, errors.New("Forge preparation requires a staged installer, Java executable, and command runner")
	}
	paths := forgeLaunchPaths(snapshot.Version)
	if err := validateForgeInstallerWorkspace(request.Root); err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if err := clearForgeCandidateOutputs(request.Root, paths); err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressRunning, Action: "Running verified Forge installer"})
	if err := request.Run(ctx, request.JavaExecutable, []string{"-jar", request.InstallerPath, "--installServer"}, request.Root); err != nil {
		return rootletinstance.GeneratedLaunch{}, &ExternalError{Operation: "run verified Forge installer", Err: err}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressCompleted, Action: "Verified Forge installer completed"})
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressRunning, Action: "Validating Forge argument files"})
	launch, err := InspectForgeLaunch(request.Root, snapshot)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressCompleted, Action: "Validated Forge argument files"})
	return forgeGeneratedLaunch(launch), nil
}

func (ForgeAdapter) LockedJavaMajor(artifact Artifact, request ResolveRequest) (*int, error) {
	snapshot, err := DecodeForgeArtifactID(artifact.ID)
	if err != nil {
		return nil, err
	}
	if err := validateForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return nil, err
	}
	major := snapshot.JavaMajor
	return &major, nil
}

func resolveForgeArtifact(ctx context.Context, transport *HTTP, request ResolveRequest, coordinate forgeCoordinate) (ForgeSnapshot, Artifact, error) {
	if transport == nil {
		return ForgeSnapshot{}, Artifact{}, errors.New("Forge HTTP transport is not configured")
	}
	digestDocument, err := transport.Text(ctx, coordinate.InstallerURL+".sha1")
	if err != nil {
		return ForgeSnapshot{}, Artifact{}, fmt.Errorf("resolve Forge installer SHA-1: %w", err)
	}
	if digestDocument.FinalURL != coordinate.InstallerURL+".sha1" {
		return ForgeSnapshot{}, Artifact{}, &PolicyError{Message: "Forge installer SHA-1 sidecar redirected away from its exact coordinate"}
	}
	digest, err := parseForgeSHA1Sidecar(digestDocument.Data)
	if err != nil {
		return ForgeSnapshot{}, Artifact{}, err
	}
	vanilla, err := (Mojang{HTTP: transport}).ResolveVanilla(ctx, request.MinecraftVersion)
	if err != nil {
		return ForgeSnapshot{}, Artifact{}, fmt.Errorf("resolve Forge base-server Java requirement: %w", err)
	}
	if vanilla.JavaMajor == nil || *vanilla.JavaMajor <= 0 {
		return ForgeSnapshot{}, Artifact{}, &PolicyError{Message: "Mojang metadata did not produce a positive Java requirement for Forge"}
	}
	javaMajor := *vanilla.JavaMajor
	if request.JavaMinimum != nil && *request.JavaMinimum > javaMajor {
		javaMajor = *request.JavaMinimum
	}
	snapshot := ForgeSnapshot{
		Minecraft: request.MinecraftVersion, Version: request.PlatformVersion, Coordinate: coordinate.Coordinate,
		URL: coordinate.InstallerURL, SHA1: digest, JavaMajor: javaMajor, Schema: 1,
	}
	id, err := EncodeForgeArtifactID(snapshot)
	if err != nil {
		return ForgeSnapshot{}, Artifact{}, err
	}
	artifact := Artifact{ID: id, URL: coordinate.InstallerURL, Integrity: Integrity{Algorithm: IntegritySHA1, Value: digest}}
	if err := ValidateProviderArtifact(artifact); err != nil {
		return ForgeSnapshot{}, Artifact{}, &PolicyError{Message: err.Error()}
	}
	return snapshot, artifact, nil
}

func forgeCoordinateFor(minecraftVersion, forgeVersion string) (forgeCoordinate, error) {
	if !forgeMinecraftSupportsArgfiles(minecraftVersion) || !validProviderVersion(forgeVersion) {
		return forgeCoordinate{}, &PolicyError{Message: "Forge requires exact supported Minecraft and platform versions"}
	}
	prefix := minecraftVersion + "-"
	if !strings.HasPrefix(forgeVersion, prefix) || !validNumericForgeBuild(strings.TrimPrefix(forgeVersion, prefix)) {
		return forgeCoordinate{}, &PolicyError{Message: fmt.Sprintf("Forge version %q is not compatible with Minecraft %q", forgeVersion, minecraftVersion)}
	}
	installer := "forge-" + forgeVersion + "-installer.jar"
	return forgeCoordinate{
		Version:      forgeVersion,
		Coordinate:   "net.minecraftforge:forge:" + forgeVersion,
		InstallerURL: forgeMavenRoot + url.PathEscape(forgeVersion) + "/" + url.PathEscape(installer),
	}, nil
}

func forgeMinecraftSupportsArgfiles(version string) bool {
	if !validNumericMinecraftVersion(version) {
		return false
	}
	parts := strings.Split(version, ".")
	return len(parts[1]) > 2 || (len(parts[1]) == 2 && parts[1] >= "17")
}

// SupportsForgeGame reports the existing managed adapter's game-version scope.
func SupportsForgeGame(version string) bool { return forgeMinecraftSupportsArgfiles(version) }

func validNumericMinecraftVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) < 2 || len(parts) > 3 || parts[0] != "1" || !validProviderVersion(version) {
		return false
	}
	for _, part := range parts {
		if !canonicalDecimal(part) {
			return false
		}
	}
	return true
}

func validNumericForgeBuild(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) < 3 || len(parts) > 6 {
		return false
	}
	for _, part := range parts {
		if !canonicalDecimal(part) {
			return false
		}
	}
	return true
}

func canonicalDecimal(value string) bool {
	if value == "" || len(value) > 9 || (len(value) > 1 && value[0] == '0') {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func parseForgeSHA1Sidecar(data []byte) (string, error) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 || !validDigestString(fields[0], sha1.Size) {
		return "", &PolicyError{Message: "Forge installer SHA-1 sidecar is invalid"}
	}
	return fields[0], nil
}

func EncodeForgeArtifactID(snapshot ForgeSnapshot) (string, error) {
	if err := validateForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return "", err
	}
	if snapshot.URL == "" || snapshot.SHA1 == "" {
		return "", &PolicyError{Message: "Forge provider artifact snapshot has no locked URL or SHA-1"}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	return forgeArtifactIDPrefix + base64.RawURLEncoding.EncodeToString(data), nil
}

func DecodeForgeArtifactID(id string) (ForgeSnapshot, error) {
	if !strings.HasPrefix(id, forgeArtifactIDPrefix) {
		return ForgeSnapshot{}, &PolicyError{Message: "locked Forge artifact ID has an unsupported schema"}
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, forgeArtifactIDPrefix))
	if err != nil {
		return ForgeSnapshot{}, &PolicyError{Message: "locked Forge artifact ID is malformed"}
	}
	var snapshot ForgeSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ForgeSnapshot{}, &PolicyError{Message: "locked Forge artifact snapshot is malformed"}
	}
	if err := validateForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return ForgeSnapshot{}, err
	}
	if snapshot.URL == "" || snapshot.SHA1 == "" {
		return ForgeSnapshot{}, &PolicyError{Message: "locked Forge artifact snapshot has no URL or SHA-1"}
	}
	return snapshot, nil
}

func validateForgeSnapshot(snapshot ForgeSnapshot, minecraftVersion, forgeVersion string) error {
	coordinate, err := forgeCoordinateFor(minecraftVersion, forgeVersion)
	if err != nil {
		return err
	}
	identityValid := snapshot.URL == "" && snapshot.SHA1 == ""
	if snapshot.URL == coordinate.InstallerURL && validDigestString(snapshot.SHA1, sha1.Size) {
		identityValid = true
	}
	if snapshot.Schema != 1 || snapshot.Minecraft != minecraftVersion || snapshot.Version != forgeVersion || snapshot.Coordinate != coordinate.Coordinate || !identityValid || snapshot.JavaMajor <= 0 {
		return &PolicyError{Message: "locked Forge artifact snapshot does not match the exact declaration"}
	}
	return nil
}

func validateLockedForgeArtifact(snapshot ForgeSnapshot, artifact Artifact) error {
	if artifact.URL != snapshot.URL || artifact.Integrity.Algorithm != IntegritySHA1 || artifact.Integrity.Value != snapshot.SHA1 {
		return &PolicyError{Message: "locked Forge artifact URL or SHA-1 does not match its immutable snapshot"}
	}
	return nil
}

func forgeResolutionSnapshot(resolution Resolution) (ForgeSnapshot, error) {
	if resolution.Acquisition.Artifact.ID != "" {
		return DecodeForgeArtifactID(resolution.Acquisition.Artifact.ID)
	}
	if resolution.JavaMajor == nil || *resolution.JavaMajor <= 0 {
		return ForgeSnapshot{}, &PolicyError{Message: "bundled Forge resolution has no Java requirement"}
	}
	return NewForgeDeclaredSnapshot(resolution.Minecraft, resolution.Platform, *resolution.JavaMajor)
}

func NewForgeDeclaredSnapshot(minecraftVersion, forgeVersion string, javaMajor int) (ForgeSnapshot, error) {
	coordinate, err := forgeCoordinateFor(minecraftVersion, forgeVersion)
	if err != nil {
		return ForgeSnapshot{}, err
	}
	if javaMajor <= 0 {
		return ForgeSnapshot{}, &PolicyError{Message: "Forge declaration has no positive Java requirement"}
	}
	return ForgeSnapshot{Minecraft: minecraftVersion, Version: forgeVersion, Coordinate: coordinate.Coordinate, JavaMajor: javaMajor, Schema: 1}, nil
}

func InspectForgeLaunch(rootPath string, snapshot ForgeSnapshot) (ForgeLaunch, error) {
	if err := validateForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return ForgeLaunch{}, err
	}
	launch := forgeLaunchPaths(snapshot.Version)
	fingerprint, complete, err := snapshotForgeOutputs(rootPath, launch)
	if err != nil {
		return ForgeLaunch{}, err
	}
	if !complete {
		return ForgeLaunch{}, &PolicyError{Message: "Forge installer did not produce both coordinate-owned argument files"}
	}
	launch.Fingerprint = fingerprint
	return launch, nil
}

func forgeLaunchPaths(version string) ForgeLaunch {
	base := filepath.ToSlash(filepath.Join("libraries", "net", "minecraftforge", "forge", version))
	return ForgeLaunch{UnixArgsFile: base + "/unix_args.txt", WindowsArgsFile: base + "/win_args.txt"}
}

func validateForgeInstallerWorkspace(rootPath string) error {
	if err := validateForgeLinkSupport(); err != nil {
		return &PolicyError{Message: err.Error()}
	}
	rootInfo, err := os.Lstat(rootPath)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return &PolicyError{Message: "Forge Instance root must be a real directory"}
	}
	for _, name := range []string{"run.sh", "run.bat", "user_jvm_args.txt"} {
		info, err := os.Lstat(filepath.Join(rootPath, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return &PolicyError{Message: fmt.Sprintf("Forge installer output candidate %q is unsafe", name)}
		}
		multiple, err := forgeHasMultipleLinks(filepath.Join(rootPath, name), info)
		if err != nil || multiple {
			return &PolicyError{Message: fmt.Sprintf("Forge installer output candidate %q has unsafe link identity", name)}
		}
	}
	libraries := filepath.Join(rootPath, "libraries")
	info, err := os.Lstat(libraries)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return &PolicyError{Message: "Forge installer libraries path is unsafe"}
	}
	return filepath.WalkDir(libraries, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return &PolicyError{Message: fmt.Sprintf("inspect Forge installer workspace %q: %v", path, walkErr)}
		}
		entryInfo, err := os.Lstat(path)
		if err != nil || entryInfo.Mode()&os.ModeSymlink != 0 || (!entryInfo.IsDir() && !entryInfo.Mode().IsRegular()) {
			return &PolicyError{Message: fmt.Sprintf("Forge installer workspace entry %q is unsafe", path)}
		}
		if entryInfo.Mode().IsRegular() {
			multiple, err := forgeHasMultipleLinks(path, entryInfo)
			if err != nil || multiple {
				return &PolicyError{Message: fmt.Sprintf("Forge installer workspace entry %q has unsafe link identity", path)}
			}
		}
		return nil
	})
}

func clearForgeCandidateOutputs(rootPath string, launch ForgeLaunch) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return fmt.Errorf("open Forge Instance root: %w", err)
	}
	defer root.Close()
	for _, portable := range []string{launch.UnixArgsFile, launch.WindowsArgsFile} {
		path := filepath.FromSlash(portable)
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return &PolicyError{Message: fmt.Sprintf("Forge argument file %q cannot be safely replaced", portable)}
		}
		if err := root.Remove(path); err != nil {
			return fmt.Errorf("remove stale Forge argument file %q: %w", portable, err)
		}
	}
	return nil
}

func snapshotForgeOutputs(rootPath string, launch ForgeLaunch) (string, bool, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return "", false, fmt.Errorf("open Forge Instance root: %w", err)
	}
	defer root.Close()
	hasher := sha256.New()
	complete := true
	for _, portable := range []string{launch.UnixArgsFile, launch.WindowsArgsFile} {
		exists, err := fingerprintForgeOutputFile(root, portable, hasher)
		if err != nil {
			return "", false, err
		}
		if !exists {
			complete = false
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), complete, nil
}

func fingerprintForgeOutputFile(root *os.Root, portable string, hasher hash.Hash) (bool, error) {
	rootPath := filepath.FromSlash(portable)
	parts := strings.Split(portable, "/")
	prefix := ""
	for _, part := range parts[:len(parts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			_, _ = io.WriteString(hasher, portable+"\x00missing\x00")
			return false, nil
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q has an unsafe parent directory", portable)}
		}
	}
	declared, err := root.Lstat(rootPath)
	if errors.Is(err, os.ErrNotExist) {
		_, _ = io.WriteString(hasher, portable+"\x00missing\x00")
		return false, nil
	}
	if err != nil || !declared.Mode().IsRegular() || declared.Mode()&os.ModeSymlink != 0 {
		return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q is not a regular file", portable)}
	}
	if declared.Size() == 0 {
		return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q is empty", portable)}
	}
	file, err := root.Open(rootPath)
	if err != nil {
		return false, &PolicyError{Message: fmt.Sprintf("open Forge argument file %q: %v", portable, err)}
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(declared, opened) {
		file.Close()
		return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q changed while it was opened", portable)}
	}
	_, _ = io.WriteString(hasher, portable+"\x00")
	written, copyErr := io.Copy(hasher, io.LimitReader(file, forgeArgumentFileLimit+1))
	openedAfter, statErr := file.Stat()
	closeErr := file.Close()
	if copyErr != nil || statErr != nil || closeErr != nil {
		return false, errors.Join(copyErr, statErr, closeErr)
	}
	if written > forgeArgumentFileLimit {
		return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q exceeds the 8 MiB limit", portable)}
	}
	current, err := root.Lstat(rootPath)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !sameForgeFileState(opened, openedAfter) || !sameForgeFileState(openedAfter, current) {
		return false, &PolicyError{Message: fmt.Sprintf("Forge argument file %q changed while it was read", portable)}
	}
	_, _ = io.WriteString(hasher, "\x00")
	return true, nil
}

func sameForgeFileState(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}

func forgeGeneratedLaunch(launch ForgeLaunch) rootletinstance.GeneratedLaunch {
	unix, windows := launch.UnixArgsFile, launch.WindowsArgsFile
	return rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeArgfile, UnixArgsFile: &unix, WindowsArgsFile: &windows}
}
