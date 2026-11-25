package managed

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const (
	fabricLoaderCatalogURL    = "https://meta.fabricmc.net/v2/versions/loader/"
	fabricInstallerCatalogURL = "https://meta.fabricmc.net/v2/versions/installer"
	fabricInstallerMavenRoot  = "https://maven.fabricmc.net/net/fabricmc/fabric-installer/"
	fabricArtifactIDPrefix    = "fabric-installer:v1:"
	fabricLauncherPath        = "fabric-server-launch.jar"
)

type FabricSnapshot struct {
	Minecraft  string `json:"minecraft"`
	Loader     string `json:"loader"`
	Installer  string `json:"installer"`
	JavaMajor  int    `json:"javaMajor"`
	ServerSize int64  `json:"serverSize"`
	ServerSHA1 string `json:"serverSha1"`
	Schema     int    `json:"schema"`
}

type FabricLaunch struct {
	Launcher    string
	ClassPath   []string
	Server      string
	Fingerprint string
}

type fabricRuntimeSignature struct {
	Exists  bool
	Mode    os.FileMode
	Size    int64
	ModTime int64
	SHA256  string
}

var fabricRuntimeSentinels = []string{
	"eula.txt",
	"server.properties",
	"logs",
	"logs/latest.log",
	"crash-reports",
	"world",
	"world/session.lock",
	"world_nether",
	"world_nether/session.lock",
	"world_the_end",
	"world_the_end/session.lock",
	"usercache.json",
	"ops.json",
	"whitelist.json",
}

type FabricAdapter struct{}

func (FabricAdapter) Resolve(ctx context.Context, acquirer *Acquirer, request ResolveRequest) (Resolution, error) {
	if strings.TrimSpace(request.MinecraftVersion) == "" || strings.TrimSpace(request.PlatformVersion) == "" {
		return Resolution{}, &PolicyError{Message: "Fabric requires exact Minecraft and loader versions"}
	}
	if request.InstallerInput.Source == "bundled" {
		if request.InstallerInput.Path == nil || request.InstallerInput.SHA256 == nil || request.JavaMinimum == nil || *request.JavaMinimum <= 0 {
			return Resolution{}, &PolicyError{Message: "bundled Fabric setup requires an adopted installer path, SHA-256, and exact Java minimum"}
		}
		integrity := Integrity{Algorithm: IntegritySHA256, Value: *request.InstallerInput.SHA256}
		if err := validateIntegrity(integrity); err != nil {
			return Resolution{}, err
		}
		major := *request.JavaMinimum
		resolution := Resolution{
			State:     request.Expected,
			JavaMajor: &major,
			Minecraft: request.MinecraftVersion,
			Platform:  request.PlatformVersion,
		}
		if !request.Completed {
			resolution.Installer = &ResolvedInstaller{Source: "bundled", Path: *request.InstallerInput.Path, Integrity: integrity}
		}
		return resolution, nil
	}
	if request.InstallerInput.Source != "provider" {
		return Resolution{}, &PolicyError{Message: "Fabric installer source must be provider or bundled"}
	}
	if acquirer == nil {
		return Resolution{}, errors.New("Fabric provider acquirer is not configured")
	}
	var resolvedSnapshot FabricSnapshot
	if request.Locked != nil {
		lockedSnapshot, err := DecodeFabricArtifactID(request.Locked.ID)
		if err != nil {
			return Resolution{}, err
		}
		if err := validateFabricSnapshot(lockedSnapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
			return Resolution{}, err
		}
		resolvedSnapshot = lockedSnapshot
		if request.Completed {
			major := lockedSnapshot.JavaMajor
			return Resolution{
				Acquisition: Acquisition{Artifact: *request.Locked, State: request.Expected, LockReused: true},
				State:       request.Expected,
				JavaMajor:   &major,
				Minecraft:   request.MinecraftVersion,
				Platform:    request.PlatformVersion,
			}, nil
		}
	}
	acquisition, err := acquirer.Acquire(ctx, request.Expected, request.Locked, func(ctx context.Context) (Artifact, error) {
		snapshot, artifact, resolveErr := resolveFabricArtifact(ctx, acquirer.HTTP, request)
		if resolveErr == nil {
			resolvedSnapshot = snapshot
		}
		return artifact, resolveErr
	})
	if err != nil {
		return Resolution{}, err
	}
	if resolvedSnapshot.Schema == 0 {
		resolvedSnapshot, err = DecodeFabricArtifactID(acquisition.Artifact.ID)
		if err != nil {
			return Resolution{}, err
		}
	}
	if err := validateFabricSnapshot(resolvedSnapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return Resolution{}, err
	}
	major := resolvedSnapshot.JavaMajor
	return Resolution{
		Acquisition: acquisition,
		State:       acquisition.State,
		JavaMajor:   &major,
		Installer: &ResolvedInstaller{
			Source:    "provider",
			Path:      acquisition.CachePath,
			Integrity: acquisition.Artifact.Integrity,
		},
		Minecraft: request.MinecraftVersion,
		Platform:  request.PlatformVersion,
	}, nil
}

func (FabricAdapter) Prepare(ctx context.Context, resolution Resolution, request PrepareRequest) (rootletinstance.GeneratedLaunch, error) {
	snapshot, err := fabricResolutionSnapshot(resolution)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if resolution.Installer == nil {
		launch, err := InspectFabricLaunch(request.Root, snapshot)
		if err != nil {
			return rootletinstance.GeneratedLaunch{}, err
		}
		portable := filepath.ToSlash(launch.Launcher)
		return rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &portable}, nil
	}
	if request.JavaExecutable == "" || request.InstallerPath == "" || request.Run == nil {
		return rootletinstance.GeneratedLaunch{}, errors.New("Fabric preparation requires a staged installer, Java executable, and command runner")
	}
	before, beforeErr := InspectFabricLaunch(request.Root, snapshot)
	runtimeBefore, err := snapshotFabricRuntime(request.Root)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressRunning, Action: "Running verified Fabric installer"})
	arguments := []string{
		"-jar", request.InstallerPath,
		"server",
		"-dir", request.Root,
		"-mcversion", snapshot.Minecraft,
		"-loader", snapshot.Loader,
		"-downloadMinecraft",
	}
	if err := request.Run(ctx, request.JavaExecutable, arguments, request.Root); err != nil {
		return rootletinstance.GeneratedLaunch{}, &ExternalError{Operation: "run verified Fabric installer", Err: err}
	}
	runtimeAfter, err := snapshotFabricRuntime(request.Root)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if !reflect.DeepEqual(runtimeBefore, runtimeAfter) {
		return rootletinstance.GeneratedLaunch{}, &PolicyError{Message: "Fabric installer changed server-runtime files during preparation"}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressInstallerExecute, State: ProgressCompleted, Action: "Verified Fabric installer completed"})
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressRunning, Action: "Validating Fabric launch output"})
	launch, err := InspectFabricLaunch(request.Root, snapshot)
	if err != nil {
		return rootletinstance.GeneratedLaunch{}, err
	}
	if beforeErr == nil && before.Fingerprint == launch.Fingerprint {
		return rootletinstance.GeneratedLaunch{}, &PolicyError{Message: "Fabric installer completed without producing fresh launch output"}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressLaunchDiscovery, State: ProgressCompleted, Action: "Validated Fabric launch output"})
	portable := filepath.ToSlash(launch.Launcher)
	return rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &portable}, nil
}

func (FabricAdapter) LockedJavaMajor(artifact Artifact, request ResolveRequest) (*int, error) {
	snapshot, err := DecodeFabricArtifactID(artifact.ID)
	if err != nil {
		return nil, err
	}
	if err := validateFabricSnapshot(snapshot, request.MinecraftVersion, request.PlatformVersion); err != nil {
		return nil, err
	}
	major := snapshot.JavaMajor
	return &major, nil
}

func resolveFabricArtifact(ctx context.Context, transport *HTTP, request ResolveRequest) (FabricSnapshot, Artifact, error) {
	if transport == nil {
		return FabricSnapshot{}, Artifact{}, errors.New("Fabric HTTP transport is not configured")
	}
	loaderMajor, err := resolveFabricLoader(ctx, transport, request.MinecraftVersion, request.PlatformVersion)
	if err != nil {
		return FabricSnapshot{}, Artifact{}, err
	}
	installerVersion, err := resolveFabricInstaller(ctx, transport)
	if err != nil {
		return FabricSnapshot{}, Artifact{}, err
	}
	installerURL := fabricInstallerMavenRoot + url.PathEscape(installerVersion) + "/fabric-installer-" + url.PathEscape(installerVersion) + ".jar"
	digestDocument, err := transport.Text(ctx, installerURL+".sha256")
	if err != nil {
		return FabricSnapshot{}, Artifact{}, fmt.Errorf("resolve Fabric installer SHA-256: %w", err)
	}
	digest, err := parseSHA256Sidecar(digestDocument.Data)
	if err != nil {
		return FabricSnapshot{}, Artifact{}, err
	}
	vanilla, err := (Mojang{HTTP: transport}).ResolveVanilla(ctx, request.MinecraftVersion)
	if err != nil {
		return FabricSnapshot{}, Artifact{}, fmt.Errorf("resolve Fabric base server: %w", err)
	}
	javaMajor := loaderMajor
	if request.JavaMinimum != nil && *request.JavaMinimum > javaMajor {
		javaMajor = *request.JavaMinimum
	}
	if vanilla.JavaMajor != nil && *vanilla.JavaMajor > javaMajor {
		javaMajor = *vanilla.JavaMajor
	}
	if javaMajor <= 0 {
		return FabricSnapshot{}, Artifact{}, &PolicyError{Message: "Fabric metadata did not produce a positive Java requirement"}
	}
	snapshot := FabricSnapshot{
		Minecraft:  request.MinecraftVersion,
		Loader:     request.PlatformVersion,
		Installer:  installerVersion,
		JavaMajor:  javaMajor,
		ServerSize: vanilla.Size,
		ServerSHA1: vanilla.Artifact.Integrity.Value,
		Schema:     1,
	}
	id, err := EncodeFabricArtifactID(snapshot)
	if err != nil {
		return FabricSnapshot{}, Artifact{}, err
	}
	artifact := Artifact{ID: id, URL: installerURL, Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	if err := rootletinstance.ValidateProviderArtifact(artifact); err != nil {
		return FabricSnapshot{}, Artifact{}, &PolicyError{Message: err.Error()}
	}
	return snapshot, artifact, nil
}

func resolveFabricLoader(ctx context.Context, transport *HTTP, minecraftVersion, loaderVersion string) (int, error) {
	document, err := transport.JSON(ctx, fabricLoaderCatalogURL+url.PathEscape(minecraftVersion))
	if err != nil {
		return 0, err
	}
	var entries []struct {
		Loader struct {
			Version string `json:"version"`
		} `json:"loader"`
		LauncherMeta struct {
			MinimumJava int `json:"min_java_version"`
		} `json:"launcherMeta"`
	}
	if err := json.Unmarshal(document.Data, &entries); err != nil {
		return 0, &PolicyError{Message: "parse Fabric loader catalog: " + err.Error()}
	}
	for _, entry := range entries {
		if entry.Loader.Version == loaderVersion {
			if entry.LauncherMeta.MinimumJava <= 0 {
				return 0, &PolicyError{Message: "Fabric loader metadata has no positive Java minimum"}
			}
			return entry.LauncherMeta.MinimumJava, nil
		}
	}
	return 0, &PolicyError{Message: fmt.Sprintf("Fabric loader %q is not compatible with Minecraft %q", loaderVersion, minecraftVersion)}
}

func resolveFabricInstaller(ctx context.Context, transport *HTTP) (string, error) {
	document, err := transport.JSON(ctx, fabricInstallerCatalogURL)
	if err != nil {
		return "", err
	}
	var entries []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := json.Unmarshal(document.Data, &entries); err != nil {
		return "", &PolicyError{Message: "parse Fabric installer catalog: " + err.Error()}
	}
	versions := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Stable && validProviderVersion(entry.Version) {
			versions = append(versions, entry.Version)
		}
	}
	if len(versions) == 0 {
		return "", &PolicyError{Message: "Fabric installer catalog has no stable version"}
	}
	sort.Slice(versions, func(i, j int) bool { return compareProviderVersions(versions[i], versions[j]) > 0 })
	return versions[0], nil
}

func EncodeFabricArtifactID(snapshot FabricSnapshot) (string, error) {
	if err := validateFabricSnapshot(snapshot, snapshot.Minecraft, snapshot.Loader); err != nil {
		return "", err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	return fabricArtifactIDPrefix + base64.RawURLEncoding.EncodeToString(data), nil
}

func DecodeFabricArtifactID(id string) (FabricSnapshot, error) {
	if !strings.HasPrefix(id, fabricArtifactIDPrefix) {
		return FabricSnapshot{}, &PolicyError{Message: "locked Fabric artifact ID has an unsupported schema"}
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, fabricArtifactIDPrefix))
	if err != nil {
		return FabricSnapshot{}, &PolicyError{Message: "locked Fabric artifact ID is malformed"}
	}
	var snapshot FabricSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return FabricSnapshot{}, &PolicyError{Message: "locked Fabric artifact snapshot is malformed"}
	}
	if err := validateFabricSnapshot(snapshot, snapshot.Minecraft, snapshot.Loader); err != nil {
		return FabricSnapshot{}, err
	}
	return snapshot, nil
}

func validateFabricSnapshot(snapshot FabricSnapshot, minecraftVersion, loaderVersion string) error {
	if snapshot.Schema != 1 || snapshot.Minecraft != minecraftVersion || snapshot.Loader != loaderVersion || !validProviderVersion(snapshot.Minecraft) || !validProviderVersion(snapshot.Loader) || !validProviderVersion(snapshot.Installer) || snapshot.JavaMajor <= 0 {
		return &PolicyError{Message: "locked Fabric artifact snapshot does not match the exact declaration"}
	}
	if snapshot.ServerSize <= 0 || !validDigestString(snapshot.ServerSHA1, sha1.Size) {
		return &PolicyError{Message: "locked Fabric base-server identity is invalid"}
	}
	return nil
}

func fabricResolutionSnapshot(resolution Resolution) (FabricSnapshot, error) {
	if resolution.Acquisition.Artifact.ID != "" {
		return DecodeFabricArtifactID(resolution.Acquisition.Artifact.ID)
	}
	if resolution.JavaMajor == nil || *resolution.JavaMajor <= 0 {
		return FabricSnapshot{}, &PolicyError{Message: "bundled Fabric resolution has no Java requirement"}
	}
	return FabricSnapshot{Minecraft: resolution.Minecraft, Loader: resolution.Platform, JavaMajor: *resolution.JavaMajor}, nil
}

func InspectFabricLaunch(root string, snapshot FabricSnapshot) (FabricLaunch, error) {
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return FabricLaunch{}, fmt.Errorf("open Fabric Instance root: %w", err)
	}
	defer rootHandle.Close()
	launcher, manifest, err := discoverFabricLauncher(rootHandle)
	if err != nil {
		return FabricLaunch{}, &PolicyError{Message: "inspect Fabric launcher: " + err.Error()}
	}
	classPathValue := strings.TrimSpace(manifest["Class-Path"])
	if classPathValue == "" {
		return FabricLaunch{}, &PolicyError{Message: "Fabric launcher manifest has no class path"}
	}
	classPath := make([]string, 0)
	seenClassPath := make(map[string]struct{})
	loaderFound, intermediaryFound := false, false
	for _, entry := range strings.Fields(classPathValue) {
		reference, err := url.Parse(entry)
		if err != nil || reference.Scheme != "" || reference.Opaque != "" || reference.User != nil || reference.Host != "" || reference.RawQuery != "" || reference.Fragment != "" || strings.HasPrefix(entry, "/") {
			return FabricLaunch{}, &PolicyError{Message: "Fabric launcher class path must contain only relative local paths"}
		}
		decoded, err := url.PathUnescape(reference.EscapedPath())
		if err != nil || decoded == "" || strings.Contains(decoded, "\\") {
			return FabricLaunch{}, &PolicyError{Message: "Fabric launcher class path is malformed"}
		}
		portable, err := validateFabricRelativeFile(rootHandle, decoded)
		if err != nil {
			return FabricLaunch{}, err
		}
		if _, duplicate := seenClassPath[portable]; duplicate {
			return FabricLaunch{}, &PolicyError{Message: "Fabric launcher class path contains a duplicate entry"}
		}
		seenClassPath[portable] = struct{}{}
		if strings.Contains(portable, "/net/fabricmc/fabric-loader/"+snapshot.Loader+"/") || strings.HasPrefix(portable, "libraries/net/fabricmc/fabric-loader/"+snapshot.Loader+"/") {
			if err := validateFabricLoaderJar(rootHandle, portable, snapshot.Loader); err != nil {
				return FabricLaunch{}, err
			}
			loaderFound = true
		}
		if strings.Contains(portable, "/net/fabricmc/intermediary/"+snapshot.Minecraft+"/") || strings.HasPrefix(portable, "libraries/net/fabricmc/intermediary/"+snapshot.Minecraft+"/") {
			intermediaryFound = true
		}
		classPath = append(classPath, portable)
	}
	if !loaderFound || !intermediaryFound {
		return FabricLaunch{}, &PolicyError{Message: "Fabric launcher class path does not match the exact Minecraft and loader versions"}
	}
	server, err := validateFabricRelativeFile(rootHandle, "server.jar")
	if err != nil {
		return FabricLaunch{}, err
	}
	if snapshot.ServerSize > 0 || snapshot.ServerSHA1 != "" {
		if err := verifyFabricServer(rootHandle, server, snapshot); err != nil {
			return FabricLaunch{}, err
		}
	}
	fingerprint, err := fingerprintFabricFiles(rootHandle, append([]string{launcher, server}, classPath...))
	if err != nil {
		return FabricLaunch{}, err
	}
	return FabricLaunch{Launcher: launcher, ClassPath: classPath, Server: server, Fingerprint: fingerprint}, nil
}

func discoverFabricLauncher(root *os.Root) (string, map[string]string, error) {
	directory, err := root.Open(".")
	if err != nil {
		return "", nil, err
	}
	entries, readErr := directory.ReadDir(-1)
	closeErr := directory.Close()
	if readErr != nil || closeErr != nil {
		return "", nil, errors.Join(readErr, closeErr)
	}
	type candidate struct {
		path     string
		manifest map[string]string
	}
	candidates := make([]candidate, 0, 1)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".jar") {
			continue
		}
		manifest, err := readJarManifest(root, entry.Name())
		if err != nil {
			continue
		}
		if strings.TrimSpace(manifest["Main-Class"]) == "net.fabricmc.loader.impl.launch.server.FabricServerLauncher" {
			candidates = append(candidates, candidate{path: entry.Name(), manifest: manifest})
		}
	}
	if len(candidates) == 0 {
		return "", nil, errors.New("no top-level Fabric server launcher JAR was found")
	}
	if len(candidates) != 1 {
		return "", nil, errors.New("multiple top-level Fabric server launcher JARs were found")
	}
	return candidates[0].path, candidates[0].manifest, nil
}

func readJarManifest(root *os.Root, portable string) (map[string]string, error) {
	file, _, err := openFabricRootFile(root, portable)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(file, info.Size())
	if err != nil {
		return nil, err
	}
	for _, entry := range archive.File {
		if strings.EqualFold(entry.Name, "META-INF/MANIFEST.MF") {
			reader, err := entry.Open()
			if err != nil {
				return nil, err
			}
			data, readErr := io.ReadAll(io.LimitReader(reader, 1<<20))
			closeErr := reader.Close()
			if readErr != nil || closeErr != nil {
				return nil, errors.Join(readErr, closeErr)
			}
			return parseManifest(data), nil
		}
	}
	return nil, errors.New("launcher JAR has no manifest")
}

func parseManifest(data []byte) map[string]string {
	values := make(map[string]string)
	key := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, " ") && key != "" {
			values[key] += strings.TrimPrefix(line, " ")
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			key = ""
			continue
		}
		key = strings.TrimSpace(name)
		values[key] = strings.TrimSpace(value)
	}
	return values
}

func validateFabricRelativeFile(root *os.Root, portable string) (string, error) {
	file, clean, err := openFabricRootFile(root, portable)
	if err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return clean, nil
}

func openFabricRootFile(root *os.Root, portable string) (*os.File, string, error) {
	if portable == "" || strings.ContainsRune(portable, '\x00') || strings.Contains(portable, "\\") || filepath.IsAbs(filepath.FromSlash(portable)) {
		return nil, "", &PolicyError{Message: "Fabric launch output contains an invalid path"}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(portable)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, "", &PolicyError{Message: "Fabric launch output escapes the Instance root"}
	}
	parts := strings.Split(clean, "/")
	prefix := ""
	for _, part := range parts[:len(parts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, "", &PolicyError{Message: fmt.Sprintf("Fabric launch output %q has an unsafe parent directory", clean)}
		}
	}
	rootPath := filepath.FromSlash(clean)
	declared, err := root.Lstat(rootPath)
	if err != nil || !declared.Mode().IsRegular() || declared.Mode()&os.ModeSymlink != 0 {
		return nil, "", &PolicyError{Message: fmt.Sprintf("Fabric launch output %q is not a regular file", clean)}
	}
	file, err := root.Open(rootPath)
	if err != nil {
		return nil, "", &PolicyError{Message: fmt.Sprintf("open Fabric launch output %q: %v", clean, err)}
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(declared, opened) {
		file.Close()
		return nil, "", &PolicyError{Message: fmt.Sprintf("Fabric launch output %q changed while it was opened", clean)}
	}
	current, err := root.Lstat(rootPath)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
		file.Close()
		return nil, "", &PolicyError{Message: fmt.Sprintf("Fabric launch output %q changed while it was opened", clean)}
	}
	return file, clean, nil
}

func validateFabricLoaderJar(root *os.Root, portable, version string) error {
	file, _, err := openFabricRootFile(root, portable)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	archive, err := zip.NewReader(file, info.Size())
	if err != nil {
		return &PolicyError{Message: "open Fabric loader JAR: " + err.Error()}
	}
	for _, entry := range archive.File {
		if entry.Name != "fabric.mod.json" {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(reader, 1<<20))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil {
			return errors.Join(readErr, closeErr)
		}
		var metadata struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(data, &metadata); err != nil || metadata.Version != version {
			return &PolicyError{Message: "Fabric loader JAR version does not match the exact declaration"}
		}
		return nil
	}
	return &PolicyError{Message: "Fabric loader JAR has no fabric.mod.json"}
}

func verifyFabricServer(root *os.Root, portable string, snapshot FabricSnapshot) error {
	file, _, err := openFabricRootFile(root, portable)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() != snapshot.ServerSize {
		return &IntegrityError{Expected: snapshot.ServerSHA1, Actual: "size mismatch"}
	}
	hasher := sha1.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return err
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != snapshot.ServerSHA1 {
		return &IntegrityError{Expected: snapshot.ServerSHA1, Actual: actual}
	}
	return nil
}

func fingerprintFabricFiles(root *os.Root, files []string) (string, error) {
	hasher := sha256.New()
	seen := make(map[string]struct{}, len(files))
	for _, name := range files {
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		if _, err := io.WriteString(hasher, name+"\x00"); err != nil {
			return "", err
		}
		file, _, err := openFabricRootFile(root, name)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(hasher, file)
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			return "", errors.Join(copyErr, closeErr)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func parseSHA256Sidecar(data []byte) (string, error) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 || !validDigestString(fields[0], sha256.Size) {
		return "", &PolicyError{Message: "Fabric installer SHA-256 sidecar is invalid"}
	}
	return fields[0], nil
}

func snapshotFabricRuntime(rootPath string) (map[string]fabricRuntimeSignature, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshot := make(map[string]fabricRuntimeSignature, len(fabricRuntimeSentinels))
	for _, portable := range fabricRuntimeSentinels {
		path := filepath.FromSlash(portable)
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			snapshot[portable] = fabricRuntimeSignature{}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect Fabric runtime sentinel %q: %w", portable, err)
		}
		signature := fabricRuntimeSignature{Exists: true, Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime().UnixNano()}
		if info.Mode().IsRegular() && info.Size() <= 4<<20 {
			file, err := root.Open(path)
			if err != nil {
				return nil, err
			}
			hasher := sha256.New()
			_, copyErr := io.Copy(hasher, file)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil {
				return nil, errors.Join(copyErr, closeErr)
			}
			signature.SHA256 = hex.EncodeToString(hasher.Sum(nil))
		}
		snapshot[portable] = signature
	}
	return snapshot, nil
}

func validProviderVersion(value string) bool {
	if value == "" || len(value) > 128 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if unicode.IsLetter(character) || unicode.IsDigit(character) || strings.ContainsRune("._+-", character) {
			continue
		}
		return false
	}
	return true
}

func compareProviderVersions(left, right string) int {
	leftParts, rightParts := strings.FieldsFunc(left, func(r rune) bool { return r == '.' || r == '-' || r == '+' }), strings.FieldsFunc(right, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	limit := len(leftParts)
	if len(rightParts) > limit {
		limit = len(rightParts)
	}
	for index := 0; index < limit; index++ {
		leftPart, rightPart := "0", "0"
		if index < len(leftParts) {
			leftPart = leftParts[index]
		}
		if index < len(rightParts) {
			rightPart = rightParts[index]
		}
		leftNumber, leftErr := strconv.Atoi(leftPart)
		rightNumber, rightErr := strconv.Atoi(rightPart)
		if leftErr == nil && rightErr == nil {
			if leftNumber < rightNumber {
				return -1
			}
			if leftNumber > rightNumber {
				return 1
			}
			continue
		}
		if leftPart < rightPart {
			return -1
		}
		if leftPart > rightPart {
			return 1
		}
	}
	return 0
}
