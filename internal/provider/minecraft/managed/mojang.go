package managed

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

const MojangVersionManifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

type Mojang struct{ HTTP *HTTP }

type MinecraftReleaseCatalog struct {
	LatestRelease string   `json:"latestRelease"`
	Versions      []string `json:"versions"`
}

type VanillaResolution struct {
	Artifact  Artifact
	JavaMajor *int
	Size      int64
}

type VanillaPreparation struct {
	Acquisition Acquisition
	Launch      rootletinstance.GeneratedLaunch
	JavaMajor   *int
}

func (m Mojang) ReleaseCatalog(ctx context.Context) (MinecraftReleaseCatalog, error) {
	if m.HTTP == nil {
		return MinecraftReleaseCatalog{}, errors.New("Mojang HTTP transport is not configured")
	}
	document, err := m.HTTP.JSON(ctx, MojangVersionManifestURL)
	if err != nil {
		return MinecraftReleaseCatalog{}, err
	}
	var manifest struct {
		Latest struct {
			Release string `json:"release"`
		} `json:"latest"`
		Versions []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(document.Data, &manifest); err != nil {
		return MinecraftReleaseCatalog{}, &PolicyError{Message: "parse Mojang version manifest: " + err.Error()}
	}
	latest := strings.TrimSpace(manifest.Latest.Release)
	if latest == "" {
		return MinecraftReleaseCatalog{}, &PolicyError{Message: "Mojang version manifest has no latest release"}
	}
	versions := make([]string, 0, len(manifest.Versions))
	seen := make(map[string]struct{}, len(manifest.Versions))
	for _, candidate := range manifest.Versions {
		id := strings.TrimSpace(candidate.ID)
		if candidate.Type != "release" || id == "" || len(id) > 64 || strings.ContainsAny(id, "\r\n\t") {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		versions = append(versions, id)
	}
	if _, exists := seen[latest]; !exists {
		return MinecraftReleaseCatalog{}, &PolicyError{Message: "Mojang latest release is absent from the release catalog"}
	}
	ordered := make([]string, 0, len(versions))
	ordered = append(ordered, latest)
	for _, version := range versions {
		if version != latest {
			ordered = append(ordered, version)
		}
	}
	return MinecraftReleaseCatalog{LatestRelease: latest, Versions: ordered}, nil
}

func (m Mojang) ResolveVanilla(ctx context.Context, version string) (VanillaResolution, error) {
	if m.HTTP == nil {
		return VanillaResolution{}, errors.New("Mojang HTTP transport is not configured")
	}
	manifestDocument, err := m.HTTP.JSON(ctx, MojangVersionManifestURL)
	if err != nil {
		return VanillaResolution{}, err
	}
	var manifest struct {
		Versions []struct {
			ID, URL, SHA1 string
		} `json:"versions"`
	}
	if err := json.Unmarshal(manifestDocument.Data, &manifest); err != nil {
		return VanillaResolution{}, &PolicyError{Message: "parse Mojang version manifest: " + err.Error()}
	}
	var selected struct{ ID, URL, SHA1 string }
	for _, candidate := range manifest.Versions {
		if candidate.ID == version {
			selected = candidate
			break
		}
	}
	if selected.ID == "" {
		return VanillaResolution{}, &PolicyError{Message: fmt.Sprintf("Mojang version %q was not found", version)}
	}
	if !validDigestString(selected.SHA1, sha1.Size) {
		return VanillaResolution{}, &PolicyError{Message: "Mojang version metadata SHA-1 is invalid"}
	}
	versionDocument, err := m.HTTP.JSON(ctx, selected.URL)
	if err != nil {
		return VanillaResolution{}, err
	}
	actualMetadata := sha1.Sum(versionDocument.Data)
	if hex.EncodeToString(actualMetadata[:]) != selected.SHA1 {
		return VanillaResolution{}, &IntegrityError{Expected: selected.SHA1, Actual: hex.EncodeToString(actualMetadata[:])}
	}
	var metadata struct {
		ID        string `json:"id"`
		Downloads struct {
			Server *struct {
				URL, SHA1 string
				Size      int64
			} `json:"server"`
		} `json:"downloads"`
		JavaVersion *struct {
			MajorVersion int `json:"majorVersion"`
		} `json:"javaVersion"`
	}
	if err := json.Unmarshal(versionDocument.Data, &metadata); err != nil {
		return VanillaResolution{}, &PolicyError{Message: "parse Mojang version metadata: " + err.Error()}
	}
	if metadata.ID != version || metadata.Downloads.Server == nil || metadata.Downloads.Server.Size <= 0 {
		return VanillaResolution{}, &PolicyError{Message: "Mojang version metadata has no valid server download"}
	}
	var javaMajor *int
	if metadata.JavaVersion != nil {
		if metadata.JavaVersion.MajorVersion <= 0 {
			return VanillaResolution{}, &PolicyError{Message: "Mojang javaVersion.majorVersion must be positive when present"}
		}
		major := metadata.JavaVersion.MajorVersion
		javaMajor = &major
	}
	server := metadata.Downloads.Server
	artifact := Artifact{ID: vanillaArtifactID(version, server.Size, javaMajor), URL: server.URL, Integrity: Integrity{Algorithm: IntegritySHA1, Value: server.SHA1}}
	if err := ValidateProviderArtifact(artifact); err != nil {
		return VanillaResolution{}, &PolicyError{Message: err.Error()}
	}
	return VanillaResolution{Artifact: artifact, JavaMajor: javaMajor, Size: server.Size}, nil
}

func PrepareVanilla(ctx context.Context, acquirer *Acquirer, expected instanceconfig.State, locked *Artifact, version string) (VanillaPreparation, error) {
	var resolved VanillaResolution
	acquisition, err := acquirer.Acquire(ctx, expected, locked, func(ctx context.Context) (Artifact, error) {
		var resolveErr error
		resolved, resolveErr = (Mojang{HTTP: acquirer.HTTP}).ResolveVanilla(ctx, version)
		return resolved.Artifact, resolveErr
	})
	if err != nil {
		return VanillaPreparation{}, err
	}
	size, javaMajor, err := parseVanillaArtifactID(acquisition.Artifact.ID, version)
	if err != nil {
		return VanillaPreparation{}, err
	}
	info, err := os.Stat(acquisition.CachePath)
	if err != nil || info.Size() != size {
		return VanillaPreparation{}, &PolicyError{Message: "verified Vanilla server size does not match locked Mojang metadata"}
	}
	relative, err := filepath.Rel(acquirer.Cache.root, acquisition.CachePath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return VanillaPreparation{}, errors.New("verified Vanilla cache path escapes the Instance root")
	}
	portable := filepath.ToSlash(relative)
	return VanillaPreparation{Acquisition: acquisition, Launch: rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &portable}, JavaMajor: javaMajor}, nil
}

func vanillaArtifactID(version string, size int64, javaMajor *int) string {
	java := "unknown"
	if javaMajor != nil {
		java = strconv.Itoa(*javaMajor)
	}
	return fmt.Sprintf("mojang-server:%s:size=%d:java=%s", version, size, java)
}

func parseVanillaArtifactID(id, version string) (int64, *int, error) {
	prefix := "mojang-server:" + version + ":size="
	if !strings.HasPrefix(id, prefix) {
		return 0, nil, &PolicyError{Message: "locked Mojang artifact ID does not match the declared version"}
	}
	parts := strings.Split(strings.TrimPrefix(id, prefix), ":java=")
	if len(parts) != 2 {
		return 0, nil, &PolicyError{Message: "locked Mojang artifact ID is malformed"}
	}
	size, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || size <= 0 {
		return 0, nil, &PolicyError{Message: "locked Mojang artifact size is invalid"}
	}
	if parts[1] == "unknown" {
		return size, nil, nil
	}
	major, err := strconv.Atoi(parts[1])
	if err != nil || major <= 0 {
		return 0, nil, &PolicyError{Message: "locked Mojang Java major is invalid"}
	}
	return size, &major, nil
}

func VanillaLockedRequirements(artifact Artifact, version string) (int64, *int, error) {
	return parseVanillaArtifactID(artifact.ID, version)
}

func validDigestString(value string, size int) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value && len(value) == size*2 && len(decoded) == size
}
