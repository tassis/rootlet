package java

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	name := filepath.Base(os.Args[0])
	if strings.HasPrefix(name, "probe-helper-") {
		switch {
		case strings.Contains(name, "flood"):
			_, _ = io.WriteString(os.Stdout, strings.Repeat("x", maxProbeOutputBytes*2))
		case strings.Contains(name, "sleep"):
			time.Sleep(5 * time.Second)
		case strings.Contains(name, "pipe"):
			if os.Getenv("ROOTLET_PROBE_CHILD") == "1" {
				time.Sleep(200 * time.Millisecond)
				os.Exit(0)
			}
			child := exec.Command(os.Args[0])
			child.Env = append(os.Environ(), "ROOTLET_PROBE_CHILD=1")
			child.Stdout = os.Stdout
			child.Stderr = os.Stderr
			_ = child.Start()
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestParseVersionOutput(t *testing.T) {
	for _, test := range []struct {
		name        string
		output      string
		wantVersion string
		wantMajor   int
		wantVendor  string
		wantArch    string
	}{
		{
			name: "modern properties",
			output: `Property settings:
    java.runtime.version = 21.0.5+11-LTS
    java.vendor = Eclipse Adoptium
    os.arch = amd64
openjdk version "21.0.5" 2024-10-15 LTS`,
			wantVersion: "21.0.5+11-LTS", wantMajor: 21, wantVendor: "Eclipse Adoptium", wantArch: "amd64",
		},
		{
			name: "legacy quoted version",
			output: `java version "1.8.0_432"
Java(TM) SE Runtime Environment`,
			wantVersion: "1.8.0_432", wantMajor: 8, wantVendor: "Oracle",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := ParseVersionOutput(test.output)
			if err != nil {
				t.Fatalf("ParseVersionOutput() error = %v", err)
			}
			if result.Version != test.wantVersion || result.Major != test.wantMajor || result.Vendor != test.wantVendor || result.Architecture != test.wantArch {
				t.Fatalf("ParseVersionOutput() = %+v", result)
			}
		})
	}
}

func TestParseVersionOutputRejectsUnknownVersion(t *testing.T) {
	for _, output := range []string{"not a Java version", `openjdk version "21garbage"`} {
		if _, err := ParseVersionOutput(output); err == nil {
			t.Fatalf("ParseVersionOutput() accepted %q", output)
		}
	}
}

func TestProbeCapsCombinedOutput(t *testing.T) {
	helper := copyProbeHelper(t, "flood")
	_, err := probeExecutable(context.Background(), helper, 5*time.Second, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "output exceeds") {
		t.Fatalf("probeExecutable() error = %v, want output limit", err)
	}
}

func TestProbeBoundsTimeoutAndInheritedPipeWait(t *testing.T) {
	for _, test := range []struct {
		name      string
		helper    string
		context   func() (context.Context, context.CancelFunc)
		wantError string
		max       time.Duration
	}{
		{
			name: "direct timeout", helper: "sleep",
			context: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 75*time.Millisecond)
			},
			wantError: "timed out", max: 3 * time.Second,
		},
		{
			name: "inherited pipe", helper: "pipe",
			context:   func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			wantError: "output streams", max: 3 * time.Second,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			helper := copyProbeHelper(t, test.helper)
			ctx, cancel := test.context()
			defer cancel()
			started := time.Now()
			_, err := probeExecutable(ctx, helper, 2*time.Second, 75*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("probeExecutable() error = %v, want %q", err, test.wantError)
			}
			if elapsed := time.Since(started); elapsed > test.max {
				t.Fatalf("probeExecutable() took %v, want <= %v", elapsed, test.max)
			}
			if test.helper == "pipe" {
				time.Sleep(250 * time.Millisecond)
			}
		})
	}
}

func copyProbeHelper(t *testing.T, mode string) string {
	t.Helper()
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
	}
	target := filepath.Join(t.TempDir(), "probe-helper-"+mode+extension)
	source, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatalf("open test executable: %v", err)
	}
	defer source.Close()
	destination, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatalf("create probe helper: %v", err)
	}
	if _, err := io.Copy(destination, source); err != nil {
		destination.Close()
		t.Fatalf("copy probe helper: %v", err)
	}
	if err := destination.Close(); err != nil {
		t.Fatalf("close probe helper: %v", err)
	}
	return target
}
