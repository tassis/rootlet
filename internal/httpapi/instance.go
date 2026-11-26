package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	minecraft "github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	rootletinstance "github.com/tassis/rootlet/internal/server"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

type instanceOutput struct {
	Body minecraft.InstanceSnapshot
}

type instanceInput struct {
	InspectManifest bool `query:"inspectManifest"`
}

type instanceConfigurationOutput struct {
	Body configurationView
}

// The HTTP view cannot serialize private acquisition or provider authority,
// even if a future LocalState field is added without updating the sanitizer.
type configurationView struct {
	IdentityLocked    bool                         `json:"identityLocked"`
	State             string                       `json:"state"`
	Exists            bool                         `json:"exists"`
	Definition        *rootletinstance.Definition  `json:"definition"`
	Local             *runtimeView                 `json:"local"`
	Revision          *string                      `json:"revision"`
	ConfigurationPath string                       `json:"configurationPath"`
	Diagnostics       []rootletinstance.Diagnostic `json:"diagnostics"`
}

type runtimeView struct {
	Java  *rootletinstance.JavaLocalState `json:"java"`
	Setup struct {
		Mode     string    `json:"mode"`
		Managed  *struct{} `json:"managed,omitempty"`
		Hook     *struct{} `json:"hook,omitempty"`
		External *struct{} `json:"external,omitempty"`
	} `json:"setup"`
}

func configurationResponse(snapshot minecraft.ConfigurationSnapshot) configurationView {
	view := configurationView{IdentityLocked: snapshot.IdentityLocked, State: snapshot.State, Exists: snapshot.Exists, Definition: snapshot.Definition, Revision: snapshot.Revision, ConfigurationPath: snapshot.ConfigurationPath, Diagnostics: snapshot.Diagnostics}
	if snapshot.Local != nil {
		view.Local = &runtimeView{Java: snapshot.Local.Java}
		view.Local.Setup.Mode = snapshot.Local.Setup.Mode
		switch snapshot.Local.Setup.Mode {
		case rootletinstance.SetupManaged:
			view.Local.Setup.Managed = &struct{}{}
		case rootletinstance.SetupHook:
			view.Local.Setup.Hook = &struct{}{}
		case rootletinstance.SetupExternal:
			view.Local.Setup.External = &struct{}{}
		}
	}
	return view
}

type instanceConfigurationInput struct {
	Body minecraft.ConfigurationUpdate
}

type instanceBootstrapInput struct {
	Body struct {
		Source           instanceconfig.BootstrapSource `json:"source,omitempty" enum:"root,upload,guided"`
		Content          string                         `json:"content,omitempty"`
		JavaRuntime      string                         `json:"javaRuntime,omitempty"`
		Draft            json.RawMessage                `json:"draft,omitempty"`
		ManifestRevision *string                        `json:"manifestRevision,omitempty" minLength:"64" maxLength:"64"`
	}
}

type instanceImportInput struct {
	Body struct {
		Source  instanceconfig.BootstrapSource `json:"source" enum:"root,upload"`
		Content string                         `json:"content,omitempty"`
	}
}

type instanceImportOutput struct{ Body instanceconfig.ImportPreview }

type instanceDraftInput struct {
	Body struct {
		Revision string          `json:"revision" minLength:"64" maxLength:"64"`
		Draft    json.RawMessage `json:"draft"`
	}
}

type instanceBootstrapOutput struct {
	Body struct {
		Configuration configurationView          `json:"configuration"`
		Readiness     []minecraft.ReadinessCheck `json:"readiness"`
	}
}

type instanceExportPreview struct {
	Content             string  `json:"content"`
	LocalRevision       string  `json:"localRevision"`
	DestinationExists   bool    `json:"destinationExists"`
	DestinationRevision *string `json:"destinationRevision"`
}

type instanceExportOutput struct {
	Body instanceExportPreview
}

type instanceExportInput struct {
	Body struct {
		LocalRevision             string  `json:"localRevision" minLength:"64" maxLength:"64"`
		ExpectedDestinationExists bool    `json:"expectedDestinationExists"`
		DestinationRevision       *string `json:"destinationRevision" minLength:"64" maxLength:"64"`
		ConfirmOverwrite          bool    `json:"confirmOverwrite"`
	}
}

type scriptCandidatesOutput struct {
	Body struct {
		Candidates []minecraft.ScriptCandidate `json:"candidates"`
	}
}

func registerInstanceRoutes(api huma.API, manager *minecraft.Manager, dependencies ProviderDependencies) {
	huma.Get(api, "/api/v1/instance", func(ctx context.Context, input *instanceInput) (*instanceOutput, error) {
		snapshot := manager.Instance()
		if input.InspectManifest {
			snapshot = manager.InstanceWithManifestInspection()
		}
		return &instanceOutput{Body: sanitizedInstance(snapshot)}, nil
	})
	huma.Get(api, "/api/v1/instance/configuration", func(ctx context.Context, input *struct{}) (*instanceConfigurationOutput, error) {
		configuration, err := manager.Configuration()
		if err != nil {
			return nil, huma.Error500InternalServerError("read instance configuration")
		}
		visible, err := publicConfiguration(configuration, dependencies.Services)
		if err != nil {
			return nil, huma.Error500InternalServerError("Provider configuration could not be projected safely.")
		}
		return &instanceConfigurationOutput{Body: configurationResponse(visible)}, nil
	})
	huma.Put(api, "/api/v1/instance/configuration", func(ctx context.Context, input *instanceConfigurationInput) (*instanceConfigurationOutput, error) {
		update, err := runtimeUpdate(ctx, manager, input.Body, dependencies)
		if err != nil {
			var status huma.StatusError
			if errors.As(err, &status) {
				return nil, status
			}
			return nil, instanceConfigurationAPIError(err, "save instance configuration")
		}
		configuration, err := manager.UpdateConfiguration(update)
		if err != nil {
			return nil, instanceConfigurationAPIError(err, "save instance configuration")
		}
		visible, err := publicConfiguration(configuration, dependencies.Services)
		if err != nil {
			return nil, huma.Error500InternalServerError("Provider configuration could not be projected safely.")
		}
		return &instanceConfigurationOutput{Body: configurationResponse(visible)}, nil
	})
	huma.Post(api, "/api/v1/onboarding/import", func(ctx context.Context, input *instanceImportInput) (*instanceImportOutput, error) {
		if (input.Body.Source == instanceconfig.BootstrapSourceUpload && strings.TrimSpace(input.Body.Content) == "") || (input.Body.Source == instanceconfig.BootstrapSourceRoot && input.Body.Content != "") {
			return nil, huma.Error400BadRequest("Provide uploaded content or select the root declaration, not both.")
		}
		preview, err := dependencies.Configuration.PreviewImport(instanceconfig.BootstrapRequest{Source: input.Body.Source, Content: input.Body.Content})
		if err != nil {
			if errors.Is(err, instanceconfig.ErrManifestNotFound) {
				return nil, huma.Error400BadRequest("No instance.toml exists in the root.")
			}
			return nil, instanceMutationAPIError(err, "read imported declaration")
		}
		return &instanceImportOutput{Body: preview}, nil
	})
	huma.Post(api, "/api/v1/instance/bootstrap", func(ctx context.Context, input *instanceBootstrapInput) (*instanceBootstrapOutput, error) {
		source := input.Body.Source
		if source == "" {
			source = instanceconfig.BootstrapSourceUpload
		}
		request := instanceconfig.BootstrapRequest{Source: source, Content: input.Body.Content, JavaRuntime: input.Body.JavaRuntime}
		if input.Body.ManifestRevision != nil && (source != instanceconfig.BootstrapSourceRoot || len(input.Body.Draft) == 0) {
			return nil, huma.Error400BadRequest("A manifest revision belongs only to a reviewed root import.")
		}
		if source == instanceconfig.BootstrapSourceGuided {
			if input.Body.Content != "" || input.Body.JavaRuntime != "" {
				return nil, huma.Error400BadRequest("Guided initialization accepts draft parameters only.")
			}
			if _, err := dependencies.Configuration.EnsureAdopted(); err == nil {
				return nil, instanceMutationAPIError(instanceconfig.ErrAlreadyInitialized, "bootstrap instance")
			} else if !errors.Is(err, instanceconfig.ErrNotFound) {
				return nil, instanceReadAPIError(err, "bootstrap instance")
			}
			var draft provider.OnboardingDraft
			if err := json.Unmarshal(input.Body.Draft, &draft); err != nil {
				return nil, huma.Error400BadRequest("The guided initialization draft is invalid.")
			}
			definition, err := guidedDefinition(ctx, draft, dependencies)
			if err != nil {
				return nil, err
			}
			request.Definition, request.JavaRuntime = &definition, draft.RuntimeID
		} else if source != instanceconfig.BootstrapSourceRoot && source != instanceconfig.BootstrapSourceUpload {
			return nil, huma.Error400BadRequest("source must be root, upload or guided")
		} else if len(input.Body.Draft) > 0 {
			if input.Body.Content != "" || input.Body.JavaRuntime != "" {
				return nil, huma.Error400BadRequest("Reviewed imports accept draft parameters only.")
			}
			if source == instanceconfig.BootstrapSourceRoot && input.Body.ManifestRevision == nil {
				return nil, huma.Error400BadRequest("Review the root declaration before creating the Instance.")
			}
			var draft provider.OnboardingDraft
			if err := json.Unmarshal(input.Body.Draft, &draft); err != nil {
				return nil, huma.Error400BadRequest("The imported draft is invalid.")
			}
			definition, err := declarationDefinition(draft, dependencies)
			if err != nil {
				return nil, err
			}
			request.Source, request.Content, request.Definition, request.JavaRuntime = instanceconfig.BootstrapSourceGuided, "", &definition, draft.RuntimeID
			if input.Body.ManifestRevision != nil {
				request.ManifestRevision = *input.Body.ManifestRevision
			}
		}
		if source == instanceconfig.BootstrapSourceUpload && len(input.Body.Draft) == 0 && strings.TrimSpace(input.Body.Content) == "" {
			return nil, huma.Error400BadRequest("content is required for an uploaded declaration")
		}
		result, err := manager.BootstrapInstance(request)
		if err != nil {
			return nil, instanceMutationAPIError(err, "bootstrap instance")
		}
		result.Configuration, err = publicConfiguration(result.Configuration, dependencies.Services)
		if err != nil {
			return nil, huma.Error500InternalServerError("Initialization was saved, but its public configuration could not be loaded. Refresh instance state.")
		}
		output := &instanceBootstrapOutput{}
		output.Body.Configuration = configurationResponse(result.Configuration)
		output.Body.Readiness = sanitizedInstance(minecraft.InstanceSnapshot{Readiness: result.Readiness}).Readiness
		return output, nil
	})
	huma.Put(api, "/api/v1/instance/draft", func(ctx context.Context, input *instanceDraftInput) (*instanceBootstrapOutput, error) {
		current, err := manager.Configuration()
		if err != nil {
			return nil, instanceReadAPIError(err, "read instance draft")
		}
		if !current.Exists || current.Definition == nil {
			return nil, huma.Error409Conflict("The instance is not initialized.")
		}
		if current.IdentityLocked {
			return nil, huma.Error409Conflict("Setup or execution has started. Instance identity is fixed.")
		}
		var draft provider.OnboardingDraft
		if err := json.Unmarshal(input.Body.Draft, &draft); err != nil {
			return nil, huma.Error400BadRequest("The instance draft is invalid.")
		}
		definition, err := guidedDefinition(ctx, draft, dependencies)
		if err != nil {
			return nil, err
		}
		local := minecraft.RuntimeConfiguration{}
		if definition.Process.Family == rootletinstance.FamilyJava {
			runtime := draft.RuntimeID
			if runtime == "" {
				runtime = "auto"
			}
			local.Java = &rootletinstance.JavaLocalState{Runtime: runtime}
		}
		updated, err := manager.UpdateConfiguration(minecraft.ConfigurationUpdate{ExpectedExists: true, Revision: &input.Body.Revision, Definition: definition, Local: local})
		if err != nil {
			return nil, instanceConfigurationAPIError(err, "save instance draft")
		}
		visible, err := publicConfiguration(updated, dependencies.Services)
		if err != nil {
			return nil, huma.Error500InternalServerError("The saved configuration could not be projected safely.")
		}
		output := &instanceBootstrapOutput{}
		output.Body.Configuration = configurationResponse(visible)
		output.Body.Readiness = sanitizedInstance(manager.Instance()).Readiness
		return output, nil
	})
	huma.Get(api, "/api/v1/instance/export", func(ctx context.Context, input *struct{}) (*instanceExportOutput, error) {
		preview, err := manager.PreviewInstanceExport()
		if err != nil {
			return nil, instanceReadAPIError(err, "preview instance export")
		}
		return exportResponse(preview), nil
	})
	huma.Post(api, "/api/v1/instance/export", func(ctx context.Context, input *instanceExportInput) (*instanceExportOutput, error) {
		destination, err := requestState(input.Body.ExpectedDestinationExists, input.Body.DestinationRevision, "destinationRevision")
		if err != nil {
			return nil, huma.Error400BadRequest("destinationRevision does not match expectedDestinationExists.")
		}
		preview, err := manager.OverwriteInstanceExport(instanceconfig.ExportOverwriteRequest{
			ExpectedLocal:       instanceconfig.State{Exists: true, Revision: input.Body.LocalRevision},
			ExpectedDestination: destination, ConfirmOverwrite: input.Body.ConfirmOverwrite,
		})
		if err != nil {
			return nil, instanceMutationAPIError(err, "overwrite instance export")
		}
		return exportResponse(preview), nil
	})
	huma.Get(api, "/api/v1/instance/script-candidates", func(ctx context.Context, input *struct{}) (*scriptCandidatesOutput, error) {
		candidates, err := manager.DiscoverScriptCandidates()
		if err != nil {
			return nil, huma.Error500InternalServerError("discover script candidates")
		}
		output := &scriptCandidatesOutput{}
		output.Body.Candidates = candidates
		return output, nil
	})

}

func configureLifecycleOpenAPI(document *huma.OpenAPI) {
	schemas := document.Components.Schemas.Map()
	setup := schemas["Setup"]
	setup.OneOf = []*huma.Schema{
		discriminatedObject("mode", rootletinstance.SetupManaged, "managed", schemaReference("ManagedSetup")),
		discriminatedObject("mode", rootletinstance.SetupHook, "hook", schemaReference("HookSetup")),
		discriminatedObject("mode", rootletinstance.SetupExternal, "external", schemaReference("ExternalSetup")),
	}
	setup.Type, setup.Properties, setup.Required = "", nil, nil
	setup.Discriminator = &huma.Discriminator{PropertyName: "mode"}

	localSetup := schemas["LocalSetup"]
	localSetup.OneOf = []*huma.Schema{
		discriminatedObject("mode", rootletinstance.SetupManaged, "managed", markerObjectSchema()),
		discriminatedObject("mode", rootletinstance.SetupHook, "hook", markerObjectSchema()),
		discriminatedObject("mode", rootletinstance.SetupExternal, "external", markerObjectSchema()),
	}
	localSetup.Type, localSetup.Properties, localSetup.Required = "", nil, nil
	localSetup.Discriminator = &huma.Discriminator{PropertyName: "mode"}

	process := schemas["Process"]
	process.OneOf = []*huma.Schema{
		discriminatedProcess(rootletinstance.FamilyJava, "java", schemaReference("JavaProcess")),
		discriminatedProcess(rootletinstance.FamilyScript, "script", schemaReference("ScriptProcess")),
		discriminatedProcess(rootletinstance.FamilyExec, "exec", schemaReference("ExecProcess")),
	}
	process.Type, process.Properties, process.Required = "", nil, nil
	process.Discriminator = &huma.Discriminator{PropertyName: "family"}

	stop := schemas["StopPolicy"]
	stopProperties := stop.Properties
	stopRequired := []string{"method", "command", "timeoutSeconds"}
	stdinStop := discriminatedObjectWithProperties("method", "stdin", stopProperties, stopRequired)
	stdinStop.Properties["command"] = nonNullableSchema(stopProperties["command"])
	stdinStop.Properties["timeoutSeconds"] = nonNullableSchema(stopProperties["timeoutSeconds"])
	terminateStop := discriminatedObjectWithProperties("method", "terminate", stopProperties, stopRequired)
	terminateStop.Properties["command"] = nullSchema()
	terminateStop.Properties["timeoutSeconds"] = nonNullableSchema(stopProperties["timeoutSeconds"])
	killStop := discriminatedObjectWithProperties("method", "kill", stopProperties, stopRequired)
	killStop.Properties["command"] = nullSchema()
	killStop.Properties["timeoutSeconds"] = nullSchema()
	stop.OneOf = []*huma.Schema{stdinStop, terminateStop, killStop}
	stop.Type, stop.Properties, stop.Required = "", nil, nil
	stop.Discriminator = &huma.Discriminator{PropertyName: "method"}

	javaProcess := schemas["JavaProcess"]
	javaProperties := javaProcess.Properties
	commonJavaRequired := []string{"minimumVersion", "initialHeap", "maximumHeap", "jvmArgs", "args"}
	explicitJavaRequired := append([]string{"mode", "jar", "unixArgsFile", "windowsArgsFile"}, commonJavaRequired...)
	managedJava := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: selectedSchemaProperties(javaProperties, commonJavaRequired...), Required: commonJavaRequired}
	jarJava := discriminatedObjectWithProperties("mode", rootletinstance.JavaModeJar, javaProperties, explicitJavaRequired)
	jarJava.Properties["jar"] = nonNullableSchema(javaProperties["jar"])
	jarJava.Properties["unixArgsFile"] = nullSchema()
	jarJava.Properties["windowsArgsFile"] = nullSchema()
	argfileJava := discriminatedObjectWithProperties("mode", rootletinstance.JavaModeArgfile, javaProperties, explicitJavaRequired)
	argfileJava.Properties["jar"] = nullSchema()
	argfileJava.AnyOf = []*huma.Schema{
		{Type: huma.TypeObject, AdditionalProperties: true, Properties: map[string]*huma.Schema{"unixArgsFile": nonNullableSchema(javaProperties["unixArgsFile"])}, Required: []string{"unixArgsFile"}},
		{Type: huma.TypeObject, AdditionalProperties: true, Properties: map[string]*huma.Schema{"windowsArgsFile": nonNullableSchema(javaProperties["windowsArgsFile"])}, Required: []string{"windowsArgsFile"}},
	}
	javaProcess.OneOf = []*huma.Schema{managedJava, jarJava, argfileJava}
	javaProcess.Type, javaProcess.Properties, javaProcess.Required = "", nil, nil
	for _, schema := range []*huma.Schema{setup, localSetup, process, stop, javaProcess} {
		schema.PrecomputeMessages()
	}
	// Provider-owned JSON is an object, not a core game schema. Draft common
	// objects are intentionally partial; describe validates completeness itself.
	opaqueObject := func() *huma.Schema {
		return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}
	}
	schemas["Definition"].Properties["config"] = opaqueObject()
	partialObject := func() *huma.Schema {
		schema := opaqueObject()
		schema.Nullable = true
		return schema
	}
	draft := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: map[string]*huma.Schema{
		"kind":  {Type: huma.TypeString},
		"name":  {Type: huma.TypeString, Nullable: true},
		"setup": partialObject(), "process": partialObject(),
		"runtimeId": {Type: huma.TypeString}, "config": partialObject(),
	}, Required: []string{"kind"}}
	draft.PrecomputeMessages()
	document.Paths["/api/v1/onboarding/describe"].Post.RequestBody.Content["application/json"].Schema = draft
	bootstrapSchema := document.Paths["/api/v1/instance/bootstrap"].Post.RequestBody.Content["application/json"].Schema
	if bootstrapSchema.Ref != "" {
		bootstrapSchema = schemas[strings.TrimPrefix(bootstrapSchema.Ref, "#/components/schemas/")]
	}
	bootstrapSchema.Properties["draft"] = draft
	updateSchema := document.Paths["/api/v1/instance/draft"].Put.RequestBody.Content["application/json"].Schema
	if updateSchema.Ref != "" {
		updateSchema = schemas[strings.TrimPrefix(updateSchema.Ref, "#/components/schemas/")]
	}
	updateSchema.Properties["draft"] = draft
}

func schemaReference(name string) *huma.Schema {
	return &huma.Schema{Ref: "#/components/schemas/" + name}
}

func discriminatedObject(discriminator, value, field string, fieldSchema *huma.Schema) *huma.Schema {
	return &huma.Schema{
		Type: huma.TypeObject, AdditionalProperties: false,
		Properties: map[string]*huma.Schema{
			discriminator: {Type: huma.TypeString, Const: value},
			field:         fieldSchema,
		},
		Required: []string{discriminator, field},
	}
}

func discriminatedProcess(family, field string, fieldSchema *huma.Schema) *huma.Schema {
	return &huma.Schema{
		Type: huma.TypeObject, AdditionalProperties: false,
		Properties: map[string]*huma.Schema{
			"family": {Type: huma.TypeString, Const: family},
			field:    fieldSchema,
			"stop":   schemaReference("StopPolicy"),
		},
		Required: []string{"family", field, "stop"},
	}
}

func nonNullableSchema(schema *huma.Schema) *huma.Schema {
	copy := *schema
	copy.Nullable = false
	return &copy
}

func nullSchema() *huma.Schema {
	return &huma.Schema{Type: "null"}
}

func markerObjectSchema() *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false}
}

func discriminatedObjectWithProperties(discriminator, value string, source map[string]*huma.Schema, required []string) *huma.Schema {
	properties := make(map[string]*huma.Schema, len(source))
	for name, schema := range source {
		properties[name] = schema
	}
	properties[discriminator] = &huma.Schema{Type: huma.TypeString, Const: value}
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: properties, Required: required}
}

func selectedSchemaProperties(source map[string]*huma.Schema, names ...string) map[string]*huma.Schema {
	properties := make(map[string]*huma.Schema, len(names))
	for _, name := range names {
		properties[name] = source[name]
	}
	return properties
}

func sanitizedInstance(snapshot minecraft.InstanceSnapshot) minecraft.InstanceSnapshot {
	privateRoot := snapshot.Root
	snapshot.Root = ""
	snapshot.Deployment.Artifact = nil
	snapshot.Deployment.PreparationError = sanitizedPublicText(snapshot.Deployment.PreparationError, privateRoot)
	snapshot.Configuration.Path = instanceconfig.FileName
	snapshot.Launch.Java = ""
	snapshot.Launch.Target = ""
	snapshot.Launch.ResolvedCommand = []string{}
	for index := range snapshot.Launch.JVMArgs {
		snapshot.Launch.JVMArgs[index] = sanitizedPublicArgument(snapshot.Launch.JVMArgs[index], privateRoot)
	}
	for index := range snapshot.Launch.ServerArgs {
		snapshot.Launch.ServerArgs[index] = sanitizedPublicArgument(snapshot.Launch.ServerArgs[index], privateRoot)
	}
	if snapshot.Launch.Error != "" {
		snapshot.Launch.Error = "Launch is not ready. Review configuration and deployment state."
	}
	for index := range snapshot.Launch.Warnings {
		snapshot.Launch.Warnings[index] = sanitizedPublicText(snapshot.Launch.Warnings[index], privateRoot)
	}
	for index := range snapshot.Readiness {
		check := &snapshot.Readiness[index]
		switch check.ID {
		case "launch":
			if check.State == "ready" {
				check.Detail = "Launch command is ready."
			} else if check.State == "pending" {
				check.Detail = "The managed launch command will be generated during preparation."
			} else {
				check.Detail = "Launch command is not ready. Review configuration and deployment state."
			}
		case "configuration":
			if check.State == "blocked" {
				check.Detail = "Instance configuration is invalid. Review the diagnostics."
			} else {
				check.Detail = sanitizedPublicText(check.Detail, privateRoot)
			}
		case "setup":
			if check.State == "ready" && snapshot.Deployment.Mode == rootletinstance.SetupManaged {
				check.Detail = "Managed setup is complete. The provider artifact is locked and verified."
			} else {
				check.Detail = sanitizedPublicText(check.Detail, privateRoot)
			}
		default:
			check.Detail = sanitizedPublicText(check.Detail, privateRoot)
		}
	}
	for index := range snapshot.Configuration.Diagnostics {
		diagnostic := &snapshot.Configuration.Diagnostics[index]
		diagnostic.Path = sanitizedDiagnosticPath(diagnostic.Path)
		diagnostic.Message = sanitizedPublicText(diagnostic.Message, privateRoot)
	}
	for index := range snapshot.Initialization.ManifestDiagnostics {
		diagnostic := &snapshot.Initialization.ManifestDiagnostics[index]
		diagnostic.Path = sanitizedDiagnosticPath(diagnostic.Path)
		diagnostic.Message = sanitizedPublicText(diagnostic.Message, privateRoot)
	}
	return snapshot
}

func sanitizedConfiguration(snapshot minecraft.ConfigurationSnapshot) minecraft.ConfigurationSnapshot {
	privatePath := snapshot.ConfigurationPath
	snapshot.ConfigurationPath = instanceconfig.FileName
	for index := range snapshot.Diagnostics {
		diagnostic := &snapshot.Diagnostics[index]
		diagnostic.Path = sanitizedDiagnosticPath(diagnostic.Path)
		diagnostic.Message = sanitizedPublicText(diagnostic.Message, privatePath)
	}
	if snapshot.Local == nil {
		return snapshot
	}
	local := *snapshot.Local
	local.ProviderState = nil
	local.Setup = rootletinstance.LocalSetup{Mode: local.Setup.Mode}
	switch local.Setup.Mode {
	case rootletinstance.SetupManaged:
		local.Setup.Managed = &rootletinstance.ManagedLocalState{}
	case rootletinstance.SetupHook:
		local.Setup.Hook = &rootletinstance.HookLocalState{}
	case rootletinstance.SetupExternal:
		local.Setup.External = &rootletinstance.ExternalLocalState{}
	}
	snapshot.Local = &local
	return snapshot
}

var (
	publicURLPattern          = regexp.MustCompile(`https?://[^\s"']+`)
	publicUnixPathPattern     = regexp.MustCompile(`(?:/[A-Za-z0-9._-]+){2,}`)
	publicWindowsPathPattern  = regexp.MustCompile(`[A-Za-z]:[\\/](?:[^\s"']+[\\/])*[^\s"']*`)
	publicCachePattern        = regexp.MustCompile(`\.rootlet[/\\]cache[/\\][^\s"']+`)
	publicUnixArgumentPath    = regexp.MustCompile(`(?:^|[=:@])/`)
	publicWindowsArgumentPath = regexp.MustCompile(`(?i)(?:^|[=:@])[a-z]:[\\/]`)
	publicSensitiveArgument   = regexp.MustCompile(`(?i)(?:password|passwd|secret|token|api[_-]?key|credential)\s*[:=]`)
)

func sanitizedPublicText(value string, privateValues ...string) string {
	for _, privateValue := range privateValues {
		if privateValue != "" {
			value = strings.ReplaceAll(value, privateValue, "[private path]")
		}
	}
	value = publicURLPattern.ReplaceAllString(value, "[provider URL]")
	value = publicCachePattern.ReplaceAllString(value, "[verified artifact]")
	value = publicWindowsPathPattern.ReplaceAllString(value, "[private path]")
	return publicUnixPathPattern.ReplaceAllString(value, "[private path]")
}

func sanitizedPublicArgument(value string, privateValues ...string) string {
	for _, privateValue := range privateValues {
		if privateValue != "" && strings.Contains(value, privateValue) {
			return "[private argument]"
		}
	}
	if publicURLPattern.MatchString(value) || publicCachePattern.MatchString(value) || publicUnixArgumentPath.MatchString(value) || publicWindowsArgumentPath.MatchString(value) || publicSensitiveArgument.MatchString(value) {
		return "[private argument]"
	}
	return sanitizedPublicText(value)
}

func sanitizedDiagnosticPath(value string) string {
	if publicUnixPathPattern.MatchString(value) || publicWindowsPathPattern.MatchString(value) || publicCachePattern.MatchString(value) {
		return ""
	}
	return value
}

func requestState(exists bool, revision *string, field string) (instanceconfig.State, error) {
	if !exists {
		if revision != nil {
			return instanceconfig.State{}, fmt.Errorf("%s must be null when the file was absent", field)
		}
		return instanceconfig.State{}, nil
	}
	if revision == nil || len(*revision) != 64 {
		return instanceconfig.State{}, fmt.Errorf("%s must be the current 64-character revision when the file exists", field)
	}
	return instanceconfig.State{Exists: true, Revision: *revision}, nil
}

func instanceConfigurationAPIError(err error, action string) error {
	var problem *rootletinstance.Problem
	if errors.As(err, &problem) {
		return problemAPIError(err, action)
	}
	if errors.Is(err, minecraft.ErrInstanceConfigurationLocked) {
		return huma.Error409Conflict("Instance configuration cannot be changed while an instance operation is active.")
	}
	if errors.Is(err, instanceconfig.ErrConflict) {
		return huma.Error409Conflict("Instance configuration changed. Refresh it and retry the update.")
	}
	if errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		return huma.Error409Conflict("Instance identity is fixed after setup or execution starts.")
	}
	var invalid *instanceconfig.InvalidDocumentError
	if errors.As(err, &invalid) {
		if invalid.Revision != "" {
			return huma.Error409Conflict("Stored instance configuration is invalid. Repair it before editing.")
		}
		return huma.Error400BadRequest("Instance configuration is invalid.")
	}
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration uses an unsupported format version.")
	}
	var pathErr *instanceconfig.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error400BadRequest("Instance configuration request is invalid.")
}

func instanceReadAPIError(err error, action string) error {
	if errors.Is(err, instanceconfig.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return huma.Error409Conflict("Instance configuration is not initialized.")
	}
	var invalid *instanceconfig.InvalidDocumentError
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration is invalid or unsupported.")
	}
	var pathErr *instanceconfig.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error500InternalServerError(action)
}

func instanceMutationAPIError(err error, action string) error {
	if errors.Is(err, minecraft.ErrInstanceConfigurationLocked) {
		return huma.Error409Conflict("Instance configuration cannot be changed while an instance operation is active.")
	}
	if errors.Is(err, instanceconfig.ErrConflict) || errors.Is(err, instanceconfig.ErrDestinationConflict) {
		return huma.Error409Conflict("Instance state changed. Refresh it and retry the operation.")
	}
	if errors.Is(err, instanceconfig.ErrAlreadyInitialized) {
		return huma.Error409Conflict("The instance is already initialized.")
	}
	if errors.Is(err, rootletinstance.ErrIdentityImmutable) {
		return huma.Error409Conflict("Instance identity is fixed after setup or execution starts.")
	}
	if errors.Is(err, instanceconfig.ErrInvalidManifest) || errors.Is(err, instanceconfig.ErrExportConfirmation) {
		return huma.Error400BadRequest("The instance operation request is invalid or missing confirmation.")
	}
	var invalid *instanceconfig.InvalidDocumentError
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict("Stored instance configuration is invalid or unsupported.")
	}
	var pathErr *instanceconfig.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error500InternalServerError(action)
}

func exportResponse(preview instanceconfig.ExportPreview) *instanceExportOutput {
	body := instanceExportPreview{Content: preview.Content, LocalRevision: preview.LocalState.Revision, DestinationExists: preview.DestinationState.Exists}
	if preview.DestinationState.Exists {
		revision := preview.DestinationState.Revision
		body.DestinationRevision = &revision
	}
	return &instanceExportOutput{Body: body}
}
