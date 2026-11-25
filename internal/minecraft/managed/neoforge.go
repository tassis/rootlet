package managed

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const (
	neoForgeMavenRoot        = "https://maven.neoforged.net/releases/net/neoforged/"
	neoForgeArtifactIDPrefix = "neoforge-installer:v1:"
	neoForgeArgfileLimit     = 8 << 20
)

type NeoForgeSnapshot struct {
	Minecraft  string `json:"minecraft"`
	Version    string `json:"version"`
	Coordinate string `json:"coordinate"`
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	JavaMajor  int    `json:"javaMajor"`
	Schema     int    `json:"schema"`
}

type NeoForgeLaunch struct {
	UnixArgsFile    string
	WindowsArgsFile string
}

type neoForgeCoordinate struct {
	Artifact     string
	Version      string
	Coordinate   string
	MetadataURL  string
	InstallerURL string
}

type NeoForgeAdapter struct{}

func (NeoForgeAdapter) Resolve(ctx context.Context, acquirer *Acquirer, request ResolveRequest) (Resolution, error) {
	coordinate, err := neoForgeCoordinateFor(request.MinecraftVersion, request.PlatformVersion)
	if err != nil {
		return Resolution{}, err
	}
	if request.InstallerInput.Source == "bundled" {
		if request.InstallerInput.Path == nil || request.InstallerInput.SHA256 == nil || request.JavaMinimum == nil || *request.JavaMinimum <= 0 {
			return Resolution{}, &PolicyError{Message: "bundled NeoForge setup requires an adopted installer path, SHA-256, and exact Java minimum"}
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
		return Resolution{}, &PolicyError{Message: "NeoForge installer source must be provider or bundled"}
	}
	if acquirer == nil {
		return Resolution{}, errors.New("NeoForge provider acquirer is not configured")
	}
	var snapshot NeoForgeSnapshot
	if request.Locked != nil {
		snapshot, err = DecodeNeoForgeArtifactID(request.Locked.ID)
		if err != nil {
			return Resolution{}, err
		}
		if err := validateNeoForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
			return Resolution{}, err
		}
		if err := validateLockedNeoForgeArtifact(snapshot, *request.Locked); err != nil {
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
		resolved, artifact, resolveErr := resolveNeoForgeArtifact(ctx, acquirer.HTTP, request, coordinate)
		if resolveErr == nil {
			snapshot = resolved
		}
		return artifact, resolveErr
	}, func(candidate Artifact) error {
		candidateSnapshot, err := DecodeNeoForgeArtifactID(candidate.ID)
		if err != nil {
			return err
		}
		return validateLockedNeoForgeArtifact(candidateSnapshot, candidate)
	})
	if err != nil {
		return Resolution{}, err
	}
	if snapshot.Schema == 0 {
		snapshot, err = DecodeNeoForgeArtifactID(acquisition.Artifact.ID)
		if err != nil {
			return Resolution{}, err
		}
	}
	if err := validateNeoForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return Resolution{}, err
	}
	if err := validateLockedNeoForgeArtifact(snapshot, acquisition.Artifact); err != nil {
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

func (NeoForgeAdapter) Prepare(ctx context.Context, resolution Resolution, request PrepareRequest) (rootletinstance.GeneratedLaunch, error) {
	snapshot, err := neoForgeResolutionSnapshot(resolution)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if resolution.Installer == nil {
		launch, err := InspectNeoForgeLaunch(request.Root, snapshot)
		if err != nil {
			return rootletinstance.GeneratedLaunch{}, err
		}
		return neoForgeGeneratedLaunch(launch), nil
	}
	if request.JavaExecutable == "" || request.InstallerPath == "" || request.Run == nil {
		return rootletinstance.GeneratedLaunch{}, errors.New("NeoForge preparation requires a staged installer, Java executable, and command runner")
	}
	if err := clearNeoForgeCandidateOutputs(request.Root, snapshot); err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressRunning, Action: "Running verified NeoForge installer"})
	if err := request.Run(ctx, request.JavaExecutable, []string{"-jar", request.InstallerPath, "--installServer"}, request.Root); err != nil {
		return rootletinstance.GeneratedLaunch{}, &ExternalError{Operation: "run verified NeoForge installer", Err: err}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressCompleted, Action: "Verified NeoForge installer completed"})
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressRunning, Action: "Locating NeoForge argument files"})
	launch, err := InspectNeoForgeLaunch(request.Root, snapshot)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressCompleted, Action: "Located NeoForge argument files"})
	return neoForgeGeneratedLaunch(launch), nil
}

func (NeoForgeAdapter) LockedJavaMajor(artifact Artifact, request ResolveRequest) (*int, error) {
	snapshot, err := DecodeNeoForgeArtifactID(artifact.ID)
	if err != nil {
		return nil, err
	}
	if err := validateNeoForgeSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return nil, err
	}
	major := snapshot.JavaMajor
	return &major, nil
}

func resolveNeoForgeArtifact(ctx context.Context, transport *HTTP, request ResolveRequest, coordinate neoForgeCoordinate) (NeoForgeSnapshot, Artifact, error) {
	if transport == nil {
		return NeoForgeSnapshot{}, Artifact{}, errors.New("NeoForge HTTP transport is not configured")
	}
	document, err := transport.Text(ctx, coordinate.MetadataURL)
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, fmt.Errorf("resolve NeoForge Maven metadata: %w", err)
	}
	versions, err := parseNeoForgeMavenVersions(document.Data)
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, err
	}
	if _, exists := versions[coordinate.Version]; !exists {
		return NeoForgeSnapshot{}, Artifact{}, &PolicyError{Message: fmt.Sprintf("NeoForge version %q does not exist in official Maven metadata", coordinate.Version)}
	}
	digestDocument, err := transport.Text(ctx, coordinate.InstallerURL+".sha256")
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, fmt.Errorf("resolve NeoForge installer SHA-256: %w", err)
	}
	digest, err := parseNeoForgeSHA256Sidecar(digestDocument.Data)
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, err
	}
	vanilla, err := (Mojang{HTTP: transport}).ResolveVanilla(ctx, request.MinecraftVersion)
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, fmt.Errorf("resolve NeoForge base-server Java requirement: %w", err)
	}
	if vanilla.JavaMajor == nil || *vanilla.JavaMajor <= 0 {
		return NeoForgeSnapshot{}, Artifact{}, &PolicyError{Message: "Mojang metadata did not produce a positive Java requirement for NeoForge"}
	}
	javaMajor := *vanilla.JavaMajor
	if request.JavaMinimum != nil && *request.JavaMinimum > javaMajor {
		javaMajor = *request.JavaMinimum
	}
	snapshot := NeoForgeSnapshot{
		Minecraft: request.MinecraftVersion, Version: request.PlatformVersion, Coordinate: coordinate.Coordinate,
		URL: coordinate.InstallerURL, SHA256: digest, JavaMajor: javaMajor, Schema: 1,
	}
	id, err := EncodeNeoForgeArtifactID(snapshot)
	if err != nil {
		return NeoForgeSnapshot{}, Artifact{}, err
	}
	artifact := Artifact{ID: id, URL: coordinate.InstallerURL, Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	if err := rootletinstance.ValidateProviderArtifact(artifact); err != nil {
		return NeoForgeSnapshot{}, Artifact{}, &PolicyError{Message: err.Error()}
	}
	return snapshot, artifact, nil
}

func neoForgeCoordinateFor(minecraftVersion, neoForgeVersion string) (neoForgeCoordinate, error) {
	parts := strings.Split(minecraftVersion, ".")
	if len(parts) < 2 || len(parts) > 3 || parts[0] != "1" || !validProviderVersion(minecraftVersion) || !validProviderVersion(neoForgeVersion) {
		return neoForgeCoordinate{}, &PolicyError{Message: "NeoForge requires exact supported Minecraft and platform versions"}
	}
	minor, err := parseCanonicalNeoForgeVersionPart(parts[1])
	if err != nil {
		return neoForgeCoordinate{}, &PolicyError{Message: "NeoForge Minecraft version is malformed"}
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = parseCanonicalNeoForgeVersionPart(parts[2])
		if err != nil {
			return neoForgeCoordinate{}, &PolicyError{Message: "NeoForge Minecraft version is malformed"}
		}
	}
	artifact := "neoforge"
	expectedPrefix := fmt.Sprintf("%d.%d.", minor, patch)
	if minor == 20 && patch == 1 {
		artifact = "forge"
		expectedPrefix = "1.20.1-47."
	} else if minor < 20 || (minor == 20 && patch < 2) {
		return neoForgeCoordinate{}, &PolicyError{Message: fmt.Sprintf("Minecraft %q is not supported by managed NeoForge", minecraftVersion)}
	}
	if !strings.HasPrefix(neoForgeVersion, expectedPrefix) || len(neoForgeVersion) <= len(expectedPrefix) {
		return neoForgeCoordinate{}, &PolicyError{Message: fmt.Sprintf("NeoForge version %q is not compatible with Minecraft %q", neoForgeVersion, minecraftVersion)}
	}
	root := neoForgeMavenRoot + artifact + "/"
	installer := artifact + "-" + neoForgeVersion + "-installer.jar"
	return neoForgeCoordinate{
		Artifact:     artifact,
		Version:      neoForgeVersion,
		Coordinate:   "net.neoforged:" + artifact + ":" + neoForgeVersion,
		MetadataURL:  root + "maven-metadata.xml",
		InstallerURL: root + url.PathEscape(neoForgeVersion) + "/" + url.PathEscape(installer),
	}, nil
}

func parseCanonicalNeoForgeVersionPart(value string) (int, error) {
	if value == "" || (len(value) > 1 && value[0] == '0') {
		return 0, errors.New("non-canonical version component")
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return 0, errors.New("non-decimal version component")
		}
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed > 999 {
		return 0, errors.New("version component is out of range")
	}
	return parsed, nil
}

func parseNeoForgeMavenVersions(data []byte) (map[string]struct{}, error) {
	var metadata struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	decoder.Strict = true
	if err := decoder.Decode(&metadata); err != nil {
		return nil, &PolicyError{Message: "parse NeoForge Maven metadata: " + err.Error()}
	}
	versions := make(map[string]struct{}, len(metadata.Versions))
	for _, version := range metadata.Versions {
		if validProviderVersion(version) {
			versions[version] = struct{}{}
		}
	}
	if len(versions) == 0 {
		return nil, &PolicyError{Message: "NeoForge Maven metadata has no valid versions"}
	}
	return versions, nil
}

func parseNeoForgeSHA256Sidecar(data []byte) (string, error) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 || !validDigestString(fields[0], sha256.Size) {
		return "", &PolicyError{Message: "NeoForge installer SHA-256 sidecar is invalid"}
	}
	return fields[0], nil
}

func EncodeNeoForgeArtifactID(snapshot NeoForgeSnapshot) (string, error) {
	if err := validateNeoForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return "", err
	}
	if snapshot.URL == "" || snapshot.SHA256 == "" {
		return "", &PolicyError{Message: "NeoForge provider artifact snapshot has no locked URL or SHA-256"}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	return neoForgeArtifactIDPrefix + base64.RawURLEncoding.EncodeToString(data), nil
}

func DecodeNeoForgeArtifactID(id string) (NeoForgeSnapshot, error) {
	if !strings.HasPrefix(id, neoForgeArtifactIDPrefix) {
		return NeoForgeSnapshot{}, &PolicyError{Message: "locked NeoForge artifact ID has an unsupported schema"}
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, neoForgeArtifactIDPrefix))
	if err != nil {
		return NeoForgeSnapshot{}, &PolicyError{Message: "locked NeoForge artifact ID is malformed"}
	}
	var snapshot NeoForgeSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return NeoForgeSnapshot{}, &PolicyError{Message: "locked NeoForge artifact snapshot is malformed"}
	}
	if err := validateNeoForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return NeoForgeSnapshot{}, err
	}
	if snapshot.URL == "" || snapshot.SHA256 == "" {
		return NeoForgeSnapshot{}, &PolicyError{Message: "locked NeoForge artifact snapshot has no URL or SHA-256"}
	}
	return snapshot, nil
}

func validateNeoForgeSnapshot(snapshot NeoForgeSnapshot, minecraftVersion, neoForgeVersion string) error {
	coordinate, err := neoForgeCoordinateFor(minecraftVersion, neoForgeVersion)
	if err != nil {
		return err
	}
	identityValid := snapshot.URL == "" && snapshot.SHA256 == ""
	if snapshot.URL == coordinate.InstallerURL && validDigestString(snapshot.SHA256, sha256.Size) {
		identityValid = true
	}
	if snapshot.Schema != 1 || snapshot.Minecraft != minecraftVersion || snapshot.Version != neoForgeVersion || snapshot.Coordinate != coordinate.Coordinate || !identityValid || snapshot.JavaMajor <= 0 {
		return &PolicyError{Message: "locked NeoForge artifact snapshot does not match the exact declaration"}
	}
	return nil
}

func validateLockedNeoForgeArtifact(snapshot NeoForgeSnapshot, artifact Artifact) error {
	if artifact.URL != snapshot.URL || artifact.Integrity.Algorithm != IntegritySHA256 || artifact.Integrity.Value != snapshot.SHA256 {
		return &PolicyError{Message: "locked NeoForge artifact URL or SHA-256 does not match its immutable snapshot"}
	}
	return nil
}

func neoForgeResolutionSnapshot(resolution Resolution) (NeoForgeSnapshot, error) {
	if resolution.Acquisition.Artifact.ID != "" {
		return DecodeNeoForgeArtifactID(resolution.Acquisition.Artifact.ID)
	}
	if resolution.JavaMajor == nil || *resolution.JavaMajor <= 0 {
		return NeoForgeSnapshot{}, &PolicyError{Message: "bundled NeoForge resolution has no Java requirement"}
	}
	return NewNeoForgeDeclaredSnapshot(resolution.Minecraft, resolution.Platform, *resolution.JavaMajor)
}

func NewNeoForgeDeclaredSnapshot(minecraftVersion, neoForgeVersion string, javaMajor int) (NeoForgeSnapshot, error) {
	coordinate, err := neoForgeCoordinateFor(minecraftVersion, neoForgeVersion)
	if err != nil {
		return NeoForgeSnapshot{}, err
	}
	if javaMajor <= 0 {
		return NeoForgeSnapshot{}, &PolicyError{Message: "NeoForge declaration has no positive Java requirement"}
	}
	return NeoForgeSnapshot{Minecraft: minecraftVersion, Version: neoForgeVersion, Coordinate: coordinate.Coordinate, JavaMajor: javaMajor, Schema: 1}, nil
}

func InspectNeoForgeLaunch(rootPath string, snapshot NeoForgeSnapshot) (NeoForgeLaunch, error) {
	if err := validateNeoForgeSnapshot(snapshot, snapshot.Minecraft, snapshot.Version); err != nil {
		return NeoForgeLaunch{}, err
	}
	coordinate, err := neoForgeCoordinateFor(snapshot.Minecraft, snapshot.Version)
	if err != nil {
		return NeoForgeLaunch{}, err
	}
	base := filepath.ToSlash(filepath.Join("libraries", "net", "neoforged", coordinate.Artifact, snapshot.Version))
	launch := NeoForgeLaunch{
		UnixArgsFile:    base + "/unix_args.txt",
		WindowsArgsFile: base + "/win_args.txt",
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return NeoForgeLaunch{}, fmt.Errorf("open NeoForge Instance root: %w", err)
	}
	defer root.Close()
	for _, portable := range []string{launch.UnixArgsFile, launch.WindowsArgsFile} {
		if err := validateNeoForgeOutputFile(root, portable); err != nil {
			return NeoForgeLaunch{}, err
		}
	}
	return launch, nil
}

func clearNeoForgeCandidateOutputs(rootPath string, snapshot NeoForgeSnapshot) error {
	coordinate, err := neoForgeCoordinateFor(snapshot.Minecraft, snapshot.Version)
	if err != nil {
		return err
	}
	base := filepath.ToSlash(filepath.Join("libraries", "net", "neoforged", coordinate.Artifact, snapshot.Version))
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return fmt.Errorf("open NeoForge Instance root: %w", err)
	}
	defer root.Close()
	for _, portable := range []string{base + "/unix_args.txt", base + "/win_args.txt"} {
		parts := strings.Split(portable, "/")
		prefix := ""
		parentMissing := false
		for _, part := range parts[:len(parts)-1] {
			prefix = filepath.Join(prefix, part)
			info, err := root.Lstat(prefix)
			if errors.Is(err, os.ErrNotExist) {
				parentMissing = true
				break
			}
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q has an unsafe parent directory", portable)}
			}
		}
		if parentMissing {
			continue
		}
		path := filepath.FromSlash(portable)
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q cannot be safely replaced", portable)}
		}
		if err := root.Remove(path); err != nil {
			return fmt.Errorf("remove stale NeoForge argument file %q: %w", portable, err)
		}
	}
	return nil
}

func validateNeoForgeOutputFile(root *os.Root, portable string) error {
	rootPath := filepath.FromSlash(portable)
	parts := strings.Split(portable, "/")
	prefix := ""
	for _, part := range parts[:len(parts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q has an unsafe parent directory", portable)}
		}
	}
	declared, err := root.Lstat(rootPath)
	if err != nil || !declared.Mode().IsRegular() || declared.Mode()&os.ModeSymlink != 0 {
		return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q is not a regular file", portable)}
	}
	file, err := root.Open(rootPath)
	if err != nil {
		return &PolicyError{Message: fmt.Sprintf("open NeoForge argument file %q: %v", portable, err)}
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(declared, opened) {
		return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q changed while it was opened", portable)}
	}
	written, copyErr := io.Copy(io.Discard, io.LimitReader(file, neoForgeArgfileLimit+1))
	openedAfter, statErr := file.Stat()
	if copyErr != nil || statErr != nil {
		return errors.Join(copyErr, statErr)
	}
	if written == 0 {
		return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q is empty", portable)}
	}
	if written > neoForgeArgfileLimit {
		return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q exceeds the 8 MiB limit", portable)}
	}
	current, err := root.Lstat(rootPath)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !sameNeoForgeFileState(opened, openedAfter) || !sameNeoForgeFileState(openedAfter, current) {
		return &PolicyError{Message: fmt.Sprintf("NeoForge argument file %q changed while it was opened", portable)}
	}
	return nil
}

func sameNeoForgeFileState(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}

func neoForgeGeneratedLaunch(launch NeoForgeLaunch) rootletinstance.GeneratedLaunch {
	unix, windows := launch.UnixArgsFile, launch.WindowsArgsFile
	return rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeArgfile, UnixArgsFile: &unix, WindowsArgsFile: &windows}
}
