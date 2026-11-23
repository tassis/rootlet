package java

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStableRuntimeIDs(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "java")
	if err := os.WriteFile(executable, []byte("java"), 0o755); err != nil {
		t.Fatalf("write executable: %v", err)
	}
	first, err := SystemID(executable)
	if err != nil {
		t.Fatalf("SystemID() error = %v", err)
	}
	second, err := SystemID(filepath.Join(root, ".", "java"))
	if err != nil {
		t.Fatalf("SystemID(clean path) error = %v", err)
	}
	if first != second || !strings.HasPrefix(first, "system:local-") {
		t.Fatalf("system IDs = %q and %q", first, second)
	}
	if ManagedID(21) != "managed:temurin-21" {
		t.Fatalf("ManagedID(21) = %q", ManagedID(21))
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "java-link")
		if err := os.Symlink(executable, link); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
		linked, err := SystemID(link)
		if err != nil {
			t.Fatalf("SystemID(symlink) error = %v", err)
		}
		if linked != first {
			t.Fatalf("symlink ID = %q, want %q", linked, first)
		}
	}
}

func TestDiscovererDeduplicatesAndOrdersCandidates(t *testing.T) {
	root := t.TempDir()
	managedRoot := filepath.Join(root, "managed")
	managed21 := writeFakeJava(t, filepath.Join(managedRoot, "temurin-21", "bin", "java"))
	managed17 := writeFakeJava(t, filepath.Join(managedRoot, "temurin-17", "bin", "java"))
	javaHome := filepath.Join(root, "java-home")
	systemHome := writeFakeJava(t, filepath.Join(javaHome, "bin", "java"))
	pathDirectory := filepath.Join(root, "path-java", "bin")
	pathJava := writeFakeJava(t, filepath.Join(pathDirectory, "java"))

	results := map[string]ProbeResult{}
	for path, result := range map[string]ProbeResult{
		managed21:  {Vendor: "Eclipse Adoptium", Version: "21.0.5+11", Major: 21, Architecture: "amd64"},
		managed17:  {Vendor: "Eclipse Adoptium", Version: "17.0.13+11", Major: 17, Architecture: "amd64"},
		systemHome: {Vendor: "OpenJDK", Version: "11.0.25", Major: 11, Architecture: "amd64"},
		pathJava:   {Vendor: "OpenJDK", Version: "8.0.432", Major: 8, Architecture: "amd64"},
	} {
		canonical, err := canonicalPath(path)
		if err != nil {
			t.Fatalf("canonicalPath(%q): %v", path, err)
		}
		results[canonical] = result
	}

	discoverer := &Discoverer{
		GOOS: "linux",
		Env: func(key string) string {
			switch key {
			case "JAVA_HOME":
				return javaHome
			case "PATH":
				return filepath.Join(javaHome, "bin") + string(os.PathListSeparator) + pathDirectory + string(os.PathListSeparator) + pathDirectory
			default:
				return ""
			}
		},
		CommonCandidates: func() []string { return []string{systemHome, pathJava} },
		Probe: func(_ context.Context, executable string) (ProbeResult, error) {
			return results[executable], nil
		},
	}
	inventory, err := discoverer.Inventory(context.Background(), managedRoot)
	if err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	if len(inventory.Runtimes) != 4 {
		t.Fatalf("runtime count = %d, want 4: %+v", len(inventory.Runtimes), inventory.Runtimes)
	}
	wantMajors := []int{21, 17, 11, 8}
	for index, want := range wantMajors {
		if inventory.Runtimes[index].Major != want {
			t.Fatalf("runtime[%d].Major = %d, want %d", index, inventory.Runtimes[index].Major, want)
		}
	}
	if inventory.Runtimes[0].ID != ManagedID(21) || inventory.Runtimes[2].Source != SourceSystem {
		t.Fatalf("runtime ordering/sources = %+v", inventory.Runtimes)
	}
}

func TestDiscovererReportsInvalidManagedSlot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "managed")
	if err := os.MkdirAll(filepath.Join(root, "temurin-21"), 0o755); err != nil {
		t.Fatalf("create slot: %v", err)
	}
	discoverer := &Discoverer{GOOS: "linux", Env: func(string) string { return "" }, CommonCandidates: func() []string { return nil }}
	inventory, err := discoverer.Inventory(context.Background(), root)
	if err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	if len(inventory.Runtimes) != 1 || inventory.Runtimes[0].Valid || inventory.Runtimes[0].Error == "" {
		t.Fatalf("invalid managed runtime = %+v", inventory.Runtimes)
	}
}

func TestDiscovererIgnoresNonCanonicalManagedAliases(t *testing.T) {
	root := t.TempDir()
	writeFakeJava(t, filepath.Join(root, "temurin-021", "bin", "java"))
	discoverer := &Discoverer{GOOS: "linux", Env: func(string) string { return "" }, CommonCandidates: func() []string { return nil }}
	inventory, err := discoverer.Inventory(context.Background(), root)
	if err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	if len(inventory.Runtimes) != 0 {
		t.Fatalf("non-canonical slot was discovered: %+v", inventory.Runtimes)
	}
}

func TestDiscovererBoundsTotalProbeLatency(t *testing.T) {
	root := t.TempDir()
	first := writeFakeJava(t, filepath.Join(root, "one", "java"))
	second := writeFakeJava(t, filepath.Join(root, "two", "java"))
	discoverer := &Discoverer{
		GOOS: "linux", InventoryTimeout: 50 * time.Millisecond,
		Env:              func(string) string { return "" },
		CommonCandidates: func() []string { return []string{first, second} },
		Probe: func(ctx context.Context, _ string) (ProbeResult, error) {
			time.Sleep(250 * time.Millisecond)
			return ProbeResult{}, errors.New("late probe result")
		},
	}
	started := time.Now()
	inventory, err := discoverer.Inventory(context.Background(), filepath.Join(root, "managed"))
	if err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("Inventory() took %v", elapsed)
	}
	if len(inventory.Runtimes) != 2 || inventory.Runtimes[0].Error == "" || inventory.Runtimes[1].Error == "" {
		t.Fatalf("timed out inventory = %+v", inventory.Runtimes)
	}
}

func TestManagedDiscoveryValidatesInstalledMetadata(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*installMetadata)
	}{
		{name: "valid"},
		{name: "wrong id", mutate: func(metadata *installMetadata) { metadata.ID = ManagedID(17) }},
		{name: "wrong source", mutate: func(metadata *installMetadata) { metadata.Source = SourceSystem }},
		{name: "wrong major", mutate: func(metadata *installMetadata) { metadata.Release.Major = 17 }},
		{name: "wrong os", mutate: func(metadata *installMetadata) { metadata.OS = "windows" }},
		{name: "wrong architecture", mutate: func(metadata *installMetadata) { metadata.Architecture = "aarch64" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			runtimeRoot := filepath.Join(root, "temurin-21")
			writeFakeJava(t, filepath.Join(runtimeRoot, "bin", "java"))
			metadata := installMetadata{
				ID: ManagedID(21), Source: SourceManaged, Major: 21,
				Release:      Release{Major: 21, ReleaseName: "jdk-21.0.5+11", Version: "21.0.5+11", PackageName: "runtime.tar.gz"},
				Architecture: "x64", OS: "linux",
			}
			if test.mutate != nil {
				test.mutate(&metadata)
			}
			data, err := json.Marshal(metadata)
			if err != nil {
				t.Fatalf("marshal metadata: %v", err)
			}
			if err := os.WriteFile(filepath.Join(runtimeRoot, metadataFileName), data, 0o600); err != nil {
				t.Fatalf("write metadata: %v", err)
			}
			discoverer := &Discoverer{
				GOOS: "linux", GOARCH: "amd64", Env: func(string) string { return "" }, CommonCandidates: func() []string { return nil },
				Probe: func(context.Context, string) (ProbeResult, error) {
					return ProbeResult{Vendor: "Eclipse Adoptium", Version: "21.0.5+11", Major: 21, Architecture: "amd64"}, nil
				},
			}
			inventory, err := discoverer.Inventory(context.Background(), root)
			if err != nil {
				t.Fatalf("Inventory() error = %v", err)
			}
			descriptor := inventory.Runtimes[0]
			if test.mutate == nil {
				if descriptor.InstalledRelease == nil || descriptor.Error != "" {
					t.Fatalf("valid metadata descriptor = %+v", descriptor)
				}
			} else if descriptor.InstalledRelease != nil || descriptor.Error == "" || !descriptor.Valid {
				t.Fatalf("invalid metadata descriptor = %+v", descriptor)
			}
		})
	}
}

func TestReadInstallMetadataRejectsUnsafeAndMalformedFiles(t *testing.T) {
	valid := `{"id":"managed:temurin-21","source":"managed","major":21,"release":{"major":21,"releaseName":"jdk-21","version":"21","packageName":"runtime.tar.gz"},"architecture":"x64","os":"linux"}`
	for _, test := range []struct {
		name string
		data string
	}{
		{name: "unknown field", data: strings.TrimSuffix(valid, "}") + `,"unexpected":true}`},
		{name: "oversized", data: strings.Repeat("x", maxInstallMetadataBytes+1)},
		{name: "long field", data: strings.Replace(valid, `"version":"21"`, `"version":"`+strings.Repeat("x", 513)+`"`, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, metadataFileName), []byte(test.data), 0o600); err != nil {
				t.Fatalf("write metadata: %v", err)
			}
			if _, err := readInstallMetadata(root); err == nil {
				t.Fatal("readInstallMetadata() accepted malformed metadata")
			}
		})
	}
	if runtime.GOOS != "windows" {
		root := t.TempDir()
		target := filepath.Join(root, "target")
		if err := os.WriteFile(target, []byte(valid), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(root, metadataFileName)); err != nil {
			t.Fatalf("create metadata symlink: %v", err)
		}
		if _, err := readInstallMetadata(root); err == nil {
			t.Fatal("readInstallMetadata() accepted symlink")
		}
	}
}

func writeFakeJava(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create Java directory: %v", err)
	}
	if err := os.WriteFile(path, []byte("java"), 0o755); err != nil {
		t.Fatalf("write Java executable: %v", err)
	}
	return path
}
