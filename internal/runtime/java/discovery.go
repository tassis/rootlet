package java

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	metadataFileName        = ".rootlet-runtime.json"
	currentReleaseFileName  = ".current"
	maxInstallMetadataBytes = 16 << 10
	defaultInventoryTimeout = 15 * time.Second
)

var managedDirectoryPattern = regexp.MustCompile(`^temurin-([1-9][0-9]*)$`)

type Discoverer struct {
	GOOS             string
	GOARCH           string
	Env              func(string) string
	Probe            ProbeFunc
	CommonCandidates func() []string
	InventoryTimeout time.Duration
}

func NewDiscoverer() *Discoverer {
	return &Discoverer{
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		Env:    os.Getenv,
		Probe:  Probe,
	}
}

func (d *Discoverer) Inventory(ctx context.Context, managedRoot string) (Inventory, error) {
	timeout := d.InventoryTimeout
	if timeout <= 0 {
		timeout = defaultInventoryTimeout
	}
	inventoryContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	managed, err := d.discoverManaged(inventoryContext, managedRoot)
	if err != nil {
		return Inventory{}, err
	}
	system := d.discoverSystem(inventoryContext, managed)
	return Inventory{Runtimes: append(managed, system...)}, nil
}

func SystemID(executable string) (string, error) {
	canonical, err := canonicalPath(executable)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(pathKey(canonical, runtime.GOOS)))
	return "system:local-" + hex.EncodeToString(digest[:8]), nil
}

func (d *Discoverer) discoverManaged(ctx context.Context, root string) ([]Descriptor, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []Descriptor{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read managed Java directory: %w", err)
	}
	result := make([]Descriptor, 0)
	for _, entry := range entries {
		match := managedDirectoryPattern.FindStringSubmatch(entry.Name())
		if len(match) == 0 || !entry.IsDir() {
			continue
		}
		major, parseErr := strconv.Atoi(match[1])
		if parseErr != nil || entry.Name() != fmt.Sprintf("temurin-%d", major) {
			continue
		}
		home := filepath.Join(root, entry.Name())
		runtimeRoot, rootErr := currentReleaseRoot(home)
		executable, findErr := "", rootErr
		if rootErr == nil {
			executable, findErr = findJavaExecutable(runtimeRoot, d.goos())
		}
		descriptor := Descriptor{
			ID:          ManagedID(major),
			DisplayName: fmt.Sprintf("Eclipse Temurin %d", major),
			Major:       major,
			Source:      SourceManaged,
			Executable:  executable,
		}
		metadata, metadataErr := installMetadata{}, rootErr
		if rootErr == nil {
			metadata, metadataErr = readInstallMetadata(runtimeRoot)
		}
		if findErr != nil {
			descriptor.Error = findErr.Error()
			result = append(result, descriptor)
			continue
		}
		d.applyProbe(ctx, &descriptor)
		if descriptor.Valid && descriptor.Major != major {
			descriptor.Valid = false
			descriptor.Error = fmt.Sprintf("managed slot expects Java %d but contains Java %d", major, descriptor.Major)
			descriptor.Major = major
		}
		if descriptor.Valid {
			if metadataErr == nil {
				metadataErr = d.validateInstallMetadata(metadata, descriptor)
			}
			if metadataErr == nil {
				release := metadata.Release
				descriptor.InstalledRelease = &release
			} else if !errors.Is(metadataErr, os.ErrNotExist) {
				descriptor.Error = "installed release metadata is invalid"
			}
		}
		result = append(result, descriptor)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Major != result[j].Major {
			return result[i].Major > result[j].Major
		}
		return result[i].Executable < result[j].Executable
	})
	return result, nil
}

func (d *Discoverer) discoverSystem(ctx context.Context, managed []Descriptor) []Descriptor {
	seen := make(map[string]bool)
	for _, descriptor := range managed {
		if descriptor.Executable != "" {
			if canonical, err := canonicalPath(descriptor.Executable); err == nil {
				seen[pathKey(canonical, d.goos())] = true
			}
		}
	}
	result := make([]Descriptor, 0)
	for _, candidate := range d.systemCandidates() {
		canonical, err := canonicalPath(candidate)
		if err != nil || seen[pathKey(canonical, d.goos())] {
			continue
		}
		seen[pathKey(canonical, d.goos())] = true
		id, err := systemIDForPath(canonical, d.goos())
		if err != nil {
			continue
		}
		descriptor := Descriptor{
			ID:          id,
			DisplayName: "System Java",
			Source:      SourceSystem,
			Executable:  canonical,
		}
		d.applyProbe(ctx, &descriptor)
		if descriptor.Valid {
			descriptor.DisplayName = systemDisplayName(descriptor)
		}
		result = append(result, descriptor)
	}
	return result
}

func (d *Discoverer) applyProbe(ctx context.Context, descriptor *Descriptor) {
	probe := d.Probe
	if probe == nil {
		probe = Probe
	}
	if err := ctx.Err(); err != nil {
		descriptor.Error = err.Error()
		return
	}
	type probeResponse struct {
		result ProbeResult
		err    error
	}
	response := make(chan probeResponse, 1)
	go func() {
		result, err := probe(ctx, descriptor.Executable)
		response <- probeResponse{result: result, err: err}
	}()
	var result ProbeResult
	var err error
	select {
	case completed := <-response:
		result, err = completed.result, completed.err
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		descriptor.Error = err.Error()
		return
	}
	descriptor.Valid = true
	descriptor.Vendor = result.Vendor
	descriptor.Version = result.Version
	descriptor.Major = result.Major
	descriptor.Architecture = result.Architecture
}

func (d *Discoverer) systemCandidates() []string {
	executable := javaExecutableName(d.goos())
	result := make([]string, 0)
	if javaHome := strings.TrimSpace(d.getenv("JAVA_HOME")); javaHome != "" {
		result = append(result, filepath.Join(javaHome, "bin", executable))
	}
	for _, directory := range filepath.SplitList(d.getenv("PATH")) {
		if directory != "" {
			result = append(result, filepath.Join(directory, executable))
		}
	}
	common := d.CommonCandidates
	if common == nil {
		common = func() []string { return commonJavaCandidates(d.goos(), d.getenv) }
	}
	result = append(result, common()...)
	return result
}

func (d *Discoverer) getenv(key string) string {
	if d.Env == nil {
		return os.Getenv(key)
	}
	return d.Env(key)
}

func (d *Discoverer) goos() string {
	if d.GOOS == "" {
		return runtime.GOOS
	}
	return d.GOOS
}

func commonJavaCandidates(goos string, getenv func(string) string) []string {
	patterns := []string{}
	switch goos {
	case "windows":
		for _, root := range []string{getenv("ProgramFiles"), getenv("ProgramFiles(x86)"), getenv("LOCALAPPDATA")} {
			if root != "" {
				patterns = append(patterns,
					filepath.Join(root, "Eclipse Adoptium", "*", "bin", "java.exe"),
					filepath.Join(root, "Java", "*", "bin", "java.exe"),
				)
			}
		}
	case "darwin":
		patterns = append(patterns,
			"/Library/Java/JavaVirtualMachines/*/Contents/Home/bin/java",
			filepath.Join(getenv("HOME"), "Library", "Java", "JavaVirtualMachines", "*", "Contents", "Home", "bin", "java"),
			"/usr/bin/java",
		)
	default:
		patterns = append(patterns,
			"/usr/lib/jvm/*/bin/java",
			"/usr/java/*/bin/java",
			"/opt/java/*/bin/java",
			"/usr/local/bin/java",
			"/usr/bin/java",
		)
	}
	result := make([]string, 0)
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		sort.Strings(matches)
		result = append(result, matches...)
	}
	return result
}

func findJavaExecutable(root, goos string) (string, error) {
	name := javaExecutableName(goos)
	for _, relative := range []string{filepath.Join("bin", name), filepath.Join("Contents", "Home", "bin", name)} {
		candidate := filepath.Join(root, relative)
		if regularExecutable(candidate, goos) {
			return canonicalPath(candidate)
		}
	}
	var found string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if found != "" || entry.IsDir() || !strings.EqualFold(entry.Name(), name) || filepath.Base(filepath.Dir(path)) != "bin" {
			return nil
		}
		if regularExecutable(path, goos) {
			found = path
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("inspect managed runtime: %w", err)
	}
	if found == "" {
		return "", errors.New("Java executable is missing")
	}
	return canonicalPath(found)
}

func currentReleaseRoot(slot string) (string, error) {
	pointerPath := filepath.Join(slot, currentReleaseFileName)
	data, err := readSmallRegularFile(pointerPath, 256)
	if errors.Is(err, os.ErrNotExist) {
		return slot, nil
	}
	if err != nil {
		return "", fmt.Errorf("read managed Java release pointer: %w", err)
	}
	release := strings.TrimSpace(string(data))
	if release == "" || release == "." || release == ".." || filepath.Base(release) != release || strings.ContainsAny(release, `/\\`) {
		return "", errors.New("managed Java release pointer is invalid")
	}
	releases := filepath.Join(slot, "releases")
	releasesInfo, err := os.Lstat(releases)
	if err != nil || !releasesInfo.IsDir() || releasesInfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("managed Java releases directory is invalid")
	}
	root := filepath.Join(releases, release)
	info, err := os.Lstat(root)
	if err != nil {
		return "", errors.New("managed Java release is missing")
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("managed Java release is invalid")
	}
	realSlot, err := filepath.EvalSymlinks(slot)
	if err != nil {
		return "", errors.New("managed Java slot is invalid")
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errors.New("managed Java release is invalid")
	}
	relative, err := filepath.Rel(realSlot, realRoot)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("managed Java release resolves outside its slot")
	}
	return root, nil
}

func readSmallRegularFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	fileInfo, statErr := file.Stat()
	pathInfo, lstatErr := os.Lstat(path)
	if statErr != nil || lstatErr != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() || !os.SameFile(fileInfo, pathInfo) {
		return nil, errors.New("file is not a stable regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds the size limit")
	}
	return data, nil
}

func regularExecutable(path, goos string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return goos == "windows" || info.Mode().Perm()&0o111 != 0
}

func canonicalPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("Java executable is not a regular file")
	}
	return filepath.Clean(resolved), nil
}

func systemIDForPath(canonical, goos string) (string, error) {
	if canonical == "" {
		return "", errors.New("canonical Java executable path is required")
	}
	digest := sha256.Sum256([]byte(pathKey(canonical, goos)))
	return "system:local-" + hex.EncodeToString(digest[:8]), nil
}

func pathKey(path, goos string) string {
	path = filepath.Clean(path)
	if goos == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func javaExecutableName(goos string) string {
	if goos == "windows" {
		return "java.exe"
	}
	return "java"
}

func systemDisplayName(descriptor Descriptor) string {
	name := strings.TrimSpace(descriptor.Vendor)
	if name == "" {
		name = "Java"
	}
	return fmt.Sprintf("%s %d (System)", name, descriptor.Major)
}

type installMetadata struct {
	ID           string  `json:"id"`
	Source       string  `json:"source"`
	Major        int     `json:"major"`
	Release      Release `json:"release"`
	Architecture string  `json:"architecture"`
	OS           string  `json:"os"`
}

func readInstallMetadata(root string) (installMetadata, error) {
	data, err := readSmallRegularFile(filepath.Join(root, metadataFileName), maxInstallMetadataBytes)
	if err != nil {
		return installMetadata{}, err
	}
	var metadata installMetadata
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&metadata); err != nil {
		return installMetadata{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return installMetadata{}, errors.New("installed metadata contains multiple JSON values")
	}
	if err := validateInstallMetadataShape(metadata); err != nil {
		return installMetadata{}, err
	}
	return metadata, nil
}

func validateInstallMetadataShape(metadata installMetadata) error {
	if metadata.ID == "" || len(metadata.ID) > 128 || metadata.Source == "" || len(metadata.Source) > 32 || metadata.Major <= 0 ||
		metadata.Release.Major <= 0 || metadata.Release.ReleaseName == "" || len(metadata.Release.ReleaseName) > 512 ||
		metadata.Release.Version == "" || len(metadata.Release.Version) > 512 || metadata.Release.PackageName == "" || len(metadata.Release.PackageName) > 512 ||
		metadata.Architecture == "" || len(metadata.Architecture) > 64 || metadata.OS == "" || len(metadata.OS) > 64 {
		return errors.New("installed metadata fields are invalid")
	}
	return nil
}

func (d *Discoverer) validateInstallMetadata(metadata installMetadata, descriptor Descriptor) error {
	if metadata.ID != descriptor.ID || metadata.Source != SourceManaged || metadata.Major != descriptor.Major || metadata.Release.Major != descriptor.Major {
		return errors.New("installed metadata does not match the managed slot")
	}
	wantOS, err := adoptiumOS(d.goos())
	if err != nil || metadata.OS != wantOS {
		return errors.New("installed metadata does not match the operating system")
	}
	wantArchitecture, err := adoptiumArchitecture(d.goarch())
	if err != nil || metadata.Architecture != wantArchitecture || !probeArchitectureMatches(metadata.Architecture, descriptor.Architecture) {
		return errors.New("installed metadata does not match the runtime architecture")
	}
	if err := validatePackageArchiveName(metadata.Release.PackageName, d.goos()); err != nil {
		return err
	}
	return nil
}

func (d *Discoverer) goarch() string {
	if d.GOARCH == "" {
		return runtime.GOARCH
	}
	return d.GOARCH
}

func probeArchitectureMatches(packageArchitecture, probeArchitecture string) bool {
	probeArchitecture = strings.ToLower(strings.TrimSpace(probeArchitecture))
	aliases := map[string][]string{
		"x64":     {"amd64", "x86_64", "x64"},
		"x32":     {"386", "x86", "i386"},
		"aarch64": {"arm64", "aarch64"},
		"arm":     {"arm"},
		"ppc64le": {"ppc64le"},
		"s390x":   {"s390x"},
	}
	for _, alias := range aliases[packageArchitecture] {
		if probeArchitecture == alias {
			return true
		}
	}
	return false
}
