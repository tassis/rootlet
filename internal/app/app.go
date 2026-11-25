package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	runtimejava "github.com/tassis/rootlet/internal/java"
	"github.com/tassis/rootlet/internal/minecraft"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	webassets "github.com/tassis/rootlet/web"
)

func init() {
	defaultNewError := huma.NewError
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		if status == http.StatusUnprocessableEntity {
			status = http.StatusBadRequest
		}
		return defaultNewError(status, message, errs...)
	}
}

type instanceOutput struct {
	Body minecraft.InstanceSnapshot
}

type instanceInput struct {
	InspectManifest bool `query:"inspectManifest"`
}

type runtimeOutput struct {
	Body minecraft.RuntimeSnapshot
}

type logsInput struct {
	After uint64 `query:"after"`
}

type logsOutput struct {
	Body minecraft.LogBatch
}

type actionOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

type commandInput struct {
	Body struct {
		Command string `json:"command" minLength:"1" maxLength:"512"`
	}
}

type serverSettingsOutput struct {
	Body minecraft.ServerSettings
}

type serverSettingsInput struct {
	Body struct {
		Properties map[string]string `json:"properties,omitempty"`
		Raw        *string           `json:"raw,omitempty"`
		Revision   string            `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type instanceConfigurationOutput struct {
	Body minecraft.ConfigurationSnapshot
}

type instanceConfigurationInput struct {
	Body minecraft.ConfigurationUpdate
}

type instanceBootstrapInput struct {
	Body struct {
		Source      instanceconfig.BootstrapSource `json:"source,omitempty" enum:"root,upload"`
		Content     string                         `json:"content,omitempty"`
		JavaRuntime string                         `json:"javaRuntime,omitempty"`
	}
}

type instanceBootstrapOutput struct {
	Body minecraft.BootstrapConfirmation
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

type applicationSettingsOutput struct {
	Body rootsettings.Document
}

type applicationSettingsInput struct {
	Body struct {
		Java struct {
			ManagedDirectory string `json:"managedDirectory"`
		} `json:"java"`
		Revision string `json:"revision" minLength:"64" maxLength:"64"`
	}
}

type javaRuntimeService interface {
	Inventory(context.Context) (runtimejava.Inventory, error)
	LocalInventory(context.Context) (runtimejava.Inventory, error)
	Available(context.Context) (runtimejava.Catalog, error)
	Install(context.Context, int) (runtimejava.Descriptor, error)
}

type javaInventoryOutput struct {
	Body javaInventory
}

type javaCatalogOutput struct {
	Body runtimejava.Catalog
}

type javaInstallInput struct {
	Body struct {
		Major int `json:"major"`
	}
}

type javaInstallOutput struct {
	Body javaRuntimeDescriptor
}

type javaInventory struct {
	Runtimes []javaRuntimeDescriptor `json:"runtimes"`
}

type javaRuntimeDescriptor struct {
	ID                string               `json:"id"`
	DisplayName       string               `json:"displayName"`
	Vendor            string               `json:"vendor,omitempty"`
	Version           string               `json:"version,omitempty"`
	Major             int                  `json:"major,omitempty"`
	Source            string               `json:"source"`
	Valid             bool                 `json:"valid"`
	UnavailableReason string               `json:"unavailableReason,omitempty" enum:"probe-failed,unavailable"`
	Architecture      string               `json:"architecture,omitempty"`
	InstalledRelease  *runtimejava.Release `json:"installedRelease,omitempty"`
	AvailableRelease  *runtimejava.Release `json:"availableRelease,omitempty"`
}

type minecraftVersionCatalogOutput struct {
	Body minecraft.MinecraftVersionCatalog
}

type healthOutput struct {
	Body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
}

func New(manager *minecraft.Manager, version string) (http.Handler, error) {
	settingsStore, err := rootsettings.New(manager.Root())
	if err != nil {
		return nil, fmt.Errorf("initialize Rootlet settings: %w", err)
	}
	userAgent := "Rootlet/" + strings.TrimSpace(version)
	if strings.TrimSpace(version) == "" {
		userAgent = "Rootlet/dev"
	}
	catalog := runtimejava.NewAdoptiumClient(nil, userAgent)
	installer := &runtimejava.Installer{Catalog: catalog, UserAgent: userAgent}
	javaService := runtimejava.NewService(func() (string, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return "", err
		}
		return settings.Java.EffectiveManagedDirectory, nil
	}, runtimejava.NewDiscoverer(), catalog, installer)
	return newHandler(manager, version, settingsStore, javaService)
}

func newHandler(manager *minecraft.Manager, version string, settingsStore *rootsettings.Store, javaService javaRuntimeService) (http.Handler, error) {
	manager.SetJavaRuntimeInventory(javaService)
	router := chi.NewRouter()
	router.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer, requestSafety)

	config := huma.DefaultConfig("Rootlet API", version)
	api := humachi.New(router, config)

	huma.Get(api, "/api/v1/health", func(ctx context.Context, input *struct{}) (*healthOutput, error) {
		output := &healthOutput{}
		output.Body.Status = "ok"
		output.Body.Version = version
		return output, nil
	})

	huma.Get(api, "/api/v1/instance", func(ctx context.Context, input *instanceInput) (*instanceOutput, error) {
		snapshot := manager.Instance()
		if input.InspectManifest {
			snapshot = manager.InstanceWithManifestInspection()
		}
		return &instanceOutput{Body: sanitizedInstance(snapshot)}, nil
	})
	huma.Get(api, "/api/v1/settings", func(ctx context.Context, input *struct{}) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return nil, huma.Error500InternalServerError("Rootlet settings could not be read.")
		}
		return &applicationSettingsOutput{Body: settings}, nil
	})
	huma.Put(api, "/api/v1/settings", func(ctx context.Context, input *applicationSettingsInput) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Update(input.Body.Java.ManagedDirectory, input.Body.Revision)
		if err == nil {
			return &applicationSettingsOutput{Body: settings}, nil
		}
		return nil, settingsAPIError(err)
	})
	huma.Get(api, "/api/v1/java/inventory", func(ctx context.Context, input *struct{}) (*javaInventoryOutput, error) {
		inventory, err := javaService.Inventory(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read Java runtime inventory")
		}
		return &javaInventoryOutput{Body: publicJavaInventory(inventory)}, nil
	})
	huma.Get(api, "/api/v1/java/catalog", func(ctx context.Context, input *struct{}) (*javaCatalogOutput, error) {
		catalog, err := javaService.Available(ctx)
		if err != nil {
			return nil, javaAPIError(err, "load Java runtime catalog")
		}
		return &javaCatalogOutput{Body: catalog}, nil
	})
	huma.Get(api, "/api/v1/minecraft/versions", func(ctx context.Context, input *struct{}) (*minecraftVersionCatalogOutput, error) {
		catalog, err := manager.MinecraftVersions(ctx)
		if err != nil {
			return nil, minecraftVersionCatalogAPIError(err)
		}
		return &minecraftVersionCatalogOutput{Body: catalog}, nil
	})
	huma.Post(api, "/api/v1/java/install", func(ctx context.Context, input *javaInstallInput) (*javaInstallOutput, error) {
		runtime, err := javaService.Install(ctx, input.Body.Major)
		if err != nil {
			return nil, javaAPIError(err, "install Java runtime")
		}
		return &javaInstallOutput{Body: publicJavaRuntime(runtime)}, nil
	})
	huma.Get(api, "/api/v1/instance/configuration", func(ctx context.Context, input *struct{}) (*instanceConfigurationOutput, error) {
		configuration, err := manager.Configuration()
		if err != nil {
			return nil, huma.Error500InternalServerError("read instance configuration")
		}
		return &instanceConfigurationOutput{Body: sanitizedConfiguration(configuration)}, nil
	})
	huma.Put(api, "/api/v1/instance/configuration", func(ctx context.Context, input *instanceConfigurationInput) (*instanceConfigurationOutput, error) {
		configuration, err := manager.UpdateConfiguration(input.Body)
		if err != nil {
			return nil, instanceConfigurationAPIError(err, "save instance configuration")
		}
		return &instanceConfigurationOutput{Body: sanitizedConfiguration(configuration)}, nil
	})
	huma.Post(api, "/api/v1/instance/bootstrap", func(ctx context.Context, input *instanceBootstrapInput) (*instanceBootstrapOutput, error) {
		source := input.Body.Source
		if source == "" {
			source = instanceconfig.BootstrapSourceUpload
		}
		if source != instanceconfig.BootstrapSourceRoot && source != instanceconfig.BootstrapSourceUpload {
			return nil, huma.Error400BadRequest("source must be root or upload")
		}
		if source == instanceconfig.BootstrapSourceUpload && strings.TrimSpace(input.Body.Content) == "" {
			return nil, huma.Error400BadRequest("content is required for an uploaded declaration")
		}
		result, err := manager.BootstrapInstance(instanceconfig.BootstrapRequest{Source: source, Content: input.Body.Content, JavaRuntime: input.Body.JavaRuntime})
		if err != nil {
			return nil, instanceMutationAPIError(err, "bootstrap instance")
		}
		result.Configuration = sanitizedConfiguration(result.Configuration)
		return &instanceBootstrapOutput{Body: result}, nil
	})
	huma.Get(api, "/api/v1/instance/export", func(ctx context.Context, input *struct{}) (*instanceExportOutput, error) {
		preview, err := manager.PreviewInstanceExport()
		if err != nil {
			return nil, instanceReadAPIError(err, "preview instance export")
		}
		body := instanceExportPreview{Content: preview.Content, LocalRevision: preview.LocalState.Revision, DestinationExists: preview.DestinationState.Exists}
		if preview.DestinationState.Exists {
			revision := preview.DestinationState.Revision
			body.DestinationRevision = &revision
		}
		return &instanceExportOutput{Body: body}, nil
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
		body := instanceExportPreview{Content: preview.Content, LocalRevision: preview.LocalState.Revision, DestinationExists: preview.DestinationState.Exists}
		if preview.DestinationState.Exists {
			revision := preview.DestinationState.Revision
			body.DestinationRevision = &revision
		}
		return &instanceExportOutput{Body: body}, nil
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

	huma.Get(api, "/api/v1/instance/runtime", func(ctx context.Context, input *struct{}) (*runtimeOutput, error) {
		manager.Refresh(ctx)
		return &runtimeOutput{Body: manager.Runtime()}, nil
	})

	huma.Get(api, "/api/v1/instance/logs", func(ctx context.Context, input *logsInput) (*logsOutput, error) {
		return &logsOutput{Body: manager.Logs(input.After)}, nil
	})

	huma.Get(api, "/api/v1/configuration", func(ctx context.Context, input *struct{}) (*serverSettingsOutput, error) {
		settings, err := manager.ServerSettings()
		if err != nil {
			return nil, serverSettingsAPIError(err, "read")
		}
		return &serverSettingsOutput{Body: settings}, nil
	})

	huma.Put(api, "/api/v1/configuration", func(ctx context.Context, input *serverSettingsInput) (*serverSettingsOutput, error) {
		if input.Body.Raw != nil && input.Body.Properties != nil {
			return nil, huma.Error400BadRequest("send either raw or properties, not both")
		}
		var settings minecraft.ServerSettings
		var err error
		if input.Body.Raw != nil {
			settings, err = manager.ReplaceServerProperties(*input.Body.Raw, input.Body.Revision)
		} else {
			settings, err = manager.UpdateServerSettings(input.Body.Properties, input.Body.Revision)
		}
		if err == nil {
			return &serverSettingsOutput{Body: settings}, nil
		}
		return nil, serverSettingsAPIError(err, "save")
	})
	huma.Post(api, "/api/v1/setup/eula", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.AcceptEULA(); err != nil {
			return nil, huma.Error500InternalServerError("The Minecraft EULA acceptance could not be saved.")
		}
		return message("Minecraft EULA accepted"), nil
	})

	huma.Post(api, "/api/v1/instance/start", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		manager.Refresh(ctx)
		if err := manager.StartContext(ctx); err != nil {
			return nil, startAPIError(err, manager.Instance().Deployment.PreparationError)
		}
		return message("server start requested"), nil
	})

	huma.Post(api, "/api/v1/instance/prepare", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		manager.Refresh(ctx)
		if err := manager.PrepareContext(ctx); err != nil {
			return nil, prepareAPIError(err, manager.Instance().Deployment.PreparationError)
		}
		return message("instance prepared"), nil
	})

	huma.Post(api, "/api/v1/instance/stop", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.Stop(ctx); err != nil {
			return nil, stopAPIError(err)
		}
		return message("server stop requested"), nil
	})

	huma.Post(api, "/api/v1/instance/command", func(ctx context.Context, input *commandInput) (*actionOutput, error) {
		if err := manager.SendCommand(ctx, input.Body.Command); err != nil {
			return nil, commandAPIError(err)
		}
		return message("command sent"), nil
	})
	configureLifecycleOpenAPI(api.OpenAPI())

	dist, err := webassets.Dist()
	if err != nil {
		return nil, fmt.Errorf("open embedded frontend: %w", err)
	}
	router.Handle("/*", spaHandler(dist))
	return router, nil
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

func publicJavaInventory(inventory runtimejava.Inventory) javaInventory {
	public := javaInventory{Runtimes: make([]javaRuntimeDescriptor, 0, len(inventory.Runtimes))}
	for _, runtime := range inventory.Runtimes {
		public.Runtimes = append(public.Runtimes, publicJavaRuntime(runtime))
	}
	return public
}

func publicJavaRuntime(runtime runtimejava.Descriptor) javaRuntimeDescriptor {
	public := javaRuntimeDescriptor{
		ID: runtime.ID, DisplayName: runtime.DisplayName, Vendor: runtime.Vendor, Version: runtime.Version,
		Major: runtime.Major, Source: runtime.Source, Valid: runtime.Valid, Architecture: runtime.Architecture,
		InstalledRelease: runtime.InstalledRelease, AvailableRelease: runtime.AvailableRelease,
	}
	if !runtime.Valid {
		public.UnavailableReason = "unavailable"
		if strings.TrimSpace(runtime.Error) != "" {
			public.UnavailableReason = "probe-failed"
		}
	}
	return public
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

func startAPIError(err error, preparationError string) error {
	if errors.Is(err, minecraft.ErrEULANotAccepted) {
		return huma.Error409Conflict("Accept the Minecraft EULA before starting the server.")
	}
	return lifecycleAPIError(err, preparationError, "The server could not be started.")
}

func prepareAPIError(err error, preparationError string) error {
	return lifecycleAPIError(err, preparationError, "The instance could not be prepared.")
}

func lifecycleAPIError(err error, preparationError, internalMessage string) error {
	var javaExternal *runtimejava.ExternalError
	var javaIntegrity *runtimejava.IntegrityError
	if errors.Is(err, managedprovider.ErrExternal) || errors.Is(err, managedprovider.ErrPolicy) || errors.Is(err, managedprovider.ErrIntegrity) || errors.As(err, &javaExternal) || errors.As(err, &javaIntegrity) {
		detail := "A required provider resource was unavailable or failed trust verification."
		if preparationError != "" {
			detail = sanitizedPublicText(preparationError)
		}
		return huma.Error502BadGateway(detail)
	}
	var javaValidation *runtimejava.ValidationError
	var invalidDocument *instanceconfig.InvalidDocumentError
	var unsupportedVersion *instanceconfig.UnsupportedVersionError
	if errors.Is(err, minecraft.ErrOperationInProgress) || errors.Is(err, minecraft.ErrUnsupportedCapability) || errors.Is(err, minecraft.ErrSetupIncomplete) ||
		errors.Is(err, instanceconfig.ErrNotFound) || errors.Is(err, instanceconfig.ErrConflict) || errors.Is(err, instanceconfig.ErrResetRequired) ||
		errors.Is(err, managedprovider.ErrConflict) || errors.Is(err, runtimejava.ErrInstallLocked) || errors.Is(err, runtimejava.ErrManagedSlotConflict) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &javaValidation) || errors.As(err, &invalidDocument) || errors.As(err, &unsupportedVersion) {
		detail := "The instance lifecycle request conflicts with its current state or capabilities."
		if preparationError != "" {
			detail = sanitizedPublicText(preparationError)
		}
		return huma.Error409Conflict(detail)
	}
	return huma.Error500InternalServerError(internalMessage + " Review Rootlet logs for details.")
}

func settingsAPIError(err error) error {
	if errors.Is(err, rootsettings.ErrConflict) {
		return huma.Error409Conflict("Rootlet settings changed. Refresh them and retry the update.")
	}
	var validationErr *rootsettings.ValidationError
	if errors.As(err, &validationErr) {
		return huma.Error400BadRequest("Rootlet settings request is invalid.")
	}
	return huma.Error500InternalServerError("Rootlet settings could not be saved.")
}

func serverSettingsAPIError(err error, action string) error {
	if errors.Is(err, minecraft.ErrServerPropertiesNotFound) {
		return huma.Error409Conflict("Server settings are unavailable until server.properties exists.")
	}
	if errors.Is(err, minecraft.ErrServerSettingsConflict) {
		return huma.Error409Conflict("Server settings changed. Refresh them and retry the update.")
	}
	var validationErr *minecraft.ServerSettingsValidationError
	if errors.As(err, &validationErr) {
		return huma.Error400BadRequest("Server settings request is invalid.")
	}
	if action == "read" {
		return huma.Error500InternalServerError("Server settings could not be read.")
	}
	return huma.Error500InternalServerError("Server settings could not be saved.")
}

func stopAPIError(err error) error {
	if errors.Is(err, minecraft.ErrOperationInProgress) {
		return huma.Error409Conflict("Another instance operation is already in progress.")
	}
	return huma.Error409Conflict("The server could not be stopped. Review its runtime state and Rootlet logs.")
}

func commandAPIError(error) error {
	return huma.Error409Conflict("The command could not be sent. Review the server runtime state and Rootlet logs.")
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
	if errors.Is(err, minecraft.ErrInstanceConfigurationLocked) {
		return huma.Error409Conflict("Instance configuration cannot be changed while an instance operation is active.")
	}
	if errors.Is(err, instanceconfig.ErrConflict) {
		return huma.Error409Conflict("Instance configuration changed. Refresh it and retry the update.")
	}
	if errors.Is(err, instanceconfig.ErrResetRequired) {
		return huma.Error409Conflict("Instance configuration requires an explicit reset before it can be changed.")
	}
	var invalid *instanceconfig.InvalidDocumentError
	if errors.As(err, &invalid) {
		if invalid.Revision != "" {
			return huma.Error409Conflict("Stored instance configuration is invalid. Repair or reset it before editing.")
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
	if errors.Is(err, instanceconfig.ErrResetRequired) {
		return huma.Error409Conflict("The existing instance configuration must be reset before this operation.")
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

func javaAPIError(err error, action string) error {
	var validationErr *runtimejava.ValidationError
	if errors.As(err, &validationErr) {
		return huma.Error400BadRequest("Java runtime request is invalid.")
	}
	if errors.Is(err, runtimejava.ErrInstallLocked) {
		return huma.Error409Conflict("another Java runtime installation is already in progress")
	}
	if errors.Is(err, runtimejava.ErrManagedSlotConflict) {
		return huma.Error409Conflict("the managed Java slot cannot be updated safely")
	}
	var externalErr *runtimejava.ExternalError
	var integrityErr *runtimejava.IntegrityError
	if errors.As(err, &externalErr) || errors.As(err, &integrityErr) {
		return huma.NewError(http.StatusBadGateway, action+" failed because the runtime provider returned an invalid or unavailable response")
	}
	return huma.Error500InternalServerError(action)
}

func minecraftVersionCatalogAPIError(err error) error {
	if errors.Is(err, managedprovider.ErrExternal) || errors.Is(err, managedprovider.ErrPolicy) || errors.Is(err, managedprovider.ErrIntegrity) {
		return huma.NewError(http.StatusBadGateway, "load Minecraft version catalog failed because Mojang returned an invalid or unavailable response")
	}
	return huma.Error500InternalServerError("load Minecraft version catalog")
}

func requestSafety(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				originURL, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(originURL.Host, r.Host) {
					http.Error(w, "cross-origin requests are not allowed", http.StatusForbidden)
					return
				}
			}
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
		}
		next.ServeHTTP(w, r)
	})
}

func message(text string) *actionOutput {
	output := &actionOutput{}
	output.Body.Message = text
	return output
}

func spaHandler(files fs.FS) http.Handler {
	server := http.FileServer(http.FS(files))
	index, indexErr := fs.ReadFile(files, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}

		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "." && name != "" {
			if info, err := fs.Stat(files, name); err == nil && !info.IsDir() {
				server.ServeHTTP(w, r)
				return
			}
		}
		if strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "_app/") {
			http.NotFound(w, r)
			return
		}

		if indexErr != nil {
			http.Error(w, "embedded frontend is unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}
