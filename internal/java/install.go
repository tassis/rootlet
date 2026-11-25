package java

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	installLockName   = ".install.lock"
	maxExtractedBytes = int64(4 << 30)
	maxArchiveEntries = 100_000
)

type Installer struct {
	Catalog    CatalogProvider
	HTTPClient HTTPDoer
	Probe      ProbeFunc
	UserAgent  string
	GOOS       string
	GOARCH     string
	Now        func() time.Time
}

func (i *Installer) Install(ctx context.Context, managedRoot string, major int) (Descriptor, error) {
	if major <= 0 {
		return Descriptor{}, &ValidationError{Message: "Java major version must be positive"}
	}
	if i.Catalog == nil {
		return Descriptor{}, errors.New("Java catalog is not configured")
	}
	if err := os.MkdirAll(managedRoot, 0o755); err != nil {
		return Descriptor{}, fmt.Errorf("create managed Java directory: %w", err)
	}
	releaseLock, err := acquireInstallLock(managedRoot, i.now())
	if err != nil {
		return Descriptor{}, err
	}
	defer releaseLock()

	reportProgress(ctx, ProgressUpdate{Stage: ProgressCatalog, State: ProgressRunning, Action: fmt.Sprintf("Resolving Eclipse Temurin %d package", major)})
	asset, err := i.Catalog.Latest(ctx, major)
	if err != nil {
		return Descriptor{}, err
	}
	if err := i.validatePackage(asset, major); err != nil {
		return Descriptor{}, err
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressCatalog, State: ProgressCompleted, Action: fmt.Sprintf("Resolved Eclipse Temurin %d package", major)})
	archivePath, err := i.download(ctx, managedRoot, asset)
	if err != nil {
		return Descriptor{}, err
	}
	defer os.Remove(archivePath)

	staging, err := os.MkdirTemp(managedRoot, fmt.Sprintf(".temurin-%d-*", major))
	if err != nil {
		return Descriptor{}, fmt.Errorf("create Java extraction directory: %w", err)
	}
	defer os.RemoveAll(staging)
	extracted := filepath.Join(staging, "extracted")
	if err := os.Mkdir(extracted, 0o755); err != nil {
		return Descriptor{}, fmt.Errorf("prepare Java extraction directory: %w", err)
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressExtract, State: ProgressRunning, Action: fmt.Sprintf("Extracting Java %d runtime", major)})
	if err := extractArchiveContext(ctx, archivePath, asset.PackageName, extracted, i.goos()); err != nil {
		return Descriptor{}, err
	}
	runtimeRoot, err := archiveRuntimeRoot(extracted)
	if err != nil {
		return Descriptor{}, err
	}
	if err := normalizeTreePermissionsContext(ctx, runtimeRoot); err != nil {
		return Descriptor{}, fmt.Errorf("normalize Java runtime permissions: %w", err)
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressExtract, State: ProgressCompleted, Action: fmt.Sprintf("Extracted Java %d runtime", major)})
	reportProgress(ctx, ProgressUpdate{Stage: ProgressValidate, State: ProgressRunning, Action: fmt.Sprintf("Validating Java %d runtime", major)})
	executable, err := findJavaExecutable(runtimeRoot, i.goos())
	if err != nil {
		return Descriptor{}, &IntegrityError{Message: "downloaded Java runtime does not contain an executable"}
	}
	probe := i.Probe
	if probe == nil {
		probe = Probe
	}
	probed, err := probe(ctx, executable)
	if err != nil {
		return Descriptor{}, &IntegrityError{Message: "downloaded Java runtime failed validation"}
	}
	if probed.Major != major {
		return Descriptor{}, &IntegrityError{Message: "downloaded Java runtime has an unexpected major version"}
	}
	if !probeArchitectureMatches(asset.Architecture, probed.Architecture) {
		return Descriptor{}, &IntegrityError{Message: "downloaded Java runtime has an unexpected architecture"}
	}
	metadata := installMetadata{
		ID: ManagedID(major), Source: SourceManaged, Major: major,
		Release: asset.Release, Architecture: asset.Architecture, OS: asset.OS,
	}
	if err := validateInstallMetadataShape(metadata); err != nil {
		return Descriptor{}, &ExternalError{Op: "validate Java runtime metadata", Err: err}
	}
	if err := writeInstallMetadata(runtimeRoot, metadata); err != nil {
		return Descriptor{}, err
	}
	if err := syncTreeContext(ctx, runtimeRoot); err != nil {
		return Descriptor{}, fmt.Errorf("sync Java runtime: %w", err)
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressValidate, State: ProgressCompleted, Action: fmt.Sprintf("Validated Java %d runtime", major)})

	target := filepath.Join(managedRoot, fmt.Sprintf("temurin-%d", major))
	releaseDirectory := fmt.Sprintf("%d-%s", i.now().UnixNano(), asset.Checksum[:16])
	reportProgress(ctx, ProgressUpdate{Stage: ProgressActivate, State: ProgressRunning, Action: fmt.Sprintf("Activating Java %d runtime", major)})
	if err := ctx.Err(); err != nil {
		return Descriptor{}, err
	}
	if err := publishRuntime(runtimeRoot, target, releaseDirectory); err != nil {
		return Descriptor{}, err
	}
	relativeExecutable, err := filepath.Rel(runtimeRoot, executable)
	if err != nil {
		return Descriptor{}, fmt.Errorf("resolve installed Java executable: %w", err)
	}
	installedExecutable, err := canonicalPath(filepath.Join(target, "releases", releaseDirectory, relativeExecutable))
	if err != nil {
		return Descriptor{}, fmt.Errorf("inspect installed Java executable: %w", err)
	}
	release := asset.Release
	reportProgress(ctx, ProgressUpdate{Stage: ProgressActivate, State: ProgressCompleted, Action: fmt.Sprintf("Activated Java %d runtime", major)})
	return Descriptor{
		ID:               ManagedID(major),
		DisplayName:      fmt.Sprintf("Eclipse Temurin %d", major),
		Vendor:           probed.Vendor,
		Version:          probed.Version,
		Major:            major,
		Source:           SourceManaged,
		Executable:       installedExecutable,
		Valid:            true,
		Architecture:     probed.Architecture,
		InstalledRelease: &release,
		AvailableRelease: &release,
	}, nil
}

func (i *Installer) download(ctx context.Context, root string, asset Package) (string, error) {
	parsed, err := url.Parse(asset.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", &ExternalError{Op: "validate Java runtime download", Err: errors.New("package URL must use HTTPS")}
	}
	if asset.Size <= 0 || asset.Size > maxPackageBytes || !isSHA256(asset.Checksum) {
		return "", &ExternalError{Op: "validate Java runtime download", Err: errors.New("package metadata is invalid")}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", err
	}
	userAgent := strings.TrimSpace(i.UserAgent)
	if userAgent == "" {
		userAgent = "Rootlet/dev"
	}
	request.Header.Set("User-Agent", userAgent)
	client := i.HTTPClient
	if client == nil {
		client = secureHTTPClient()
	}
	response, err := client.Do(request)
	if err != nil {
		return "", &ExternalError{Op: "download Java runtime", Err: err}
	}
	defer response.Body.Close()
	if response.Request == nil || response.Request.URL == nil || response.Request.URL.Scheme != "https" {
		return "", &ExternalError{Op: "download Java runtime", Err: errors.New("download response must use HTTPS")}
	}
	if response.StatusCode != http.StatusOK {
		return "", &ExternalError{Op: "download Java runtime", Err: fmt.Errorf("unexpected HTTP status %d", response.StatusCode)}
	}
	if response.ContentLength > asset.Size {
		return "", &IntegrityError{Message: "Java runtime download exceeds the expected size"}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressDownload, State: ProgressRunning, Action: "Downloading Java runtime", Total: asset.Size})
	temporary, err := os.CreateTemp(root, ".java-download-*")
	if err != nil {
		return "", fmt.Errorf("create Java runtime download: %w", err)
	}
	name := temporary.Name()
	keep := false
	defer func() {
		temporary.Close()
		if !keep {
			os.Remove(name)
		}
	}()
	hash := sha256.New()
	progress := &javaProgressWriter{ctx: ctx, writer: io.MultiWriter(temporary, hash), total: asset.Size}
	written, err := io.Copy(progress, io.LimitReader(response.Body, asset.Size+1))
	if err != nil {
		return "", &ExternalError{Op: "download Java runtime", Err: err}
	}
	if written != asset.Size {
		return "", &IntegrityError{Message: "Java runtime download size does not match its metadata"}
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), asset.Checksum) {
		return "", &IntegrityError{Message: "Java runtime checksum verification failed"}
	}
	if err := temporary.Sync(); err != nil {
		return "", fmt.Errorf("sync Java runtime download: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return "", fmt.Errorf("close Java runtime download: %w", err)
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressDownload, State: ProgressCompleted, Action: "Downloaded Java runtime", Completed: written, Total: asset.Size})
	keep = true
	return name, nil
}

type javaProgressWriter struct {
	ctx       context.Context
	writer    io.Writer
	completed int64
	total     int64
}

func (w *javaProgressWriter) Write(data []byte) (int, error) {
	written, err := w.writer.Write(data)
	w.completed += int64(written)
	reportProgress(w.ctx, ProgressUpdate{
		Stage: ProgressDownload, State: ProgressRunning, Action: "Downloading Java runtime", Completed: w.completed, Total: w.total,
	})
	return written, err
}

func extractArchive(archivePath, packageName, destination, goos string) error {
	return extractArchiveContext(context.Background(), archivePath, packageName, destination, goos)
}

func extractArchiveContext(ctx context.Context, archivePath, packageName, destination, goos string) error {
	if err := validatePackageArchiveName(packageName, goos); err != nil {
		return &IntegrityError{Message: err.Error()}
	}
	lowerName := strings.ToLower(packageName)
	switch {
	case strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz"):
		return extractTarGZForOSWithContext(ctx, archivePath, destination, goos, maxExtractedBytes)
	case strings.HasSuffix(lowerName, ".zip"):
		return extractZIPForOSWithContext(ctx, archivePath, destination, goos)
	default:
		return &IntegrityError{Message: "Java runtime package uses an unsupported archive format"}
	}
}

func extractTarGZ(archivePath, destination string) error {
	return extractTarGZForOS(archivePath, destination, runtime.GOOS)
}

func extractTarGZForOS(archivePath, destination, goos string) error {
	return extractTarGZForOSWithLimit(archivePath, destination, goos, maxExtractedBytes)
}

type deferredTarSymlink struct {
	target    string
	source    string
	sourceKey string
}

func extractTarGZForOSWithLimit(archivePath, destination, goos string, byteLimit int64) error {
	return extractTarGZForOSWithContext(context.Background(), archivePath, destination, goos, byteLimit)
}

func extractTarGZForOSWithContext(ctx context.Context, archivePath, destination, goos string, byteLimit int64) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open Java runtime archive: %w", err)
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(contextReader{ctx: ctx, reader: file})
	if err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		return &IntegrityError{Message: "Java runtime tar archive is invalid"}
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	var total int64
	entries := make(map[string]byte)
	var symlinks []deferredTarSymlink
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if count >= maxArchiveEntries {
			return &IntegrityError{Message: "Java runtime archive contains too many entries"}
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if contextErr := ctx.Err(); contextErr != nil {
				return contextErr
			}
			return &IntegrityError{Message: "Java runtime tar archive is invalid"}
		}
		target, key, err := safeArchivePathForOS(destination, header.Name, goos)
		if err != nil {
			return &IntegrityError{Message: "Java runtime archive contains an unsafe path"}
		}
		if _, duplicate := entries[key]; duplicate {
			return &IntegrityError{Message: "Java runtime archive contains an unsafe path"}
		}
		switch header.Typeflag {
		case tar.TypeDir:
			entries[key] = tar.TypeDir
			mode := safeDirectoryMode(header.FileInfo().Mode())
			if err := os.MkdirAll(target, mode); err != nil {
				return fmt.Errorf("create Java runtime directory: %w", err)
			}
			if err := os.Chmod(target, mode); err != nil {
				return fmt.Errorf("set Java runtime directory permissions: %w", err)
			}
		case tar.TypeReg, tar.TypeRegA:
			entries[key] = tar.TypeReg
			if header.Size < 0 || total > byteLimit-header.Size {
				return &IntegrityError{Message: "Java runtime archive exceeds the extraction size limit"}
			}
			total += header.Size
			if err := writeArchiveFile(target, reader, header.Size, header.FileInfo().Mode()); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if header.Size != 0 {
				return &IntegrityError{Message: "Java runtime archive contains an invalid symbolic link"}
			}
			source, sourceKey, err := safeTarSymlinkTarget(destination, header.Name, header.Linkname, goos)
			if err != nil {
				return &IntegrityError{Message: "Java runtime archive contains an unsafe symbolic link"}
			}
			entries[key] = tar.TypeSymlink
			symlinks = append(symlinks, deferredTarSymlink{target: target, source: source, sourceKey: sourceKey})
		case tar.TypeLink:
			return &IntegrityError{Message: "Java runtime archive contains a hard link"}
		default:
			return &IntegrityError{Message: "Java runtime archive contains an unsupported entry"}
		}
	}
	for _, link := range symlinks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entries[link.sourceKey] != tar.TypeReg {
			return &IntegrityError{Message: "Java runtime archive symbolic link target is not a regular file"}
		}
		sourceInfo, err := os.Lstat(link.source)
		if err != nil || !sourceInfo.Mode().IsRegular() {
			return &IntegrityError{Message: "Java runtime archive symbolic link target is not a regular file"}
		}
		source, err := os.Open(link.source)
		if err != nil {
			return &IntegrityError{Message: "Java runtime archive symbolic link target is unavailable"}
		}
		openedInfo, statErr := source.Stat()
		if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(sourceInfo, openedInfo) {
			source.Close()
			return &IntegrityError{Message: "Java runtime archive symbolic link target is not a stable regular file"}
		}
		if openedInfo.Size() < 0 || total > byteLimit-openedInfo.Size() {
			source.Close()
			return &IntegrityError{Message: "Java runtime archive exceeds the extraction size limit"}
		}
		total += openedInfo.Size()
		writeErr := writeArchiveFile(link.target, contextReader{ctx: ctx, reader: source}, openedInfo.Size(), openedInfo.Mode())
		closeErr := source.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return fmt.Errorf("close Java runtime symbolic link target: %w", closeErr)
		}
	}
	return nil
}

func safeTarSymlinkTarget(root, linkName, linkTarget, goos string) (string, string, error) {
	if linkTarget == "" || strings.ContainsRune(linkTarget, 0) {
		return "", "", errors.New("empty symbolic link target")
	}
	normalizedTarget := strings.ReplaceAll(linkTarget, "\\", "/")
	if strings.HasPrefix(normalizedTarget, "/") || hasWindowsVolume(normalizedTarget) {
		return "", "", errors.New("symbolic link target is absolute")
	}
	normalizedLink := strings.ReplaceAll(linkName, "\\", "/")
	resolved := path.Clean(path.Join(path.Dir(normalizedLink), normalizedTarget))
	return safeArchivePathForOS(root, resolved, goos)
}

func extractZIP(archivePath, destination string) error {
	return extractZIPForOS(archivePath, destination, runtime.GOOS)
}

func extractZIPForOS(archivePath, destination, goos string) error {
	return extractZIPForOSWithContext(context.Background(), archivePath, destination, goos)
}

func extractZIPForOSWithContext(ctx context.Context, archivePath, destination, goos string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return &IntegrityError{Message: "Java runtime zip archive is invalid"}
	}
	defer reader.Close()
	if len(reader.File) > maxArchiveEntries {
		return &IntegrityError{Message: "Java runtime archive contains too many entries"}
	}
	var total int64
	seen := make(map[string]bool)
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		target, key, err := safeArchivePathForOS(destination, entry.Name, goos)
		if err != nil || seen[key] {
			return &IntegrityError{Message: "Java runtime archive contains an unsafe path"}
		}
		seen[key] = true
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsRegular() && !mode.IsDir()) {
			return &IntegrityError{Message: "Java runtime archive contains a symbolic link or unsupported entry"}
		}
		if mode.IsDir() {
			directoryMode := safeDirectoryMode(mode)
			if err := os.MkdirAll(target, directoryMode); err != nil {
				return fmt.Errorf("create Java runtime directory: %w", err)
			}
			if err := os.Chmod(target, directoryMode); err != nil {
				return fmt.Errorf("set Java runtime directory permissions: %w", err)
			}
			continue
		}
		size := int64(entry.UncompressedSize64)
		if size < 0 || total > maxExtractedBytes-size {
			return &IntegrityError{Message: "Java runtime archive exceeds the extraction size limit"}
		}
		total += size
		source, err := entry.Open()
		if err != nil {
			return &IntegrityError{Message: "Java runtime zip archive is invalid"}
		}
		err = writeArchiveFile(target, contextReader{ctx: ctx, reader: source}, size, mode)
		closeErr := source.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return &IntegrityError{Message: "Java runtime zip archive is invalid"}
		}
	}
	return nil
}

func safeArchivePath(root, name string) (string, string, error) {
	return safeArchivePathForOS(root, name, runtime.GOOS)
}

func safeArchivePathForOS(root, name, goos string) (string, string, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", "", errors.New("empty archive path")
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	segments := strings.Split(normalized, "/")
	for _, segment := range segments {
		if segment == ".." {
			return "", "", errors.New("archive path contains traversal")
		}
		if goos == "windows" {
			if err := validateWindowsArchiveComponent(segment); err != nil {
				return "", "", err
			}
		}
	}
	clean := path.Clean(normalized)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || hasWindowsVolume(clean) {
		return "", "", errors.New("archive path escapes the destination")
	}
	target := filepath.Join(root, filepath.FromSlash(clean))
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", "", errors.New("archive path escapes the destination")
	}
	key := clean
	if goos == "windows" {
		key = strings.ToLower(clean)
	}
	return target, key, nil
}

func hasWindowsVolume(name string) bool {
	return len(name) >= 2 && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) && name[1] == ':'
}

func validateWindowsArchiveComponent(component string) error {
	if component == "" {
		return nil
	}
	if strings.Contains(component, ":") || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
		return errors.New("archive path uses an unsafe Windows name")
	}
	base := component
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	base = strings.TrimRight(base, " .")
	base = strings.ToUpper(base)
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" ||
		(len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9') ||
		base == "COM¹" || base == "COM²" || base == "COM³" || base == "LPT¹" || base == "LPT²" || base == "LPT³" {
		return errors.New("archive path uses a reserved Windows device name")
	}
	return nil
}

func writeArchiveFile(target string, source io.Reader, size int64, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create Java runtime directory: %w", err)
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, safeFileMode(mode))
	if err != nil {
		return fmt.Errorf("create Java runtime file: %w", err)
	}
	if err := file.Chmod(safeFileMode(mode)); err != nil {
		file.Close()
		return fmt.Errorf("set Java runtime file permissions: %w", err)
	}
	written, copyErr := io.CopyN(file, source, size)
	if copyErr != nil || written != size {
		file.Close()
		if errors.Is(copyErr, context.Canceled) || errors.Is(copyErr, context.DeadlineExceeded) {
			return copyErr
		}
		return &IntegrityError{Message: "Java runtime archive entry is truncated"}
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync Java runtime file: %w", err)
	}
	closeErr := file.Close()
	if closeErr != nil {
		return fmt.Errorf("close Java runtime file: %w", closeErr)
	}
	return nil
}

func safeFileMode(mode os.FileMode) os.FileMode {
	permissions := mode.Perm() & 0o755
	permissions |= 0o600
	return permissions
}

func safeDirectoryMode(mode os.FileMode) os.FileMode {
	permissions := mode.Perm() & 0o755
	permissions |= 0o700
	return permissions
}

func normalizeTreePermissions(root string) error {
	return normalizeTreePermissionsContext(context.Background(), root)
}

func normalizeTreePermissionsContext(ctx context.Context, root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("extracted Java runtime contains a symbolic link")
		}
		var mode os.FileMode
		switch {
		case entry.IsDir():
			mode = safeDirectoryMode(info.Mode())
		case info.Mode().IsRegular():
			mode = safeFileMode(info.Mode())
		default:
			return errors.New("extracted Java runtime contains a non-regular file")
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
		return nil
	})
}

func archiveRuntimeRoot(extracted string) (string, error) {
	entries, err := os.ReadDir(extracted)
	if err != nil {
		return "", fmt.Errorf("inspect extracted Java runtime: %w", err)
	}
	if len(entries) == 0 {
		return "", &IntegrityError{Message: "Java runtime archive is empty"}
	}
	if len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(extracted, entries[0].Name()), nil
	}
	return extracted, nil
}

func writeInstallMetadata(root string, metadata installMetadata) error {
	return writeInstallMetadataWithChmod(root, metadata, func(file *os.File, mode os.FileMode) error {
		return file.Chmod(mode)
	})
}

func writeInstallMetadataWithChmod(root string, metadata installMetadata, chmod func(*os.File, os.FileMode) error) error {
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return fmt.Errorf("encode Java runtime metadata: %w", err)
	}
	data = append(data, '\n')
	file, err := os.OpenFile(filepath.Join(root, metadataFileName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create Java runtime metadata: %w", err)
	}
	if err := chmod(file, 0o600); err != nil {
		file.Close()
		return fmt.Errorf("set Java runtime metadata permissions: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write Java runtime metadata: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync Java runtime metadata: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close Java runtime metadata: %w", err)
	}
	return nil
}

func publishRuntime(prepared, target, releaseDirectory string) error {
	if releaseDirectory == "" || filepath.Base(releaseDirectory) != releaseDirectory {
		return errors.New("invalid Java release directory")
	}
	targetInfo, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		slot := filepath.Join(filepath.Dir(prepared), "slot")
		releases := filepath.Join(slot, "releases")
		if err := os.MkdirAll(releases, 0o755); err != nil {
			return fmt.Errorf("prepare Java runtime slot: %w", err)
		}
		if err := os.Chmod(slot, 0o755); err != nil {
			return fmt.Errorf("set Java runtime slot permissions: %w", err)
		}
		if err := os.Chmod(releases, 0o755); err != nil {
			return fmt.Errorf("set Java runtime releases permissions: %w", err)
		}
		if err := os.Rename(prepared, filepath.Join(releases, releaseDirectory)); err != nil {
			return fmt.Errorf("stage Java runtime release: %w", err)
		}
		if err := writeCurrentRelease(slot, releaseDirectory); err != nil {
			return err
		}
		if err := syncDirectory(releases); err != nil {
			return err
		}
		if err := syncDirectory(slot); err != nil {
			return err
		}
		if err := os.Rename(slot, target); err != nil {
			return fmt.Errorf("publish Java runtime slot: %w", err)
		}
		return syncDirectory(filepath.Dir(target))
	} else if err != nil {
		return fmt.Errorf("inspect Java runtime slot: %w", err)
	}
	if !targetInfo.IsDir() || targetInfo.Mode()&os.ModeSymlink != 0 {
		return ErrManagedSlotConflict
	}
	if err := os.Chmod(target, safeDirectoryMode(targetInfo.Mode())); err != nil {
		return fmt.Errorf("set Java runtime slot permissions: %w", err)
	}
	if _, err := currentReleaseRoot(target); err != nil {
		return ErrManagedSlotConflict
	}
	releases := filepath.Join(target, "releases")
	if releaseInfo, err := os.Lstat(releases); err == nil {
		if !releaseInfo.IsDir() || releaseInfo.Mode()&os.ModeSymlink != 0 {
			return ErrManagedSlotConflict
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect Java runtime releases: %w", err)
	}
	if err := os.MkdirAll(releases, 0o755); err != nil {
		return fmt.Errorf("prepare Java runtime releases: %w", err)
	}
	if err := os.Chmod(releases, 0o755); err != nil {
		return fmt.Errorf("set Java runtime releases permissions: %w", err)
	}
	publishedRelease := filepath.Join(releases, releaseDirectory)
	if err := os.Rename(prepared, publishedRelease); err != nil {
		return fmt.Errorf("publish Java runtime release: %w", err)
	}
	if err := syncDirectory(releases); err != nil {
		_ = os.RemoveAll(publishedRelease)
		return err
	}
	if err := writeCurrentRelease(target, releaseDirectory); err != nil {
		_ = os.RemoveAll(publishedRelease)
		return err
	}
	return nil
}

func writeCurrentRelease(slot, releaseDirectory string) error {
	temporary, err := os.CreateTemp(slot, ".current-*")
	if err != nil {
		return fmt.Errorf("create Java release pointer: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return fmt.Errorf("set Java release pointer permissions: %w", err)
	}
	if _, err := io.WriteString(temporary, releaseDirectory+"\n"); err != nil {
		temporary.Close()
		return fmt.Errorf("write Java release pointer: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync Java release pointer: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close Java release pointer: %w", err)
	}
	if err := replaceFile(temporaryPath, filepath.Join(slot, currentReleaseFileName)); err != nil {
		return fmt.Errorf("publish Java release pointer: %w", err)
	}
	// The pointer replacement is the commit point. A directory sync failure must
	// not make callers delete the release now referenced by the slot.
	_ = syncDirectory(slot)
	return nil
}

func syncTree(root string) error {
	return syncTreeContext(context.Background(), root)
}

func syncTreeContext(ctx context.Context, root string) error {
	if runtime.GOOS == "windows" {
		// Extracted files and metadata are flushed through their writable handles.
		// Windows cannot reliably flush them again through read-only handles.
		return nil
	}
	directories := make([]string, 0)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		if err != nil {
			return err
		}
		if entry.IsDir() {
			directories = append(directories, path)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("extracted Java runtime contains a non-regular file")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		syncErr := file.Sync()
		closeErr := file.Close()
		if syncErr != nil {
			return syncErr
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	for index := len(directories) - 1; index >= 0; index-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := syncDirectory(directories[index]); err != nil {
			return err
		}
	}
	return nil
}

func syncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory for sync: %w", err)
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return fmt.Errorf("sync directory: %w", err)
	}
	return nil
}

type installLock struct {
	PID       int    `json:"pid"`
	CreatedAt string `json:"createdAt"`
	Token     string `json:"token"`
}

func acquireInstallLock(root string, now time.Time) (func(), error) {
	lockPath := filepath.Join(root, installLockName)
	file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open Java installation lock: %w", err)
	}
	fileInfo, statErr := file.Stat()
	pathInfo, lstatErr := os.Lstat(lockPath)
	if statErr != nil || lstatErr != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() || !os.SameFile(fileInfo, pathInfo) {
		file.Close()
		return nil, errors.New("Java installation lock must be a regular file")
	}
	locked, err := tryLockFile(file)
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("lock Java installation: %w", err)
	}
	if !locked {
		file.Close()
		return nil, ErrInstallLocked
	}
	lock := installLock{PID: os.Getpid(), CreatedAt: now.UTC().Format(time.RFC3339Nano), Token: fmt.Sprintf("%d-%d", now.UnixNano(), os.Getpid())}
	data, _ := json.Marshal(lock)
	if err := file.Truncate(0); err != nil {
		unlockFile(file)
		file.Close()
		return nil, fmt.Errorf("reset Java installation lock: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		unlockFile(file)
		file.Close()
		return nil, fmt.Errorf("seek Java installation lock: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		unlockFile(file)
		file.Close()
		return nil, fmt.Errorf("write Java installation lock: %w", err)
	}
	if err := file.Sync(); err != nil {
		unlockFile(file)
		file.Close()
		return nil, fmt.Errorf("sync Java installation lock: %w", err)
	}
	return func() {
		_ = unlockFile(file)
		_ = file.Close()
	}, nil
}

func isSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (i *Installer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

func (i *Installer) goos() string {
	if i.GOOS != "" {
		return i.GOOS
	}
	return runtime.GOOS
}

func (i *Installer) goarch() string {
	if i.GOARCH != "" {
		return i.GOARCH
	}
	return runtime.GOARCH
}

func (i *Installer) validatePackage(asset Package, major int) error {
	wantOS, err := adoptiumOS(i.goos())
	if err != nil {
		return err
	}
	wantArchitecture, err := adoptiumArchitecture(i.goarch())
	if err != nil {
		return err
	}
	if asset.Major != major || asset.OS != wantOS || asset.Architecture != wantArchitecture {
		return &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package does not match the requested platform")}
	}
	if err := validatePackageArchiveName(asset.PackageName, i.goos()); err != nil {
		return &ExternalError{Op: "validate Java runtime metadata", Err: err}
	}
	return nil
}
