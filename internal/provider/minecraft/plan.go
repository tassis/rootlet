package minecraft

import (
	"context"
	"fmt"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
)

func (p *Provider) Plan(ctx context.Context, request provider.PreparationRequest) []server.PreparationPlanStep {
	document := request.Document
	platform := "managed platform"
	if config, err := ReadConfig(document.Definition); err == nil && config.Platform != "" {
		platform = config.Platform
	}
	if _, supported := managed.AdapterFor(platform); !supported {
		return []server.PreparationPlanStep{{ID: "platform-support", Label: "Managed platform unavailable", Detail: fmt.Sprintf("%s preparation is not available in this Rootlet build.", platform), Decision: "blocked"}}
	}
	local := document.Local.Setup.Managed
	bundled := local != nil && local.InstallerInput.Source == "bundled"
	locked := local != nil && local.InstallerInput.ProviderArtifact != nil
	completed := local != nil && local.Completed
	providerDecision, providerDetail := "run", "Resolve and integrity-check the declared provider metadata."
	if locked {
		providerDecision, providerDetail = "skip", "Reuse the immutable provider artifact identity already locked by Rootlet."
	} else if bundled {
		providerDecision, providerDetail = "skip", "Use the immutable bundled installer adopted with the declaration."
	}
	cacheDecision, cacheDetail := "run", "Hash the cached provider artifact when present."
	downloadDecision, downloadDetail := "conditional", "Run only when no valid cached artifact exists."
	verifyDecision, verifyDetail := "run", "Require the provider-published digest before launch generation."
	if bundled {
		cacheDecision, cacheDetail = "skip", "Bundled installer bytes are read from the adopted Instance path."
		downloadDecision, downloadDetail = "skip", "Bundled installer bytes do not require a provider download."
		verifyDetail = "Require the adopted bundled SHA-256 before installer execution."
	}
	if completed && platform != "vanilla" {
		cacheDecision, cacheDetail = "skip", "Preparation is committed; validate generated launch output without reacquiring installer bytes."
		downloadDecision, downloadDetail = "skip", "Preparation is committed; no installer download will run."
		verifyDecision, verifyDetail = "skip", "Preparation is committed; installer verification is not repeated."
	}
	steps := []server.PreparationPlanStep{
		{ID: "provider-metadata", Label: "Resolve provider metadata", Detail: providerDetail, Decision: providerDecision},
		{ID: "artifact-cache", Label: "Check verified artifact cache", Detail: cacheDetail, Decision: cacheDecision},
		{ID: "artifact-download", Label: "Download provider artifact", Detail: downloadDetail, Decision: downloadDecision},
		{ID: "artifact-verify", Label: "Verify installer artifact", Detail: verifyDetail, Decision: verifyDecision},
	}
	installerDecision, installerDetail := "run", fmt.Sprintf("Run the verified %s installer without starting the server.", platform)
	if platform == "vanilla" {
		installerDecision, installerDetail = "skip", "Not required for Vanilla; no installer will run."
	} else if completed {
		installerDecision, installerDetail = "skip", "Preparation is committed; validate generated launch output without rerunning the installer."
	}
	steps = append(steps, server.PreparationPlanStep{ID: "installer-execute", Label: "Run verified installer", Detail: installerDetail, Decision: installerDecision}, server.PreparationPlanStep{ID: "launch-discovery", Label: "Discover launch target", Detail: "Create the Rootlet-owned launch description without starting the server.", Decision: "run"})
	steps = append(steps, p.javaPlan(ctx, request)...)
	return append(steps, server.PreparationPlanStep{ID: "commit", Label: "Commit preparation", Detail: "Persist completion only after every required operation succeeds.", Decision: "run"})
}

func (p *Provider) javaPlan(ctx context.Context, request provider.PreparationRequest) []server.PreparationPlanStep {
	process, local := request.Document.Definition.Process.Java, request.Document.Local.Java
	if process == nil || local == nil {
		return javaInstallationSteps("skip", "This launch does not require managed Java installation.")
	}
	if local.Runtime != "auto" {
		detail := fmt.Sprintf("Keep the explicit runtime selection %q; Rootlet will not install or replace it.", local.Runtime)
		return append([]server.PreparationPlanStep{{ID: "java-inspect", Label: "Preserve selected Java runtime", Detail: detail, Decision: "skip"}}, javaInstallationSteps("skip", detail)...)
	}
	providerMajor, _ := p.JavaMajor(request.Document.Definition, request.Document.Local)
	required := java.EffectiveMajor(process.MinimumVersion, providerMajor)
	providerLocked := request.Document.Local.Setup.Managed != nil && request.Document.Local.Setup.Managed.InstallerInput.ProviderArtifact != nil
	if required == nil {
		detail := "Provider metadata will determine whether an exact Java runtime is required."
		return append([]server.PreparationPlanStep{{ID: "java-inspect", Label: "Inspect installed Java runtimes", Detail: detail, Decision: "run"}}, javaInstallationSteps("conditional", detail)...)
	}
	detail := fmt.Sprintf("Scan for a valid exact Java %d runtime.", *required)
	decision := "run"
	installDetail := fmt.Sprintf("Install Eclipse Temurin %d because no valid exact runtime is currently available.", *required)
	inventory, inventoryErr := request.Inventory.LocalInventory(ctx)
	if !providerLocked {
		decision = "conditional"
		if inventoryErr == nil && java.HasExact(inventory, *required) {
			installDetail = fmt.Sprintf("Java %d is available; provider metadata will confirm whether that exact major can be reused.", *required)
		} else {
			installDetail = "Provider metadata will confirm the exact Java major; install it only when no valid exact runtime is available."
		}
	} else if inventoryErr == nil && java.HasExact(inventory, *required) {
		decision, installDetail = "skip", fmt.Sprintf("Java %d is already available; reuse it without downloading Java.", *required)
	} else if inventoryErr != nil {
		decision, installDetail = "conditional", fmt.Sprintf("Rescan Java %d during preparation; install it only if still unavailable.", *required)
	}
	return append([]server.PreparationPlanStep{{ID: "java-inspect", Label: "Inspect installed Java runtimes", Detail: detail, Decision: "run"}}, javaInstallationSteps(decision, installDetail)...)
}

func javaInstallationSteps(decision, detail string) []server.PreparationPlanStep {
	return []server.PreparationPlanStep{
		{ID: "java-catalog", Label: "Resolve Java package", Detail: detail, Decision: decision},
		{ID: "java-download", Label: "Download Java runtime", Detail: detail, Decision: decision},
		{ID: "java-extract", Label: "Extract Java runtime", Detail: detail, Decision: decision},
		{ID: "java-validate", Label: "Validate Java runtime", Detail: detail, Decision: decision},
		{ID: "java-activate", Label: "Activate Java runtime", Detail: detail, Decision: decision},
	}
}
