package minecraft

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
)

//go:embed catalog-data.json
var catalogData []byte

type Wizard struct {
	catalog VersionCatalogService
	codec   *Codec
}

type VersionCatalog struct {
	LatestRelease string   `json:"latestRelease"`
	Versions      []string `json:"versions"`
	Stale         bool     `json:"stale"`
}
type VersionCatalogService interface {
	MinecraftVersions(context.Context) (VersionCatalog, error)
}

func NewWizard(catalog VersionCatalogService) *Wizard {
	return &Wizard{catalog: catalog, codec: NewCodec()}
}

func jsonValue(value any) json.RawMessage { data, _ := json.Marshal(value); return data }

func choices(values []string) []provider.Option {
	result := make([]provider.Option, 0, len(values))
	for _, value := range values {
		result = append(result, provider.Option{Value: jsonValue(value), Label: value})
	}
	return result
}

func (w *Wizard) DescribeDeclaration(ctx context.Context, draft provider.OnboardingDraft) (provider.OnboardingDescription, error) {
	declaration := *w
	declaration.catalog = nil
	return declaration.Describe(ctx, draft)
}

func (w *Wizard) Describe(ctx context.Context, draft provider.OnboardingDraft) (provider.OnboardingDescription, error) {
	result := provider.OnboardingDescription{Groups: []provider.FieldGroup{}, MissingParameters: []string{}, Diagnostics: provider.RuntimeDiagnostics(draft)}
	if draft.Kind != DriverID {
		return result, fmt.Errorf("unsupported provider kind")
	}
	var config Config
	if len(draft.Config) > 0 {
		if err := strictJSON(draft.Config, &config); err != nil {
			result.Diagnostics = append(result.Diagnostics, configDiagnostic(server.DiagnosticInvalidFieldType, "config", "Invalid game configuration."))
			return result, nil
		}
	}
	fields := []provider.Field{{Key: "config.platform", Label: "Platform", Type: provider.FieldSelect, Required: true, Options: choices([]string{"vanilla", "fabric", "neoforge", "forge"}), OptionsStatus: provider.OptionsReady}}
	if draft.Setup == nil {
		result.MissingParameters = append(result.MissingParameters, "setup")
	}
	if config.Platform == "" {
		result.MissingParameters = append(result.MissingParameters, "config.platform")
	}
	managed := draft.Setup != nil && draft.Setup.Mode == server.SetupManaged
	if managed {
		fields[0].SuggestedValue = jsonValue("vanilla")
	}
	var versions []string
	var latestRelease string
	loaderVersions := []string{}
	if managed && config.Platform != "" {
		var maintained struct {
			Minecraft []string                       `json:"minecraft"`
			Platforms map[string]map[string][]string `json:"platforms"`
		}
		_ = json.Unmarshal(catalogData, &maintained)
		status := &provider.CatalogStatus{State: provider.CatalogUnavailable, Message: "Version catalog is unavailable. Retry."}
		if w.catalog != nil {
			catalog, err := w.catalog.MinecraftVersions(ctx)
			if err == nil {
				status.State = provider.CatalogFresh
				if catalog.Stale {
					status.State = provider.CatalogStale
				}
				status.Message = ""
				versions = append([]string{}, catalog.Versions...)
				latestRelease = catalog.LatestRelease
				if byVersion, ok := maintained.Platforms[config.Platform]; ok {
					versions = []string{}
					for _, version := range maintained.Minecraft {
						if _, exists := byVersion[version]; exists && slices.Contains(catalog.Versions, version) {
							versions = append(versions, version)
						}
					}
					loaderVersions = append(loaderVersions, byVersion[config.Version]...)
				}
				status.Revision = fmt.Sprintf("%x", sha256.Sum256(append(jsonValue(catalog), catalogData...)))
				if config.Version != "" && !slices.Contains(versions, config.Version) {
					result.Diagnostics = append(result.Diagnostics, configDiagnostic("unsupported-version", "config.version", "The selected game version is not available for this platform."))
				}
			}
		}
		result.Catalog = status
		versionField := provider.Field{Key: "config.version", Label: "Game version", Type: provider.FieldSelect, Required: true, Options: choices(versions), OptionsStatus: provider.OptionsReady}
		if status.State == provider.CatalogUnavailable {
			versionField.OptionsStatus = provider.OptionsUnavailable
		} else if len(versions) > 0 {
			recommended := versions[0]
			if slices.Contains(versions, latestRelease) {
				recommended = latestRelease
			}
			versionField.SuggestedValue = jsonValue(recommended)
		}
		fields = append(fields, versionField)
		if config.Version == "" {
			result.MissingParameters = append(result.MissingParameters, "config.version")
		}
		if config.Platform != "vanilla" {
			field := provider.Field{Key: "config.platformVersion", Label: "Loader version", Type: provider.FieldSelect, Required: true, Options: choices(loaderVersions), OptionsStatus: provider.OptionsReady}
			if config.Platform == "forge" {
				field.Type = provider.FieldText
			}
			if config.Version == "" {
				field.OptionsStatus = provider.OptionsNeedsInput
				field.Needs = []string{"config.version"}
			} else if status.State == provider.CatalogUnavailable {
				field.OptionsStatus = provider.OptionsUnavailable
			}
			if field.OptionsStatus == provider.OptionsReady && len(loaderVersions) > 0 {
				field.SuggestedValue = jsonValue(loaderVersions[0])
			}
			fields = append(fields, field)
			if config.PlatformVersion == nil {
				result.MissingParameters = append(result.MissingParameters, "config.platformVersion")
			} else if status.State != provider.CatalogUnavailable && config.Platform != "forge" && config.Version != "" && !slices.Contains(loaderVersions, *config.PlatformVersion) {
				result.Diagnostics = append(result.Diagnostics, configDiagnostic("unsupported-loader", "config.platformVersion", "The selected loader version is not available for this game version."))
			}
		}
	}
	if !managed && (config.Version != "" || config.PlatformVersion != nil) {
		// Retained metadata from a managed choice must remain editable when an
		// external wrapper is chosen, including partially cleared version pairs.
		fields = append(fields, provider.Field{Key: "config.version", Label: "Game version (optional)", Type: provider.FieldText})
		if config.Platform != "vanilla" {
			fields = append(fields, provider.Field{Key: "config.platformVersion", Label: "Loader version (optional)", Type: provider.FieldText})
		}
	}
	runtimeFields := []provider.Field{{Key: "name", Label: "Name", Type: provider.FieldText}}
	if managed {
		runtimeFields[0].SuggestedValue = jsonValue("Minecraft Server")
	}
	if draft.Process != nil {
		switch draft.Process.Family {
		case server.FamilyJava:
			runtimeFields = append(runtimeFields,
				provider.Field{Key: "runtimeId", Label: "Runtime", Type: provider.FieldText, SuggestedValue: jsonValue("auto")},
				provider.Field{Key: "process.java.initialHeap", Label: "Initial memory", Type: provider.FieldText},
				provider.Field{Key: "process.java.maximumHeap", Label: "Maximum memory", Type: provider.FieldText},
				provider.Field{Key: "process.java.jvmArgs", Label: "JVM arguments", Type: provider.FieldArgv},
				provider.Field{Key: "process.java.args", Label: "Server arguments", Type: provider.FieldArgv, SuggestedValue: jsonValue([]string{"nogui"})})
			if !managed {
				runtimeFields = append(runtimeFields, provider.Field{Key: "process.java.jar", Label: "JAR path", Type: provider.FieldText})
			} else {
				for i := range runtimeFields {
					switch runtimeFields[i].Key {
					case "process.java.initialHeap":
						runtimeFields[i].SuggestedValue = jsonValue("1G")
					case "process.java.maximumHeap":
						runtimeFields[i].SuggestedValue = jsonValue("4G")
					}
				}
			}
		case server.FamilyScript:
			runtimeFields = append(runtimeFields,
				provider.Field{Key: "process.script.unix", Label: "Unix script", Type: provider.FieldText},
				provider.Field{Key: "process.script.windows", Label: "Windows script", Type: provider.FieldText},
				provider.Field{Key: "process.script.args", Label: "Script arguments", Type: provider.FieldArgv})
		case server.FamilyExec:
			runtimeFields = append(runtimeFields,
				provider.Field{Key: "process.exec.command", Label: "Executable", Type: provider.FieldText, Required: true},
				provider.Field{Key: "process.exec.args", Label: "Arguments", Type: provider.FieldArgv})
		}
	}
	result.Groups = append(result.Groups, provider.FieldGroup{ID: "game", Label: "Game", Fields: fields}, provider.FieldGroup{ID: "runtime", Label: "Runtime", Fields: runtimeFields})
	if draft.Process == nil {
		result.MissingParameters = append(result.MissingParameters, "process")
	}
	if draft.Setup != nil && draft.Process != nil && config.Platform != "" {
		input, err := draft.DefinitionInput()
		if err != nil {
			return result, err
		}
		normalized, diagnostics := w.codec.Normalize(input)
		result.Diagnostics = append(result.Diagnostics, diagnostics...)
		result.Diagnostics = append(result.Diagnostics, draft.CommonDiagnostics(normalized)...)
	}
	result.CanSubmit = len(result.MissingParameters) == 0 && len(result.Diagnostics) == 0 && (!managed || (result.Catalog != nil && result.Catalog.State != provider.CatalogUnavailable))
	return result, nil
}
