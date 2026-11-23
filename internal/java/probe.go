package java

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxProbeOutputBytes = 64 << 10
	defaultProbeTimeout = 3 * time.Second
	probeWaitDelay      = 500 * time.Millisecond
)

var (
	quotedVersionPattern = regexp.MustCompile(`(?i)version\s+"([^"]+)"`)
	propertyPattern      = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9._-]+)\s*=\s*(.*?)\s*$`)
	leadingMajorPattern  = regexp.MustCompile(`^(\d+)(?:\.(\d+))?(?:[._+\-][0-9A-Za-z._+\-]*)?$`)
)

type ProbeResult struct {
	Vendor       string
	Version      string
	Major        int
	Architecture string
}

type ProbeFunc func(context.Context, string) (ProbeResult, error)

func Probe(ctx context.Context, executable string) (ProbeResult, error) {
	return probeExecutable(ctx, executable, defaultProbeTimeout, probeWaitDelay)
}

func probeExecutable(ctx context.Context, executable string, timeout, waitDelay time.Duration) (ProbeResult, error) {
	probeContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output := &limitedOutput{limit: maxProbeOutputBytes}
	command := exec.CommandContext(probeContext, executable, "-XshowSettings:properties", "-version")
	command.Stdout = output
	command.Stderr = output
	command.WaitDelay = waitDelay
	err := command.Run()
	if probeContext.Err() != nil {
		return ProbeResult{}, errors.New("Java version probe timed out")
	}
	if output.overflowed() {
		return ProbeResult{}, errors.New("Java version probe output exceeds the size limit")
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return ProbeResult{}, errors.New("Java version probe did not close its output streams")
	}
	if err != nil {
		return ProbeResult{}, fmt.Errorf("Java version probe failed: %w", err)
	}
	return ParseVersionOutput(output.String())
}

type limitedOutput struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	limit    int
	overflow bool
}

func (w *limitedOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.limit - w.buffer.Len()
	if remaining > 0 {
		if remaining > len(data) {
			remaining = len(data)
		}
		_, _ = w.buffer.Write(data[:remaining])
	}
	if remaining < len(data) {
		w.overflow = true
	}
	return len(data), nil
}

func (w *limitedOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buffer.String()
}

func (w *limitedOutput) overflowed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.overflow
}

func ParseVersionOutput(output string) (ProbeResult, error) {
	properties := make(map[string]string)
	for _, match := range propertyPattern.FindAllStringSubmatch(output, -1) {
		properties[match[1]] = strings.TrimSpace(match[2])
	}
	version := properties["java.runtime.version"]
	if version == "" {
		version = properties["java.version"]
	}
	if version == "" {
		match := quotedVersionPattern.FindStringSubmatch(output)
		if len(match) > 1 {
			version = match[1]
		}
	}
	major, err := ParseMajor(version)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("cannot determine Java version: %w", err)
	}
	vendor := properties["java.vendor"]
	if vendor == "" {
		vendor = vendorFromOutput(output)
	}
	return ProbeResult{
		Vendor:       vendor,
		Version:      version,
		Major:        major,
		Architecture: properties["os.arch"],
	}, nil
}

func ParseMajor(version string) (int, error) {
	version = strings.TrimSpace(version)
	match := leadingMajorPattern.FindStringSubmatch(version)
	if len(match) == 0 {
		return 0, fmt.Errorf("unsupported version %q", version)
	}
	major, _ := strconv.Atoi(match[1])
	if major == 1 {
		if len(match) < 3 || match[2] == "" {
			return 0, fmt.Errorf("unsupported legacy version %q", version)
		}
		major, _ = strconv.Atoi(match[2])
	}
	if major <= 0 {
		return 0, fmt.Errorf("unsupported version %q", version)
	}
	return major, nil
}

func vendorFromOutput(output string) string {
	lower := strings.ToLower(output)
	switch {
	case strings.Contains(lower, "temurin") || strings.Contains(lower, "adoptium"):
		return "Eclipse Adoptium"
	case strings.Contains(lower, "openjdk"):
		return "OpenJDK"
	case strings.Contains(lower, "java(tm)"):
		return "Oracle"
	default:
		return ""
	}
}
