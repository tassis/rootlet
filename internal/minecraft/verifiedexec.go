package minecraft

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const preparationStagingDirectory = ".rootlet/staging"

type stagedSetupInput struct {
	Path    string
	cleanup func() error
}

func (s stagedSetupInput) Close() error {
	if s.cleanup == nil {
		return nil
	}
	return s.cleanup()
}

func stageVerifiedSetupInput(ctx context.Context, root, relative, expectedDigest string) (stagedSetupInput, error) {
	return stageInstanceFile(ctx, root, relative, &rootletinstance.Integrity{Algorithm: "sha256", Value: expectedDigest}, "setup-", 0)
}

func stageFinalTarget(ctx context.Context, root, relative string, expectedIntegrity *rootletinstance.Integrity) (stagedSetupInput, error) {
	limit := int64(0)
	switch strings.ToLower(filepath.Base(relative)) {
	case "unix_args.txt", "win_args.txt":
		limit = 8 << 20
	}
	return stageInstanceFile(ctx, root, relative, expectedIntegrity, "target-", limit)
}

func stageInstanceFile(ctx context.Context, root, relative string, expectedIntegrity *rootletinstance.Integrity, prefix string, limit int64) (stagedSetupInput, error) {
	if err := ctx.Err(); err != nil {
		return stagedSetupInput{}, err
	}
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("open Instance root: %w", err)
	}
	defer rootHandle.Close()

	rootRelative := filepath.FromSlash(relative)
	declaredInfo, err := rootHandle.Lstat(rootRelative)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("inspect adopted setup input %q: %w", relative, err)
	}
	if declaredInfo.Mode()&os.ModeSymlink != 0 || !declaredInfo.Mode().IsRegular() {
		return stagedSetupInput{}, fmt.Errorf("adopted setup input %q must be a regular file and not a final symlink", relative)
	}
	multipleLinks, err := finalTargetHasMultipleLinks(filepath.Join(root, rootRelative), declaredInfo)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("inspect adopted setup input %q link identity: %w", relative, err)
	}
	if multipleLinks {
		return stagedSetupInput{}, fmt.Errorf("adopted setup input %q must not have multiple hard links", relative)
	}
	source, err := rootHandle.Open(rootRelative)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("open adopted setup input %q: %w", relative, err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("inspect adopted setup input %q: %w", relative, err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(declaredInfo, info) {
		return stagedSetupInput{}, fmt.Errorf("adopted setup input %q changed while it was opened", relative)
	}
	currentInfo, err := rootHandle.Lstat(rootRelative)
	if err != nil || currentInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, currentInfo) {
		return stagedSetupInput{}, fmt.Errorf("adopted setup input %q changed while it was opened", relative)
	}

	if err := rootHandle.MkdirAll(filepath.FromSlash(preparationStagingDirectory), 0o700); err != nil {
		return stagedSetupInput{}, fmt.Errorf("create private setup staging directory: %w", err)
	}
	stagingInfo, err := rootHandle.Lstat(filepath.FromSlash(preparationStagingDirectory))
	if err != nil || !stagingInfo.IsDir() || stagingInfo.Mode()&os.ModeSymlink != 0 {
		return stagedSetupInput{}, errors.New("private setup staging path is not a real directory")
	}
	if err := rootHandle.Chmod(filepath.FromSlash(preparationStagingDirectory), 0o700); err != nil {
		return stagedSetupInput{}, fmt.Errorf("secure private setup staging directory: %w", err)
	}

	name, err := randomStagingName(prefix, filepath.Ext(relative))
	if err != nil {
		return stagedSetupInput{}, err
	}
	relativeStage := filepath.Join(filepath.FromSlash(preparationStagingDirectory), name)
	staged, err := rootHandle.OpenFile(relativeStage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return stagedSetupInput{}, fmt.Errorf("create private staged setup input: %w", err)
	}
	removeStage := func() error { return rootHandle.Remove(relativeStage) }
	var digest hash.Hash
	if expectedIntegrity != nil {
		switch expectedIntegrity.Algorithm {
		case "sha1":
			digest = sha1.New()
		case "sha256":
			digest = sha256.New()
		default:
			_ = staged.Close()
			_ = removeStage()
			return stagedSetupInput{}, fmt.Errorf("unsupported expected digest algorithm %q", expectedIntegrity.Algorithm)
		}
	}
	var destination io.Writer = staged
	if digest != nil {
		destination = io.MultiWriter(staged, digest)
	}
	var input io.Reader = contextReader{ctx: ctx, reader: source}
	if limit > 0 {
		input = io.LimitReader(input, limit+1)
	}
	written, copyErr := io.Copy(destination, input)
	syncErr := staged.Sync()
	closeErr := staged.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		_ = removeStage()
		return stagedSetupInput{}, errors.Join(copyErr, syncErr, closeErr)
	}
	if limit > 0 && written > limit {
		_ = removeStage()
		return stagedSetupInput{}, fmt.Errorf("setup input %q exceeds the %d byte staging limit", relative, limit)
	}
	if expectedIntegrity != nil && hex.EncodeToString(digest.Sum(nil)) != expectedIntegrity.Value {
		_ = removeStage()
		return stagedSetupInput{}, fmt.Errorf("setup input %q digest changed: expected %s, got %s", relative, expectedIntegrity.Value, hex.EncodeToString(digest.Sum(nil)))
	}
	sourceAfter, err := source.Stat()
	if err != nil || !sameStagedSourceState(info, sourceAfter) {
		_ = removeStage()
		return stagedSetupInput{}, fmt.Errorf("setup input %q changed while it was staged", relative)
	}
	currentInfo, err = rootHandle.Lstat(rootRelative)
	if err != nil || currentInfo.Mode()&os.ModeSymlink != 0 || !sameStagedSourceState(sourceAfter, currentInfo) {
		_ = removeStage()
		return stagedSetupInput{}, fmt.Errorf("setup input %q changed while it was staged", relative)
	}
	absoluteStage := filepath.Join(root, relativeStage)
	return stagedSetupInput{Path: absoluteStage, cleanup: func() error { return os.Remove(absoluteStage) }}, nil
}

func sameStagedSourceState(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Size() == right.Size() && left.ModTime() == right.ModTime()
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func randomStagingName(prefix, extension string) (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("create private staging name: %w", err)
	}
	return prefix + hex.EncodeToString(value[:]) + extension, nil
}

func runPreparationCommand(ctx context.Context, command string, args []string, dir string, output io.Writer) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("setup command cancelled before start: %w", err)
	}
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	cmd.Stdout = output
	cmd.Stderr = output
	configurePreparationProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start setup command: %w", err)
	}
	process, err := attachPreparationProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("attach setup process tree: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		ownershipErr := process.Close()
		if err != nil {
			return errors.Join(fmt.Errorf("setup command failed: %w", err), ownershipErr)
		}
		if ownershipErr != nil {
			return fmt.Errorf("release setup process-tree ownership: %w", ownershipErr)
		}
		return nil
	case <-ctx.Done():
		_ = terminatePreparationProcess(cmd, process, false)
		select {
		case <-done:
			_ = terminatePreparationProcess(cmd, process, true)
		case <-time.After(2 * time.Second):
			_ = terminatePreparationProcess(cmd, process, true)
			<-done
		}
		return errors.Join(fmt.Errorf("setup command cancelled: %w", ctx.Err()), process.Close())
	}
}
