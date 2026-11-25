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
		Source      instanceconfig.BootstrapSource `json:"source,omitempty"`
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
	Body runtimejava.Inventory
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
	Body runtimejava.Descriptor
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
			return nil, huma.Error500InternalServerError("read Rootlet settings", err)
		}
		return &applicationSettingsOutput{Body: settings}, nil
	})
	huma.Put(api, "/api/v1/settings", func(ctx context.Context, input *applicationSettingsInput) (*applicationSettingsOutput, error) {
		settings, err := settingsStore.Update(input.Body.Java.ManagedDirectory, input.Body.Revision)
		if err == nil {
			return &applicationSettingsOutput{Body: settings}, nil
		}
		if errors.Is(err, rootsettings.ErrConflict) {
			return nil, huma.Error409Conflict(err.Error())
		}
		var validationErr *rootsettings.ValidationError
		if errors.As(err, &validationErr) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, huma.Error500InternalServerError("save Rootlet settings", err)
	})
	huma.Get(api, "/api/v1/java/inventory", func(ctx context.Context, input *struct{}) (*javaInventoryOutput, error) {
		inventory, err := javaService.Inventory(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read Java runtime inventory")
		}
		return &javaInventoryOutput{Body: inventory}, nil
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
		return &javaInstallOutput{Body: runtime}, nil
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
			return nil, huma.Error400BadRequest(err.Error())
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
			return nil, huma.Error500InternalServerError("read server settings", err)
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
		if errors.Is(err, minecraft.ErrServerPropertiesNotFound) {
			return nil, huma.Error409Conflict(err.Error())
		}
		if errors.Is(err, minecraft.ErrServerSettingsConflict) {
			return nil, huma.Error409Conflict(err.Error())
		}
		var validationErr *minecraft.ServerSettingsValidationError
		if errors.As(err, &validationErr) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, huma.Error500InternalServerError("save server settings", err)
	})
	huma.Post(api, "/api/v1/setup/eula", func(ctx context.Context, input *struct{}) (*actionOutput, error) {
		if err := manager.AcceptEULA(); err != nil {
			return nil, huma.Error500InternalServerError("accept Minecraft EULA", err)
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
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("server stop requested"), nil
	})

	huma.Post(api, "/api/v1/instance/command", func(ctx context.Context, input *commandInput) (*actionOutput, error) {
		if err := manager.SendCommand(ctx, input.Body.Command); err != nil {
			return nil, huma.Error409Conflict(err.Error())
		}
		return message("command sent"), nil
	})

	dist, err := webassets.Dist()
	if err != nil {
		return nil, fmt.Errorf("open embedded frontend: %w", err)
	}
	router.Handle("/*", spaHandler(dist))
	return router, nil
}

func sanitizedInstance(snapshot minecraft.InstanceSnapshot) minecraft.InstanceSnapshot {
	privateRoot := snapshot.Root
	snapshot.Root = ""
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
	switch {
	case errors.Is(err, minecraft.ErrEULANotAccepted):
		return huma.Error409Conflict("Accept the Minecraft EULA before starting the server.")
	case errors.Is(err, minecraft.ErrOperationInProgress):
		return huma.Error409Conflict("Another instance operation is already in progress.")
	case preparationError != "":
		return huma.Error409Conflict(preparationError)
	default:
		return huma.Error409Conflict("The server could not be started. Review instance readiness and Rootlet logs.")
	}
}

func prepareAPIError(err error, preparationError string) error {
	switch {
	case errors.Is(err, minecraft.ErrOperationInProgress):
		return huma.Error409Conflict("Another instance operation is already in progress.")
	case preparationError != "":
		return huma.Error409Conflict(preparationError)
	default:
		return huma.Error409Conflict("The instance could not be prepared. Review instance readiness and Rootlet logs.")
	}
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
	if errors.Is(err, minecraft.ErrInstanceConfigurationLocked) || errors.Is(err, instanceconfig.ErrConflict) || errors.Is(err, instanceconfig.ErrResetRequired) {
		return huma.Error409Conflict(err.Error())
	}
	var invalid *instanceconfig.InvalidDocumentError
	if errors.As(err, &invalid) {
		if invalid.Revision != "" {
			return huma.Error409Conflict(err.Error())
		}
		return huma.Error400BadRequest(err.Error())
	}
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &unsupported) {
		return huma.Error409Conflict(err.Error())
	}
	var pathErr *instanceconfig.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error400BadRequest(err.Error())
}

func instanceReadAPIError(err error, action string) error {
	if errors.Is(err, instanceconfig.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return huma.Error409Conflict(err.Error())
	}
	var invalid *instanceconfig.InvalidDocumentError
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict(err.Error())
	}
	var pathErr *instanceconfig.PathError
	if errors.As(err, &pathErr) {
		return huma.Error500InternalServerError(action)
	}
	return huma.Error400BadRequest(err.Error())
}

func instanceMutationAPIError(err error, action string) error {
	if errors.Is(err, minecraft.ErrInstanceConfigurationLocked) || errors.Is(err, instanceconfig.ErrConflict) ||
		errors.Is(err, instanceconfig.ErrDestinationConflict) || errors.Is(err, instanceconfig.ErrAlreadyInitialized) ||
		errors.Is(err, instanceconfig.ErrResetRequired) {
		return huma.Error409Conflict(err.Error())
	}
	if errors.Is(err, instanceconfig.ErrInvalidManifest) || errors.Is(err, instanceconfig.ErrExportConfirmation) {
		return huma.Error400BadRequest(err.Error())
	}
	var invalid *instanceconfig.InvalidDocumentError
	var unsupported *instanceconfig.UnsupportedVersionError
	if errors.As(err, &invalid) || errors.As(err, &unsupported) {
		return huma.Error409Conflict(err.Error())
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
		return huma.Error400BadRequest(validationErr.Error())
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
