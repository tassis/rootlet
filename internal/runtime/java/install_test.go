package java

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type catalogStub struct {
	asset Package
	err   error
}

func (c catalogStub) Catalog(context.Context) (Catalog, error) { return Catalog{}, c.err }
func (c catalogStub) Latest(context.Context, int) (Package, error) {
	return c.asset, c.err
}

func TestInstallerRejectsChecksumMismatch(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: "java", mode: 0o755}})
	asset := testPackage(21, "runtime.tar.gz", archive)
	asset.Checksum = strings.Repeat("0", 64)
	installer := testInstaller(asset, archive, "linux")
	root := t.TempDir()
	_, err := installer.Install(context.Background(), root, 21)
	var integrityErr *IntegrityError
	if err == nil || !errorsAs(err, &integrityErr) || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Install() error = %T %v, want checksum IntegrityError", err, err)
	}
	if downloads, _ := filepath.Glob(filepath.Join(root, ".java-download-*")); len(downloads) != 0 {
		t.Fatalf("failed download files remain: %v", downloads)
	}
}

func TestInstallerRejectsDownloadSizeMismatchAndCleansTemporaryFile(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: "java", mode: 0o755}})
	asset := testPackage(21, "runtime.tar.gz", archive)
	asset.Size++
	root := t.TempDir()
	_, err := testInstaller(asset, archive, "linux").Install(context.Background(), root, 21)
	var integrityErr *IntegrityError
	if err == nil || !errorsAs(err, &integrityErr) || !strings.Contains(err.Error(), "size") {
		t.Fatalf("Install() error = %T %v, want size IntegrityError", err, err)
	}
	if downloads, _ := filepath.Glob(filepath.Join(root, ".java-download-*")); len(downloads) != 0 {
		t.Fatalf("failed download files remain: %v", downloads)
	}
}

func TestArchiveExtractionRejectsTraversalAndLinks(t *testing.T) {
	for _, test := range []struct {
		name    string
		archive []byte
	}{
		{name: "tar traversal", archive: makeTarGZ(t, []tarFixture{{name: "../outside", body: "bad", mode: 0o644}})},
		{name: "tar backslash traversal", archive: makeTarGZ(t, []tarFixture{{name: `..\outside`, body: "bad", mode: 0o644}})},
		{name: "tar absolute path", archive: makeTarGZ(t, []tarFixture{{name: "/outside", body: "bad", mode: 0o644}})},
		{name: "tar symlink", archive: makeTarGZ(t, []tarFixture{{name: "jdk/link", link: "../../outside", typeflag: tar.TypeSymlink, mode: 0o777}})},
		{name: "tar hardlink", archive: makeTarGZ(t, []tarFixture{{name: "jdk/link", link: "jdk/file", typeflag: tar.TypeLink, mode: 0o777}})},
		{name: "tar special file", archive: makeTarGZ(t, []tarFixture{{name: "jdk/device", typeflag: tar.TypeChar, mode: 0o600}})},
	} {
		t.Run(test.name, func(t *testing.T) {
			archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
			if err := os.WriteFile(archivePath, test.archive, 0o600); err != nil {
				t.Fatalf("write archive: %v", err)
			}
			err := extractTarGZ(archivePath, filepath.Join(t.TempDir(), "extract"))
			var integrityErr *IntegrityError
			if err == nil || !errorsAs(err, &integrityErr) {
				t.Fatalf("extractTarGZ() error = %T %v, want IntegrityError", err, err)
			}
		})
	}

	zipArchive := makeZIP(t, []zipFixture{{name: "../outside", body: "bad"}})
	zipPath := filepath.Join(t.TempDir(), "runtime.zip")
	if err := os.WriteFile(zipPath, zipArchive, 0o600); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	if err := extractZIP(zipPath, filepath.Join(t.TempDir(), "extract")); err == nil {
		t.Fatal("extractZIP() accepted path traversal")
	}

	symlinkZip := makeZIP(t, []zipFixture{{name: "jdk/link", body: "target", mode: os.ModeSymlink | 0o777}})
	symlinkPath := filepath.Join(t.TempDir(), "symlink.zip")
	if err := os.WriteFile(symlinkPath, symlinkZip, 0o600); err != nil {
		t.Fatalf("write symlink zip: %v", err)
	}
	if err := extractZIP(symlinkPath, filepath.Join(t.TempDir(), "extract")); err == nil {
		t.Fatal("extractZIP() accepted a symlink")
	}

	duplicateZip := makeZIP(t, []zipFixture{{name: "jdk/file", body: "one"}, {name: "jdk/file", body: "two"}})
	duplicatePath := filepath.Join(t.TempDir(), "duplicate.zip")
	if err := os.WriteFile(duplicatePath, duplicateZip, 0o600); err != nil {
		t.Fatalf("write duplicate zip: %v", err)
	}
	if err := extractZIP(duplicatePath, filepath.Join(t.TempDir(), "extract")); err == nil {
		t.Fatal("extractZIP() accepted duplicate entries")
	}
}

func TestTarSymlinkMaterializesAdoptiumLicenseAsRegularFile(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{
		{name: "jdk/legal/java.xml/LICENSE", link: "../java.base/LICENSE", typeflag: tar.TypeSymlink, mode: 0o777},
		{name: "jdk/legal/java.base/LICENSE", body: "GPL notice", mode: 0o644},
	})
	archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	destination := filepath.Join(t.TempDir(), "extract")
	if err := extractTarGZForOS(archivePath, destination, "linux"); err != nil {
		t.Fatalf("extractTarGZForOS() error = %v", err)
	}
	materialized := filepath.Join(destination, "jdk", "legal", "java.xml", "LICENSE")
	info, err := os.Lstat(materialized)
	if err != nil {
		t.Fatalf("lstat materialized license: %v", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("materialized license mode = %v, want regular non-symlink", info.Mode())
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("materialized license mode = %04o, want 0644", got)
	}
	if data, err := os.ReadFile(materialized); err != nil || string(data) != "GPL notice" {
		t.Fatalf("materialized license = %q, %v", data, err)
	}
}

func TestTarSymlinkRejectsUnsafeTargets(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		fixtures []tarFixture
	}{
		{name: "absolute", goos: "linux", fixtures: []tarFixture{
			{name: "jdk/base", body: "base", mode: 0o644},
			{name: "jdk/link", link: "/jdk/base", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "escaping", goos: "linux", fixtures: []tarFixture{
			{name: "jdk/link", link: "../../outside", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "missing", goos: "linux", fixtures: []tarFixture{
			{name: "jdk/link", link: "missing", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "directory", goos: "linux", fixtures: []tarFixture{
			{name: "jdk/legal", typeflag: tar.TypeDir, mode: 0o755},
			{name: "jdk/link", link: "legal", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "symlink chain", goos: "linux", fixtures: []tarFixture{
			{name: "jdk/base", body: "base", mode: 0o644},
			{name: "jdk/alias", link: "base", typeflag: tar.TypeSymlink, mode: 0o777},
			{name: "jdk/link", link: "alias", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "windows target alias", goos: "windows", fixtures: []tarFixture{
			{name: "jdk/link", link: "CON", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
		{name: "windows case duplicate", goos: "windows", fixtures: []tarFixture{
			{name: "jdk/legal/LICENSE", body: "base", mode: 0o644},
			{name: "JDK/LEGAL/license", link: "LICENSE", typeflag: tar.TypeSymlink, mode: 0o777},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
			if err := os.WriteFile(archivePath, makeTarGZ(t, test.fixtures), 0o600); err != nil {
				t.Fatalf("write archive: %v", err)
			}
			err := extractTarGZForOS(archivePath, filepath.Join(t.TempDir(), "extract"), test.goos)
			var integrityErr *IntegrityError
			if err == nil || !errorsAs(err, &integrityErr) {
				t.Fatalf("extractTarGZForOS() error = %T %v, want IntegrityError", err, err)
			}
		})
	}
}

func TestTarSymlinkMaterializationCountsCopiedBytes(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{
		{name: "jdk/base", body: "1234", mode: 0o644},
		{name: "jdk/copy", link: "base", typeflag: tar.TypeSymlink, mode: 0o777},
	})
	archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	err := extractTarGZForOSWithLimit(archivePath, filepath.Join(t.TempDir(), "extract"), "linux", 7)
	var integrityErr *IntegrityError
	if err == nil || !errorsAs(err, &integrityErr) || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("extractTarGZForOSWithLimit() error = %T %v, want size-limit IntegrityError", err, err)
	}
}

func TestWindowsArchivePathValidation(t *testing.T) {
	for _, name := range []string{
		`jdk/file:stream`, `C:/jdk/bin/java.exe`, `jdk/CON`, `jdk/con.txt`, `jdk/AUX`, `jdk/NUL.bin`,
		`jdk/COM1.dll`, `jdk/LPT9`, `jdk/COM¹`, `jdk/trailing.`, `jdk/trailing `,
	} {
		if _, _, err := safeArchivePathForOS(t.TempDir(), name, "windows"); err == nil {
			t.Fatalf("safeArchivePathForOS() accepted %q", name)
		}
	}
	if _, _, err := safeArchivePathForOS(t.TempDir(), "jdk/bin/java.exe", "windows"); err != nil {
		t.Fatalf("safeArchivePathForOS() rejected normal path: %v", err)
	}

	archive := makeZIP(t, []zipFixture{{name: "JDK/Bin/Java.exe", body: "one"}, {name: "jdk/bin/java.exe", body: "two"}})
	archivePath := filepath.Join(t.TempDir(), "runtime.zip")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if err := extractZIPForOS(archivePath, filepath.Join(t.TempDir(), "extract"), "windows"); err == nil {
		t.Fatal("extractZIPForOS() accepted case-insensitive duplicate paths")
	}
}

func TestInstallerNormalizesHostileArchiveModes(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{
		{name: "jdk", mode: 0o777, typeflag: tar.TypeDir},
		{name: "jdk/bin", mode: 0o777, typeflag: tar.TypeDir},
		{name: "jdk/bin/java", body: "java", mode: 0o777},
		{name: "jdk/legal", mode: 0o777, typeflag: tar.TypeDir},
		{name: "jdk/legal/LICENSE", body: "license", mode: 0o666},
	})
	root := t.TempDir()
	if _, err := testInstaller(testPackage(21, "runtime.tar.gz", archive), archive, "linux").Install(context.Background(), root, 21); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	installedRoot, err := currentReleaseRoot(filepath.Join(root, "temurin-21"))
	if err != nil {
		t.Fatalf("currentReleaseRoot() error = %v", err)
	}
	err = filepath.Walk(filepath.Join(root, "temurin-21"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o022 != 0 {
			t.Errorf("%s mode = %04o, has group/other write bits", path, info.Mode().Perm())
		}
		if info.IsDir() && info.Mode().Perm()&0o700 != 0o700 {
			t.Errorf("%s mode = %04o, lacks owner directory access", path, info.Mode().Perm())
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o600 != 0o600 {
			t.Errorf("%s mode = %04o, lacks owner file access", path, info.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk installed runtime: %v", err)
	}
	javaInfo, err := os.Stat(filepath.Join(installedRoot, "bin", "java"))
	if err != nil || javaInfo.Mode().Perm()&0o100 == 0 {
		t.Fatalf("Java executable mode = %v, %v", javaInfo, err)
	}
}

func TestWriteInstallMetadataSetsOwnerOnlyModeAndPropagatesChmodFailure(t *testing.T) {
	metadata := installMetadata{
		ID: ManagedID(21), Source: SourceManaged, Major: 21,
		Release:      Release{Major: 21, ReleaseName: "jdk-21", Version: "21", PackageName: "runtime.tar.gz"},
		Architecture: "x64", OS: "linux",
	}
	root := t.TempDir()
	if err := writeInstallMetadata(root, metadata); err != nil {
		t.Fatalf("writeInstallMetadata() error = %v", err)
	}
	info, err := os.Stat(filepath.Join(root, metadataFileName))
	if err != nil {
		t.Fatalf("stat metadata: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("metadata mode = %04o, want 0600", got)
	}

	wantErr := errors.New("chmod failed")
	failedRoot := t.TempDir()
	err = writeInstallMetadataWithChmod(failedRoot, metadata, func(_ *os.File, mode os.FileMode) error {
		if mode != 0o600 {
			t.Fatalf("chmod mode = %04o, want 0600", mode)
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("writeInstallMetadataWithChmod() error = %v, want %v", err, wantErr)
	}
}

func TestInstallerInstallsTarGZAndPreservesRuntimeFiles(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{
		{name: "jdk-21/bin/java", body: "java", mode: 0o755},
		{name: "jdk-21/legal/java.xml/LICENSE", link: "../java.base/LICENSE", typeflag: tar.TypeSymlink, mode: 0o777},
		{name: "jdk-21/legal/java.base/LICENSE", body: "GPL notice", mode: 0o644},
		{name: "jdk-21/release", body: "JAVA_VERSION=21", mode: 0o644},
	})
	asset := testPackage(21, "OpenJDK21U-jre.tar.gz", archive)
	root := t.TempDir()
	descriptor, err := testInstaller(asset, archive, "linux").Install(context.Background(), root, 21)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if descriptor.ID != ManagedID(21) || !descriptor.Valid || descriptor.InstalledRelease == nil {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	installedRoot, err := currentReleaseRoot(filepath.Join(root, "temurin-21"))
	if err != nil {
		t.Fatalf("currentReleaseRoot() error = %v", err)
	}
	license := filepath.Join(installedRoot, "legal", "java.base", "LICENSE")
	if data, err := os.ReadFile(license); err != nil || string(data) != "GPL notice" {
		t.Fatalf("preserved license = %q, %v", data, err)
	}
	materializedLicense := filepath.Join(installedRoot, "legal", "java.xml", "LICENSE")
	if data, err := os.ReadFile(materializedLicense); err != nil || string(data) != "GPL notice" {
		t.Fatalf("materialized license = %q, %v", data, err)
	}
	if info, err := os.Lstat(materializedLicense); err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("materialized license mode = %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(installedRoot, metadataFileName)); err != nil {
		t.Fatalf("runtime metadata missing: %v", err)
	}
}

func TestInstallerReportsDownloadAndInstallMilestones(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: "java", mode: 0o755}})
	asset := testPackage(21, "runtime.tar.gz", archive)
	installer := testInstaller(asset, archive, "linux")
	var updates []ProgressUpdate
	ctx := WithProgress(context.Background(), func(update ProgressUpdate) {
		updates = append(updates, update)
	})
	if _, err := installer.Install(ctx, t.TempDir(), 21); err != nil {
		t.Fatal(err)
	}
	completed := map[ProgressStage]bool{}
	for _, update := range updates {
		if update.State == ProgressCompleted {
			completed[update.Stage] = true
		}
	}
	for _, stage := range []ProgressStage{ProgressCatalog, ProgressDownload, ProgressExtract, ProgressValidate, ProgressActivate} {
		if !completed[stage] {
			t.Fatalf("stage %q did not complete in %#v", stage, updates)
		}
	}
	for _, update := range updates {
		if update.Stage == ProgressDownload && update.State == ProgressCompleted {
			if update.Completed != int64(len(archive)) || update.Total != int64(len(archive)) {
				t.Fatalf("download progress = %#v", update)
			}
			return
		}
	}
	t.Fatalf("download completion missing from %#v", updates)
}

func TestTarExtractionObservesCancellation(t *testing.T) {
	archive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: strings.Repeat("x", 1024), mode: 0o755}})
	archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := extractTarGZForOSWithContext(ctx, archivePath, t.TempDir(), "linux", maxExtractedBytes); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled extraction error = %v", err)
	}
}

func TestInstallerInstallsZIP(t *testing.T) {
	archive := makeZIP(t, []zipFixture{
		{name: "jdk-17/bin/java.exe", body: "java", mode: 0o755},
		{name: "jdk-17/NOTICE", body: "notice", mode: 0o644},
	})
	asset := testPackage(17, "OpenJDK17U-jre.zip", archive)
	root := t.TempDir()
	descriptor, err := testInstaller(asset, archive, "windows").Install(context.Background(), root, 17)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if descriptor.ID != ManagedID(17) || filepath.Base(descriptor.Executable) != "java.exe" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	installedRoot, err := currentReleaseRoot(filepath.Join(root, "temurin-17"))
	if err != nil {
		t.Fatalf("currentReleaseRoot() error = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(installedRoot, "NOTICE")); err != nil || string(data) != "notice" {
		t.Fatalf("preserved notice = %q, %v", data, err)
	}
}

func TestInstallLockRejectsActiveAndRecoversStale(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	release, err := acquireInstallLock(root, now)
	if err != nil {
		t.Fatalf("first acquireInstallLock() error = %v", err)
	}
	if _, err := acquireInstallLock(root, now.Add(30*time.Second)); err != ErrInstallLocked {
		t.Fatalf("active acquireInstallLock() error = %v, want ErrInstallLocked", err)
	}
	release()

	stale := installLock{PID: 0, CreatedAt: now.UTC().Format(time.RFC3339Nano), Token: "stale"}
	staleData, err := json.Marshal(stale)
	if err != nil {
		t.Fatalf("marshal stale lock: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, installLockName), staleData, 0o600); err != nil {
		t.Fatalf("write stale lock: %v", err)
	}
	replacementRelease, err := acquireInstallLock(root, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("stale acquireInstallLock() error = %v", err)
	}
	replacementRelease()
	if _, err := os.Stat(filepath.Join(root, installLockName)); err != nil {
		t.Fatalf("persistent lock file is unavailable: %v", err)
	}
}

func TestInstallLockRejectsSymlinkWithoutChangingTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(root, installLockName)); err != nil {
		t.Fatalf("create lock symlink: %v", err)
	}
	if _, err := acquireInstallLock(root, time.Now()); err == nil {
		t.Fatal("acquireInstallLock() accepted a symlink")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
		t.Fatalf("symlink target changed to %q, %v", data, err)
	}
}

func TestCurrentReleaseRejectsSymlinkedPointerAndReleaseDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on Windows")
	}
	for _, test := range []struct {
		name  string
		setup func(string) error
	}{
		{
			name: "pointer",
			setup: func(slot string) error {
				target := filepath.Join(filepath.Dir(slot), "pointer-target")
				if err := os.WriteFile(target, []byte("release\n"), 0o600); err != nil {
					return err
				}
				return os.Symlink(target, filepath.Join(slot, currentReleaseFileName))
			},
		},
		{
			name: "releases directory",
			setup: func(slot string) error {
				if err := os.WriteFile(filepath.Join(slot, currentReleaseFileName), []byte("release\n"), 0o600); err != nil {
					return err
				}
				outside := filepath.Join(filepath.Dir(slot), "outside")
				if err := os.Mkdir(outside, 0o755); err != nil {
					return err
				}
				return os.Symlink(outside, filepath.Join(slot, "releases"))
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			slot := filepath.Join(t.TempDir(), "temurin-21")
			if err := os.Mkdir(slot, 0o755); err != nil {
				t.Fatalf("create slot: %v", err)
			}
			if err := test.setup(slot); err != nil {
				t.Fatalf("setup: %v", err)
			}
			if _, err := currentReleaseRoot(slot); err == nil {
				t.Fatal("currentReleaseRoot() accepted a symlinked structure")
			}
		})
	}
}

func TestInstallerAtomicallyPublishesUpdatedRelease(t *testing.T) {
	root := t.TempDir()
	firstArchive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: "first", mode: 0o755}, {name: "jdk/release", body: "first", mode: 0o644}})
	firstAsset := testPackage(21, "first.tar.gz", firstArchive)
	firstInstaller := testInstaller(firstAsset, firstArchive, "linux")
	firstInstaller.Now = func() time.Time { return time.Unix(1, 0) }
	if _, err := firstInstaller.Install(context.Background(), root, 21); err != nil {
		t.Fatalf("first Install() error = %v", err)
	}
	firstRoot, err := currentReleaseRoot(filepath.Join(root, "temurin-21"))
	if err != nil {
		t.Fatalf("first currentReleaseRoot() error = %v", err)
	}

	secondArchive := makeTarGZ(t, []tarFixture{{name: "jdk/bin/java", body: "second", mode: 0o755}, {name: "jdk/release", body: "second", mode: 0o644}})
	secondAsset := testPackage(21, "second.tar.gz", secondArchive)
	secondInstaller := testInstaller(secondAsset, secondArchive, "linux")
	secondInstaller.Now = func() time.Time { return time.Unix(2, 0) }
	if _, err := secondInstaller.Install(context.Background(), root, 21); err != nil {
		t.Fatalf("second Install() error = %v", err)
	}
	secondRoot, err := currentReleaseRoot(filepath.Join(root, "temurin-21"))
	if err != nil {
		t.Fatalf("second currentReleaseRoot() error = %v", err)
	}
	if firstRoot == secondRoot {
		t.Fatalf("release pointer did not change: %q", firstRoot)
	}
	if data, err := os.ReadFile(filepath.Join(secondRoot, "release")); err != nil || string(data) != "second" {
		t.Fatalf("current release = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(firstRoot, "release")); err != nil || string(data) != "first" {
		t.Fatalf("previous immutable release = %q, %v", data, err)
	}
}

func testInstaller(asset Package, archive []byte, goos string) *Installer {
	if goos == "windows" {
		asset.OS = "windows"
	}
	return &Installer{
		Catalog: catalogStub{asset: asset},
		HTTPClient: doerFunc(func(request *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				Body:          io.NopCloser(bytes.NewReader(archive)),
				ContentLength: int64(len(archive)),
				Request:       request,
			}, nil
		}),
		Probe: func(context.Context, string) (ProbeResult, error) {
			return ProbeResult{Vendor: "Eclipse Adoptium", Version: fmt.Sprintf("%d.0.1+1", asset.Major), Major: asset.Major, Architecture: "amd64"}, nil
		},
		UserAgent: "Rootlet/test",
		GOOS:      goos,
		GOARCH:    "amd64",
	}
}

func testPackage(major int, name string, archive []byte) Package {
	checksum := sha256.Sum256(archive)
	return Package{
		Release:      Release{Major: major, ReleaseName: fmt.Sprintf("jdk-%d.0.1+1", major), Version: fmt.Sprintf("%d.0.1+1", major), PackageName: name},
		Architecture: "x64",
		OS:           "linux",
		URL:          "https://example.test/" + name,
		Size:         int64(len(archive)),
		Checksum:     fmt.Sprintf("%x", checksum),
	}
}

type tarFixture struct {
	name     string
	body     string
	mode     int64
	typeflag byte
	link     string
}

func makeTarGZ(t *testing.T, fixtures []tarFixture) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(gzipWriter)
	for _, fixture := range fixtures {
		typeflag := fixture.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		size := int64(len(fixture.body))
		if typeflag != tar.TypeReg {
			size = 0
		}
		header := &tar.Header{Name: fixture.name, Mode: fixture.mode, Size: size, Typeflag: typeflag, Linkname: fixture.link}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if size > 0 {
			if _, err := writer.Write([]byte(fixture.body)); err != nil {
				t.Fatalf("write tar body: %v", err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buffer.Bytes()
}

type zipFixture struct {
	name string
	body string
	mode os.FileMode
}

func makeZIP(t *testing.T, fixtures []zipFixture) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, fixture := range fixtures {
		header := &zip.FileHeader{Name: fixture.name, Method: zip.Deflate}
		header.SetMode(fixture.mode)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err := entry.Write([]byte(fixture.body)); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buffer.Bytes()
}

func errorsAs(err error, target any) bool {
	return errors.As(err, target)
}
