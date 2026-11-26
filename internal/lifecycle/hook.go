package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	ownedprocess "github.com/tassis/rootlet/internal/process"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

func (m *Manager) prepareHook(ctx context.Context, document instanceconfig.Document, state instanceconfig.State) (instanceconfig.Document, instanceconfig.State, error) {
	hook, local := document.Definition.Setup.Hook, document.Local.Setup.Hook
	if hook == nil || local == nil {
		return document, state, errors.New("Hook setup authority is incomplete")
	}
	if local.CompletedFingerprint != nil && *local.CompletedFingerprint == local.Fingerprint {
		return document, state, nil
	}
	var target string
	var digest string
	if runtime.GOOS == "windows" {
		if hook.Windows == nil || local.WindowsSHA256 == nil {
			return document, state, &UnsupportedCapabilityError{Capability: "Hook preparation", Detail: "no Windows Hook target was declared"}
		}
		target, digest = *hook.Windows, *local.WindowsSHA256
	} else {
		if hook.Unix == nil || local.UnixSHA256 == nil {
			return document, state, &UnsupportedCapabilityError{Capability: "Hook preparation", Detail: "no Unix Hook target was declared"}
		}
		target, digest = *hook.Unix, *local.UnixSHA256
	}
	timeoutContext, cancel := context.WithTimeout(ctx, time.Duration(hook.TimeoutSeconds)*time.Second)
	defer cancel()
	staged, err := ownedprocess.StageVerifiedSetupInput(timeoutContext, m.root, target, digest)
	if err != nil {
		return document, state, fmt.Errorf("verify Hook setup input: %w", err)
	}
	defer staged.Close()
	command, args, err := resolveHookCommand(staged.Path, hook.Args)
	if err != nil {
		return document, state, err
	}
	if err := ownedprocess.RunPreparationCommand(timeoutContext, command, args, m.root, m.logs); err != nil {
		return document, state, fmt.Errorf("run Hook setup: %w", err)
	}
	completed, next, err := m.instanceIO.CommitHookCompletion(state)
	if err != nil {
		return document, state, fmt.Errorf("commit Hook completion: %w", err)
	}
	return completed, next, nil
}

func encodeWindowsHookCommand(stagedPath string, authoredArgs []string) (string, error) {
	values := append([]string{stagedPath}, authoredArgs...)
	encoded := make([]string, 0, len(values))
	for _, value := range values {
		if strings.ContainsAny(value, "\x00\r\n\"%!^&|<>()") {
			return "", fmt.Errorf("Windows Hook argument %q cannot be represented exactly by the controlled cmd.exe adapter", value)
		}
		encoded = append(encoded, `"`+value+`"`)
	}
	return strings.Join(encoded, " "), nil
}
