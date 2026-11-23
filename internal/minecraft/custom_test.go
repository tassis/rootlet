package minecraft

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveCustomLaunchUsesDirectArgumentsAndRootContainedWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "server")
	mustWrite(t, executable, "binary")
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatalf("chmod executable: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "work"), 0o700); err != nil {
		t.Fatalf("create working directory: %v", err)
	}
	resolved, err := resolveCustomLaunch(root, CustomLaunchConfig{
		Command:          "./server",
		Args:             []string{"serve", "two words"},
		WorkingDirectory: "work",
		StopCommand:      "quit",
	})
	if err != nil {
		t.Fatalf("resolveCustomLaunch() error = %v", err)
	}
	if resolved.Spec.Command != filepath.Join(root, "server") || resolved.Spec.Dir != filepath.Join(root, "work") {
		t.Fatalf("resolved launch = %+v", resolved)
	}
	if len(resolved.Spec.Args) != 2 || resolved.Spec.Args[1] != "two words" {
		t.Fatalf("arguments were shell-split: %q", resolved.Spec.Args)
	}
}

func TestCustomLaunchRejectsUnsafeConfiguration(t *testing.T) {
	for _, test := range []struct {
		name   string
		config CustomLaunchConfig
		want   string
	}{
		{name: "outside working directory", config: CustomLaunchConfig{Command: "server", WorkingDirectory: "../outside", StopCommand: "stop"}, want: "managed root"},
		{name: "multiline stop command", config: CustomLaunchConfig{Command: "server", WorkingDirectory: ".", StopCommand: "stop\nnow"}, want: "single line"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := normalizeCustomLaunch(test.config); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("normalizeCustomLaunch() error = %v, want %q", err, test.want)
			}
		})
	}
}
