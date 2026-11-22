package minecraft

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSnapshotDiscoversMinecraftRoot(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	mustWrite(t, filepath.Join(root, "forge-installer.jar"), "installer")
	mustWrite(t, filepath.Join(root, "server.properties"), "motd=Test Server\nserver-port=25570\nmax-players=12\n")
	mustWrite(t, filepath.Join(root, "eula.txt"), "eula=true\n")

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	snapshot := manager.Snapshot()

	if snapshot.Jar != "server.jar" {
		t.Fatalf("Jar = %q, want server.jar", snapshot.Jar)
	}
	if len(snapshot.JarCandidates) != 1 {
		t.Fatalf("JarCandidates = %v, want only server.jar", snapshot.JarCandidates)
	}
	if !snapshot.PropertiesExists || !snapshot.EULAAccepted {
		t.Fatalf("root files were not detected: %+v", snapshot)
	}
	if snapshot.MOTD != "Test Server" || snapshot.Port != 25570 || snapshot.MaxPlayers != 12 {
		t.Fatalf("server.properties was not parsed: %+v", snapshot)
	}
}

func TestLogBufferReturnsIncrementalBatchesAndResetsExpiredCursor(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("first")
	first := buffer.After(0)
	if first.Cursor != 1 || first.Reset || len(first.Lines) != 1 || first.Lines[0] != "first" {
		t.Fatalf("first batch = %+v", first)
	}
	buffer.Append("second")
	second := buffer.After(first.Cursor)
	if second.Cursor != 2 || second.Reset || len(second.Lines) != 1 || second.Lines[0] != "second" {
		t.Fatalf("second batch = %+v", second)
	}

	for index := 0; index < maxLogLines; index++ {
		buffer.Append("retained")
	}
	expired := buffer.After(1)
	if !expired.Reset || expired.Cursor != uint64(maxLogLines+2) || len(expired.Lines) != maxLogLines {
		t.Fatalf("expired batch = cursor %d, reset %t, lines %d", expired.Cursor, expired.Reset, len(expired.Lines))
	}
	future := buffer.After(expired.Cursor + 1)
	if !future.Reset || len(future.Lines) != maxLogLines {
		t.Fatalf("future cursor batch = cursor %d, reset %t, lines %d", future.Cursor, future.Reset, len(future.Lines))
	}
}

func TestSendCommandRequiresRunningServer(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.SendCommand(context.Background(), "list"); err == nil {
		t.Fatal("SendCommand() error = nil, want not-running error")
	}
}

func TestSnapshotUsesEmptyCollections(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	snapshot := manager.Snapshot()
	if snapshot.Logs == nil || snapshot.Players == nil || snapshot.JarCandidates == nil {
		t.Fatalf("snapshot contains nil collection: %+v", snapshot)
	}
}

func TestManagerPrefersBundledJava(t *testing.T) {
	root := t.TempDir()
	executable := "java"
	if runtime.GOOS == "windows" {
		executable = "java.exe"
	}
	java := filepath.Join(root, ".rootlet", "runtime", "java", "bin", executable)
	if err := os.MkdirAll(filepath.Dir(java), 0o700); err != nil {
		t.Fatalf("create java directory: %v", err)
	}
	mustWrite(t, java, "runtime")
	if err := os.Chmod(java, 0o700); err != nil {
		t.Fatalf("chmod java: %v", err)
	}

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if manager.Snapshot().Java != java {
		t.Fatalf("Java = %q, want %q", manager.Snapshot().Java, java)
	}
}

func TestServerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a POSIX shell")
	}

	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "jar")
	fakeJava := filepath.Join(root, "fake-java")
	mustWrite(t, fakeJava, "#!/bin/sh\nwhile IFS= read -r line; do\n  echo got:$line\n  [ \"$line\" = stop ] && exit 0\ndone\n")
	if err := os.Chmod(fakeJava, 0o700); err != nil {
		t.Fatalf("chmod fake java: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, ".rootlet"), 0o700); err != nil {
		t.Fatalf("create config directory: %v", err)
	}
	mustWrite(t, filepath.Join(root, ".rootlet", "config.json"), `{"java":"`+fakeJava+`"}`)

	manager, err := NewManager(root)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if manager.Snapshot().Status != "starting" {
		t.Fatalf("status = %q, want starting", manager.Snapshot().Status)
	}
	manager.Refresh(context.Background())
	if manager.Snapshot().Status != "online" {
		t.Fatalf("status = %q, want online after refresh", manager.Snapshot().Status)
	}
	if err := manager.SendCommand(context.Background(), "list"); err != nil {
		t.Fatalf("SendCommand() error = %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for manager.Snapshot().Status != "offline" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	snapshot := manager.Snapshot()
	if snapshot.Status != "offline" {
		t.Fatal("server did not stop before the deadline")
	}
	logs := strings.Join(snapshot.Logs, "\n")
	if !strings.Contains(logs, "got:list") || !strings.Contains(logs, "got:stop") {
		t.Fatalf("server did not receive commands; logs:\n%s", logs)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
