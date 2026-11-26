package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	minecraft "github.com/tassis/rootlet/internal/lifecycle"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

func TestInstanceAPISanitizersRemoveHostAndManagedAuthorityDetails(t *testing.T) {
	snapshot := minecraft.InstanceSnapshot{
		Root: "/private/instance", Configuration: minecraft.InstanceConfigurationStatus{Path: "/private/instance/.rootlet/instance.json"},
		Deployment: minecraft.DeploymentSummary{Mode: rootletinstance.SetupManaged, Artifact: &minecraft.DeploymentArtifactSummary{ID: "provider:https://secret.invalid/artifact", Algorithm: "sha256", Digest: "artifact-secret"}, PreparationError: "failed /private/staging/file from https://secret.invalid"},
		Launch: minecraft.LaunchSummary{
			Java: "/private/java", Target: ".rootlet/cache/setup/sha1-secret", ResolvedCommand: []string{"/private/java", "-jar", "/private/server.jar"}, Error: "failed at /private/staging/file from https://secret.invalid", Warnings: []string{"warning C:\\secret\\java.exe"},
			JVMArgs:    []string{"-Ddir=/home/alice/My Server", `-Dpath=C:\Program Files\Java`, "-Ddata=/home/使用者/秘密", "--token=supersecret"},
			ServerArgs: []string{"--url=https://secret.invalid/artifact", "--cache=.rootlet/cache/setup/secret", "nogui"},
		},
		Readiness: []minecraft.ReadinessCheck{{ID: "launch", State: "blocked", Detail: "failed /private/cache/file"}, {ID: "setup", State: "ready", Detail: "provider:https://secret.invalid/artifact is locked with artifact-secret"}},
	}
	snapshot.Configuration.Diagnostics = []rootletinstance.Diagnostic{{Path: "/private/instance/.rootlet/instance.json", Message: "bad https://secret.invalid at /private/cache"}}
	sanitized := sanitizedInstance(snapshot)
	encoded, _ := json.Marshal(sanitized)
	for _, private := range []string{"/private", "sha1-secret", "secret.invalid", `C:\\secret`, "Program Files", "使用者", "supersecret", "/home/alice"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("sanitized instance leaked host paths: %s", encoded)
		}
	}
	if sanitized.Launch.ServerArgs[len(sanitized.Launch.ServerArgs)-1] != "nogui" {
		t.Fatalf("sanitized instance removed safe argument: %#v", sanitized.Launch.ServerArgs)
	}
	if sanitized.Deployment.Artifact != nil || sanitized.Readiness[1].Detail != "Managed setup is complete. The provider artifact is locked and verified." {
		t.Fatalf("sanitized instance exposed provider authority: %#v / %#v", sanitized.Deployment.Artifact, sanitized.Readiness[1])
	}
	pending := sanitizedInstance(minecraft.InstanceSnapshot{Readiness: []minecraft.ReadinessCheck{{ID: "launch", State: "pending", Detail: "private generated target"}}})
	if detail := pending.Readiness[0].Detail; detail != "The managed launch command will be generated during preparation." {
		t.Fatalf("pending launch detail = %q", detail)
	}
	generatedJar := ".rootlet/cache/setup/private"
	localSetup := rootletinstance.LocalSetup{
		Mode: rootletinstance.SetupManaged,
		Managed: &rootletinstance.ManagedLocalState{
			InstallerInput:  rootletinstance.InstallerInput{Source: "provider", ProviderArtifact: &rootletinstance.ProviderArtifact{ID: "vanilla", URL: "https://secret.invalid/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}},
			GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: "jar", Jar: &generatedJar}, Completed: true,
		},
	}
	local := rootletinstance.LocalState{Setup: localSetup}
	configuration := sanitizedConfiguration(minecraft.ConfigurationSnapshot{ConfigurationPath: "/private/config", Local: &local, Diagnostics: []rootletinstance.Diagnostic{{Path: "C:\\private\\instance.json", Message: "bad /private/cache and https://secret.invalid"}}})
	encoded, _ = json.Marshal(configuration)
	if strings.Contains(string(encoded), "secret.invalid") || strings.Contains(string(encoded), "cache/setup") || strings.Contains(string(encoded), "/private") {
		t.Fatalf("sanitized configuration leaked managed authority: %s", encoded)
	}
	if configuration.Local == nil || configuration.Local.Setup.Mode != rootletinstance.SetupManaged {
		t.Fatalf("sanitized configuration lost setup mode: %#v", configuration.Local)
	}
	for _, err := range []error{
		startAPIError(errors.New("https://secret.invalid /private/cache"), "Vanilla server preparation failed. Check the Rootlet logs and retry Start."),
		startAPIError(errors.New("failed"), "failed at /private/cache from https://secret.invalid"),
		instanceConfigurationAPIError(fmt.Errorf("%w: /private/cache", instanceconfig.ErrConflict), "save instance configuration"),
		instanceMutationAPIError(fmt.Errorf("%w: https://secret.invalid", rootletinstance.ErrIdentityImmutable), "bootstrap instance"),
		instanceReadAPIError(fmt.Errorf("%w: /private/instance.json", instanceconfig.ErrNotFound), "preview instance export"),
		settingsAPIError(fmt.Errorf("%w: /private/settings.json", rootsettings.ErrConflict)),
		settingsAPIError(errors.New("https://secret.invalid/private/settings.json")),
		serverSettingsAPIError(&rootletinstance.Problem{Category: rootletinstance.ProblemInvalid, Message: "invalid /private/server.properties"}, "save"),
		serverSettingsAPIError(errors.New("https://secret.invalid/private/server.properties"), "read"),
		stopAPIError(&minecraft.OperationInProgressError{Operation: "/private/stop"}),
		commandAPIError(errors.New("command failed at https://secret.invalid/private/socket")),
		javaAPIError(&runtimejava.ValidationError{Message: "invalid /private/java"}, "install Java runtime"),
	} {
		if strings.Contains(err.Error(), "secret.invalid") || strings.Contains(err.Error(), "/private") {
			t.Fatalf("instance API error leaked internals: %v", err)
		}
	}
}

func TestLifecycleAPIErrorCategoriesAreStableAndSanitized(t *testing.T) {
	secret := "https://token@example.test/private /private/cache"
	for _, test := range []struct {
		name        string
		err         error
		preparation string
		status      int
		detail      string
	}{
		{name: "operation", err: &minecraft.OperationInProgressError{Operation: secret}, status: http.StatusConflict, detail: "current state or capabilities"},
		{name: "unsupported", err: &minecraft.UnsupportedCapabilityError{Capability: secret}, status: http.StatusConflict, detail: "current state or capabilities"},
		{name: "provider network", err: &rootletinstance.Problem{Category: rootletinstance.ProblemUnavailable, Message: "Provider resource is unavailable.", Cause: errors.New(secret)}, preparation: "download failed from " + secret, status: http.StatusBadGateway, detail: "[provider URL]"},
		{name: "provider policy", err: &rootletinstance.Problem{Category: rootletinstance.ProblemIntegrity, Message: "The provider resource failed verification.", Cause: errors.New(secret)}, status: http.StatusBadGateway, detail: "provider resource"},
		{name: "java provider", err: &runtimejava.ExternalError{Op: "download", Err: errors.New(secret)}, status: http.StatusBadGateway, detail: "provider resource"},
		{name: "unknown", err: errors.New(secret), preparation: secret, status: http.StatusInternalServerError, detail: "Review Rootlet logs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mapped := prepareAPIError(test.err, test.preparation)
			statusErr, ok := mapped.(huma.StatusError)
			if !ok || statusErr.GetStatus() != test.status || !strings.Contains(mapped.Error(), test.detail) {
				t.Fatalf("mapped error = %T/%v, want status %d containing %q", mapped, mapped, test.status, test.detail)
			}
			if strings.Contains(mapped.Error(), "token@example.test") || strings.Contains(mapped.Error(), "/private") {
				t.Fatalf("mapped error leaked private details: %v", mapped)
			}
		})
	}
	readError := instanceReadAPIError(errors.New(secret), "preview instance export")
	if statusErr, ok := readError.(huma.StatusError); !ok || statusErr.GetStatus() != http.StatusInternalServerError {
		t.Fatalf("unknown read error = %T/%v", readError, readError)
	}
}
