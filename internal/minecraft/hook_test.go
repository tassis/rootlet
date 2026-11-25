//go:build !windows

package minecraft

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
)

func TestHookPreparationPlanBlocksMissingHostTarget(t *testing.T) {
	windows := "setup.bat"
	document := instanceconfig.Document{Definition: rootletinstance.Definition{Setup: rootletinstance.Setup{
		Mode: rootletinstance.SetupHook,
		Hook: &rootletinstance.HookSetup{Windows: &windows, Args: []string{}, TimeoutSeconds: 30},
	}}}
	step := preparationPlanStep((&Manager{}).buildPreparationPlan(context.Background(), document), "hook-support")
	if step.Decision != "blocked" || !strings.Contains(step.Detail, "Unix") {
		t.Fatalf("missing host Hook plan = %#v", step)
	}
}

func TestHookPreparationRunsOnceWithExactRootAndArguments(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
count=0
[ ! -f hook-count ] || count=$(cat hook-count)
echo $((count + 1)) > hook-count
printf '%s\n' "$PWD" > hook-cwd
printf '%s\n' "$@" > hook-args
mkdir -p bin
cat > bin/server <<'EOF'
#!/bin/sh
while IFS= read -r line; do [ "$line" = quit ] && exit 0; done
EOF
chmod 700 bin/server
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", `args=["--server", "two words"]`, "bin/server"))
	manager := mustManager(t, root)
	if err := manager.Start(); err != nil {
		t.Fatalf("first Start() error = %v", err)
	}
	stopAndWait(t, manager)
	if err := manager.Start(); err != nil {
		t.Fatalf("second Start() error = %v", err)
	}
	stopAndWait(t, manager)
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(root, "hook-count"))); got != "1" {
		t.Fatalf("Hook execution count = %q", got)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(root, "hook-cwd"))); got != root {
		t.Fatalf("Hook cwd = %q, want %q", got, root)
	}
	if got := strings.Split(strings.TrimSpace(readTestFile(t, filepath.Join(root, "hook-args"))), "\n"); len(got) != 2 || got[0] != "--server" || got[1] != "two words" {
		t.Fatalf("Hook argv = %#v", got)
	}
	document, _, err := manager.instanceStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if document.Local.Setup.Hook.CompletedFingerprint == nil || *document.Local.Setup.Hook.CompletedFingerprint != document.Local.Setup.Hook.Fingerprint {
		t.Fatalf("Hook completion = %#v", document.Local.Setup.Hook)
	}
	staged, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(preparationStagingDirectory), "setup-*"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged files after Hook = %#v, %v", staged, err)
	}
}

func TestFailedHookRemainsIncompleteAndRetries(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
count=0
[ ! -f hook-count ] || count=$(cat hook-count)
echo $((count + 1)) > hook-count
[ -f allow ] || exit 7
mkdir -p bin
printf '#!/bin/sh\nexit 0\n' > bin/server
chmod 700 bin/server
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	if err := manager.Start(); err == nil {
		t.Fatal("first Start() unexpectedly succeeded")
	}
	assertHookIncomplete(t, manager)
	assertNoStagedFiles(t, root)
	mustWrite(t, filepath.Join(root, "allow"), "yes")
	if err := manager.Start(); err != nil {
		t.Fatalf("retry Start() error = %v", err)
	}
	waitForOffline(t, manager)
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(root, "hook-count"))); got != "2" {
		t.Fatalf("Hook retry count = %q", got)
	}
}

func TestHookDigestChangeNeverExecutesAndLeavesCompletionIncomplete(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), "#!/bin/sh\ntouch executed\n")
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	if _, err := manager.instanceIO.EnsureAdopted(); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "setup.sh"), "#!/bin/sh\ntouch changed-executed\n")
	if err := manager.Start(); err == nil || !strings.Contains(err.Error(), "digest changed") {
		t.Fatalf("Start() error = %v", err)
	}
	for _, name := range []string{"executed", "changed-executed"} {
		if _, err := os.Stat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s exists after digest mismatch: %v", name, err)
		}
	}
	assertHookIncomplete(t, manager)
	assertNoStagedFiles(t, root)
}

func TestHookCancellationKeepsRuntimeResponsiveAndKillsDescendants(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
if [ -f allow ]; then
  mkdir -p bin
  printf '#!/bin/sh\nexit 0\n' > bin/server
  chmod 700 bin/server
  exit 0
fi
sleep 300 &
child=$!
echo "$child" > child-pid
touch hook-started
wait "$child"
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.StartContext(ctx) }()
	waitForFile(t, filepath.Join(root, "hook-started"))
	started := time.Now()
	manager.Refresh(context.Background())
	if runtime := manager.Runtime(); runtime.Status != "preparing" {
		t.Fatalf("Runtime() = %+v", runtime)
	}
	if time.Since(started) > 250*time.Millisecond {
		t.Fatal("Runtime() blocked during preparation")
	}
	if err := manager.Stop(context.Background()); !errors.Is(err, ErrOperationInProgress) {
		t.Fatalf("Stop() error = %v, want operation in progress", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("StartContext() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled Hook did not return")
	}
	if manager.Runtime().Status != "offline" {
		t.Fatalf("Runtime status = %q", manager.Runtime().Status)
	}
	assertHookIncomplete(t, manager)
	assertNoStagedFiles(t, root)
	pid, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "child-pid"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Hook descendant %d still exists: %v", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	mustWrite(t, filepath.Join(root, "allow"), "yes")
	if err := manager.Start(); err != nil {
		t.Fatalf("retry after cancellation error = %v", err)
	}
	waitForOffline(t, manager)
	document, _, err := manager.instanceStore.Load()
	if err != nil || document.Local.Setup.Hook.CompletedFingerprint == nil {
		t.Fatalf("retry completion = %#v, %v", document.Local.Setup.Hook, err)
	}
}

func TestHookCancellationKillsTermIgnoringDescendantAfterLeaderExits(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
trap 'exit 0' TERM
sh -c 'trap "" TERM; echo $$ > stubborn-pid; while :; do sleep 1; done' &
touch hook-started
wait
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- manager.StartContext(ctx) }()
	waitForFile(t, filepath.Join(root, "hook-started"))
	waitForFile(t, filepath.Join(root, "stubborn-pid"))
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("StartContext() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled Hook did not return")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "stubborn-pid"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("TERM-ignoring descendant %d still exists: %v", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHookWithoutHostTargetReturnsTypedUnsupportedCapability(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.bat"), "@exit /b 0\r\n")
	source := `schema_version=1
kind="generic-server"
[setup]
mode="hook"
windows="setup.bat"
args=[]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`
	mustWrite(t, filepath.Join(root, "instance.toml"), source)
	manager := mustManager(t, root)
	if err := manager.Start(); !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("Start() error = %v", err)
	}
}

func TestWindowsHookCommandEncoderPreservesSafeBoundariesAndRejectsCmdSyntax(t *testing.T) {
	encoded, err := encodeWindowsHookCommand(`C:\Rootlet staging\setup-1.bat`, []string{"", "two words", `path\value`})
	if err != nil {
		t.Fatal(err)
	}
	if encoded != `"C:\Rootlet staging\setup-1.bat" "" "two words" "path\value"` {
		t.Fatalf("encoded command = %q", encoded)
	}
	for _, value := range []string{`a&b`, `a|b`, `%PATH%`, `a!b`, `a"b`, "a\nb", `a^b`, `(a)`} {
		if _, err := encodeWindowsHookCommand(`C:\stage\setup.bat`, []string{value}); err == nil {
			t.Fatalf("encoder accepted unsafe argument %q", value)
		}
	}
}

func TestHookTimeoutLeavesCompletionIncomplete(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), "#!/bin/sh\nsleep 300 &\nchild=$!\necho $child > timeout-child-pid\ntouch timeout-started\nwait $child\n")
	source := strings.Replace(hookExecManifest("setup.sh", "args=[]", "bin/server"), "timeout_seconds=30", "timeout_seconds=1", 1)
	mustWrite(t, filepath.Join(root, "instance.toml"), source)
	manager := mustManager(t, root)
	started := time.Now()
	if err := manager.Start(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start() error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("Hook timeout elapsed = %v", elapsed)
	}
	assertHookIncomplete(t, manager)
	assertNoStagedFiles(t, root)
	pid, err := strconv.Atoi(strings.TrimSpace(readTestFile(t, filepath.Join(root, "timeout-child-pid"))))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed-out Hook descendant %d still exists: %v", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConcurrentStartCannotEnterHookPreparation(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
touch hook-started
while [ ! -f release ]; do sleep 0.02; done
mkdir -p bin
printf '#!/bin/sh\nexit 0\n' > bin/server
chmod 700 bin/server
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { first <- manager.Start() }()
	waitForFile(t, filepath.Join(root, "hook-started"))
	go func() { second <- manager.Start() }()
	select {
	case err := <-second:
		t.Fatalf("concurrent Start entered during preparation: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	mustWrite(t, filepath.Join(root, "release"), "yes")
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("first Start() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first Start remained blocked")
	}
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("second Start remained blocked after preparation")
	}
}

func TestHookCompletionCommitRejectsConcurrentLocalRevision(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "setup.sh"), `#!/bin/sh
touch hook-started
while [ ! -f release ]; do sleep 0.02; done
mkdir -p bin
printf '#!/bin/sh\nexit 0\n' > bin/server
chmod 700 bin/server
`)
	mustWrite(t, filepath.Join(root, "instance.toml"), hookExecManifest("setup.sh", "args=[]", "bin/server"))
	manager := mustManager(t, root)
	done := make(chan error, 1)
	go func() { done <- manager.Start() }()
	waitForFile(t, filepath.Join(root, "hook-started"))
	document, state, err := manager.instanceStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	name := "concurrent edit"
	document.Definition.Name = &name
	if _, err := manager.instanceStore.Save(document, state); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "release"), "yes")
	select {
	case err := <-done:
		if !errors.Is(err, instanceconfig.ErrConflict) {
			t.Fatalf("Start() error = %v, want revision conflict", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start remained blocked")
	}
	assertHookIncomplete(t, manager)
}

func hookExecManifest(hookPath, hookArgs, command string) string {
	return `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="` + hookPath + `"
` + hookArgs + `
timeout_seconds=30
[process.exec]
command="` + command + `"
args=[]
[process.stop]
method="stdin"
command="quit"
timeout_seconds=2
`
}

func mustManager(t *testing.T, root string) *Manager {
	t.Helper()
	manager, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	if inspection, inspectErr := manager.instanceIO.InspectManifest(); inspectErr != nil {
		t.Fatal(inspectErr)
	} else if inspection.Exists {
		if _, bootstrapErr := manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: instanceconfig.BootstrapSourceRoot}); bootstrapErr != nil {
			t.Fatal(bootstrapErr)
		}
	}
	if err := manager.AcceptEULA(); err != nil {
		t.Fatal(err)
	}
	return manager
}

func stopAndWait(t *testing.T, manager *Manager) {
	t.Helper()
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForOffline(t, manager)
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertHookIncomplete(t *testing.T, manager *Manager) {
	t.Helper()
	document, _, err := manager.instanceStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if document.Local.Setup.Hook.CompletedFingerprint != nil {
		t.Fatalf("Hook completion changed after failure: %#v", document.Local.Setup.Hook)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertNoStagedFiles(t *testing.T, root string) {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(preparationStagingDirectory), "setup-*"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged files remain: %#v, %v", staged, err)
	}
}
