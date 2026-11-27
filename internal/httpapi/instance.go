package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

// instanceHandler holds shared dependencies, never per-request state.
type instanceHandler struct {
	manager   *lifecycle.Manager
	providers ProviderDependencies
}

type instanceOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Opaque identity of the Manager producing this snapshot."`
	Body        lifecycle.InstanceSnapshot
}

type instanceInput struct {
	InspectManifest bool `query:"inspectManifest"`
}

type instanceConfigurationOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Manager which read or committed this configuration."`
	Body        configurationView
}

// The HTTP view cannot serialize private acquisition or provider authority,
// even if a future LocalState field is added without updating the sanitizer.
type configurationView struct {
	IdentityLocked    bool                `json:"identityLocked"`
	State             string              `json:"state"`
	Exists            bool                `json:"exists"`
	Definition        *server.Definition  `json:"definition"`
	Local             *runtimeView        `json:"local"`
	Revision          *string             `json:"revision"`
	ConfigurationPath string              `json:"configurationPath"`
	Diagnostics       []server.Diagnostic `json:"diagnostics"`
}

type runtimeView struct {
	Java  *server.JavaLocalState `json:"java"`
	Setup struct {
		Mode     string    `json:"mode"`
		Managed  *struct{} `json:"managed,omitempty"`
		Hook     *struct{} `json:"hook,omitempty"`
		External *struct{} `json:"external,omitempty"`
	} `json:"setup"`
}

type instanceConfigurationInput struct{ Body lifecycle.ConfigurationUpdate }

type instanceBootstrapInput struct {
	Body struct {
		Source           serverstate.BootstrapSource `json:"source,omitempty" enum:"root,upload,guided"`
		Content          string                      `json:"content,omitempty"`
		JavaRuntime      string                      `json:"javaRuntime,omitempty"`
		Draft            json.RawMessage             `json:"draft,omitempty"`
		ManifestRevision *string                     `json:"manifestRevision,omitempty" minLength:"64" maxLength:"64"`
	}
}

type instanceImportInput struct {
	Body struct {
		Source  serverstate.BootstrapSource `json:"source" enum:"root,upload"`
		Content string                      `json:"content,omitempty"`
	}
}

type instanceImportOutput struct{ Body serverstate.ImportPreview }

type instanceDraftInput struct {
	Body struct {
		Revision string          `json:"revision" minLength:"64" maxLength:"64"`
		Draft    json.RawMessage `json:"draft"`
	}
}

type instanceBootstrapOutput struct {
	ServerEpoch string `header:"X-Rootlet-Epoch" doc:"Manager which committed this write; not a substitute for its revision."`
	Body        struct {
		Configuration configurationView          `json:"configuration"`
		Readiness     []lifecycle.ReadinessCheck `json:"readiness"`
	}
}

type instanceExportPreview struct {
	Content             string  `json:"content"`
	LocalRevision       string  `json:"localRevision"`
	DestinationExists   bool    `json:"destinationExists"`
	DestinationRevision *string `json:"destinationRevision"`
}

type instanceExportOutput struct{ Body instanceExportPreview }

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
		Candidates []lifecycle.ScriptCandidate `json:"candidates"`
	}
}

func registerInstanceRoutes(api huma.API, manager *lifecycle.Manager, dependencies ProviderDependencies) {
	h := &instanceHandler{manager: manager, providers: dependencies}
	huma.Get(api, "/api/v1/instance", h.getInstance)
	huma.Get(api, "/api/v1/instance/configuration", h.getConfiguration)
	huma.Put(api, "/api/v1/instance/configuration", h.updateConfiguration)
	huma.Post(api, "/api/v1/onboarding/import", h.previewImport)
	huma.Post(api, "/api/v1/instance/bootstrap", h.bootstrap)
	huma.Put(api, "/api/v1/instance/draft", h.updateDraft)
	huma.Get(api, "/api/v1/instance/export", h.previewExport)
	huma.Post(api, "/api/v1/instance/export", h.overwriteExport)
	huma.Get(api, "/api/v1/instance/script-candidates", h.scriptCandidates)
}

func (h *instanceHandler) getInstance(ctx context.Context, input *instanceInput) (*instanceOutput, error) {
	snapshot := h.manager.Instance()
	if input.InspectManifest {
		snapshot = h.manager.InstanceWithManifestInspection()
	}
	return &instanceOutput{ServerEpoch: h.manager.ServerEpoch(), Body: sanitizedInstance(snapshot)}, nil
}

func (h *instanceHandler) getConfiguration(ctx context.Context, input *struct{}) (*instanceConfigurationOutput, error) {
	configuration, err := h.manager.Configuration()
	if err != nil {
		return nil, huma.Error500InternalServerError("read instance configuration")
	}
	visible, err := publicConfiguration(configuration, h.providers.Services)
	if err != nil {
		return nil, huma.Error500InternalServerError("Provider configuration could not be projected safely.")
	}
	return &instanceConfigurationOutput{ServerEpoch: h.manager.ServerEpoch(), Body: configurationResponse(visible)}, nil
}

func (h *instanceHandler) updateConfiguration(ctx context.Context, input *instanceConfigurationInput) (*instanceConfigurationOutput, error) {
	update, err := runtimeUpdate(ctx, h.manager, input.Body, h.providers)
	if err != nil {
		var status huma.StatusError
		if errors.As(err, &status) {
			return nil, status
		}
		return nil, instanceConfigurationAPIError(err, "save instance configuration")
	}
	configuration, err := h.manager.UpdateConfiguration(update)
	if err != nil {
		return nil, instanceConfigurationAPIError(err, "save instance configuration")
	}
	visible, err := publicConfiguration(configuration, h.providers.Services)
	if err != nil {
		return nil, huma.Error500InternalServerError("Provider configuration could not be projected safely.")
	}
	return &instanceConfigurationOutput{ServerEpoch: h.manager.ServerEpoch(), Body: configurationResponse(visible)}, nil
}

func (h *instanceHandler) previewImport(ctx context.Context, input *instanceImportInput) (*instanceImportOutput, error) {
	if (input.Body.Source == serverstate.BootstrapSourceUpload && strings.TrimSpace(input.Body.Content) == "") || (input.Body.Source == serverstate.BootstrapSourceRoot && input.Body.Content != "") {
		return nil, huma.Error400BadRequest("Provide uploaded content or select the root declaration, not both.")
	}
	preview, err := h.providers.Configuration.PreviewImport(serverstate.BootstrapRequest{Source: input.Body.Source, Content: input.Body.Content})
	if err != nil {
		if errors.Is(err, serverstate.ErrManifestNotFound) {
			return nil, huma.Error400BadRequest("No instance.toml exists in the root.")
		}
		return nil, instanceMutationAPIError(err, "read imported declaration")
	}
	return &instanceImportOutput{Body: preview}, nil
}

func (h *instanceHandler) bootstrap(ctx context.Context, input *instanceBootstrapInput) (*instanceBootstrapOutput, error) {
	source := input.Body.Source
	if source == "" {
		source = serverstate.BootstrapSourceUpload
	}
	request := serverstate.BootstrapRequest{Source: source, Content: input.Body.Content, JavaRuntime: input.Body.JavaRuntime}
	if input.Body.ManifestRevision != nil && (source != serverstate.BootstrapSourceRoot || len(input.Body.Draft) == 0) {
		return nil, huma.Error400BadRequest("A manifest revision belongs only to a reviewed root import.")
	}
	if source == serverstate.BootstrapSourceGuided {
		if input.Body.Content != "" || input.Body.JavaRuntime != "" {
			return nil, huma.Error400BadRequest("Guided initialization accepts draft parameters only.")
		}
		if _, err := h.providers.Configuration.EnsureAdopted(); err == nil {
			return nil, instanceMutationAPIError(serverstate.ErrAlreadyInitialized, "bootstrap instance")
		} else if !errors.Is(err, serverstate.ErrNotFound) {
			return nil, instanceReadAPIError(err, "bootstrap instance")
		}
		var draft provider.OnboardingDraft
		if err := json.Unmarshal(input.Body.Draft, &draft); err != nil {
			return nil, huma.Error400BadRequest("The guided initialization draft is invalid.")
		}
		definition, err := guidedDefinition(ctx, draft, h.providers)
		if err != nil {
			return nil, err
		}
		request.Definition, request.JavaRuntime = &definition, draft.RuntimeID
	} else if source != serverstate.BootstrapSourceRoot && source != serverstate.BootstrapSourceUpload {
		return nil, huma.Error400BadRequest("source must be root, upload or guided")
	} else if len(input.Body.Draft) > 0 {
		if input.Body.Content != "" || input.Body.JavaRuntime != "" {
			return nil, huma.Error400BadRequest("Reviewed imports accept draft parameters only.")
		}
		if source == serverstate.BootstrapSourceRoot && input.Body.ManifestRevision == nil {
			return nil, huma.Error400BadRequest("Review the root declaration before creating the Instance.")
		}
		var draft provider.OnboardingDraft
		if err := json.Unmarshal(input.Body.Draft, &draft); err != nil {
			return nil, huma.Error400BadRequest("The imported draft is invalid.")
		}
		definition, err := declarationDefinition(draft, h.providers)
		if err != nil {
			return nil, err
		}
		request.Source, request.Content, request.Definition, request.JavaRuntime = serverstate.BootstrapSourceGuided, "", &definition, draft.RuntimeID
		if input.Body.ManifestRevision != nil {
			request.ManifestRevision = *input.Body.ManifestRevision
		}
	}
	if source == serverstate.BootstrapSourceUpload && len(input.Body.Draft) == 0 && strings.TrimSpace(input.Body.Content) == "" {
		return nil, huma.Error400BadRequest("content is required for an uploaded declaration")
	}
	result, err := h.manager.BootstrapInstance(request)
	if err != nil {
		return nil, instanceMutationAPIError(err, "bootstrap instance")
	}
	result.Configuration, err = publicConfiguration(result.Configuration, h.providers.Services)
	if err != nil {
		return nil, huma.Error500InternalServerError("Initialization was saved, but its public configuration could not be loaded. Refresh instance state.")
	}
	output := &instanceBootstrapOutput{ServerEpoch: h.manager.ServerEpoch()}
	output.Body.Configuration = configurationResponse(result.Configuration)
	output.Body.Readiness = sanitizedInstance(lifecycle.InstanceSnapshot{Readiness: result.Readiness}).Readiness
	return output, nil
}

func (h *instanceHandler) updateDraft(ctx context.Context, input *instanceDraftInput) (*instanceBootstrapOutput, error) {
	current, err := h.manager.Configuration()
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
	definition, err := guidedDefinition(ctx, draft, h.providers)
	if err != nil {
		return nil, err
	}
	local := lifecycle.RuntimeConfiguration{}
	if definition.Process.Family == server.FamilyJava {
		runtime := draft.RuntimeID
		if runtime == "" {
			runtime = "auto"
		}
		local.Java = &server.JavaLocalState{Runtime: runtime}
	}
	updated, err := h.manager.UpdateConfiguration(lifecycle.ConfigurationUpdate{ExpectedExists: true, Revision: &input.Body.Revision, Definition: definition, Local: local})
	if err != nil {
		return nil, instanceConfigurationAPIError(err, "save instance draft")
	}
	visible, err := publicConfiguration(updated, h.providers.Services)
	if err != nil {
		return nil, huma.Error500InternalServerError("The saved configuration could not be projected safely.")
	}
	output := &instanceBootstrapOutput{ServerEpoch: h.manager.ServerEpoch()}
	output.Body.Configuration = configurationResponse(visible)
	output.Body.Readiness = sanitizedInstance(h.manager.Instance()).Readiness
	return output, nil
}

func (h *instanceHandler) previewExport(ctx context.Context, input *struct{}) (*instanceExportOutput, error) {
	preview, err := h.manager.PreviewInstanceExport()
	if err != nil {
		return nil, instanceReadAPIError(err, "preview instance export")
	}
	return exportResponse(preview), nil
}

func (h *instanceHandler) overwriteExport(ctx context.Context, input *instanceExportInput) (*instanceExportOutput, error) {
	destination, err := requestState(input.Body.ExpectedDestinationExists, input.Body.DestinationRevision, "destinationRevision")
	if err != nil {
		return nil, huma.Error400BadRequest("destinationRevision does not match expectedDestinationExists.")
	}
	preview, err := h.manager.OverwriteInstanceExport(serverstate.ExportOverwriteRequest{
		ExpectedLocal:       serverstate.State{Exists: true, Revision: input.Body.LocalRevision},
		ExpectedDestination: destination, ConfirmOverwrite: input.Body.ConfirmOverwrite,
	})
	if err != nil {
		return nil, instanceMutationAPIError(err, "overwrite instance export")
	}
	return exportResponse(preview), nil
}

func (h *instanceHandler) scriptCandidates(ctx context.Context, input *struct{}) (*scriptCandidatesOutput, error) {
	candidates, err := h.manager.DiscoverScriptCandidates()
	if err != nil {
		return nil, huma.Error500InternalServerError("discover script candidates")
	}
	output := &scriptCandidatesOutput{}
	output.Body.Candidates = candidates
	return output, nil
}

func configurationResponse(snapshot lifecycle.ConfigurationSnapshot) configurationView {
	view := configurationView{IdentityLocked: snapshot.IdentityLocked, State: snapshot.State, Exists: snapshot.Exists, Definition: snapshot.Definition, Revision: snapshot.Revision, ConfigurationPath: snapshot.ConfigurationPath, Diagnostics: snapshot.Diagnostics}
	if snapshot.Local != nil {
		view.Local = &runtimeView{Java: snapshot.Local.Java}
		view.Local.Setup.Mode = snapshot.Local.Setup.Mode
		switch snapshot.Local.Setup.Mode {
		case server.SetupManaged:
			view.Local.Setup.Managed = &struct{}{}
		case server.SetupHook:
			view.Local.Setup.Hook = &struct{}{}
		case server.SetupExternal:
			view.Local.Setup.External = &struct{}{}
		}
	}
	return view
}

func exportResponse(preview serverstate.ExportPreview) *instanceExportOutput {
	body := instanceExportPreview{Content: preview.Content, LocalRevision: preview.LocalState.Revision, DestinationExists: preview.DestinationState.Exists}
	if preview.DestinationState.Exists {
		revision := preview.DestinationState.Revision
		body.DestinationRevision = &revision
	}
	return &instanceExportOutput{Body: body}
}

func sanitizedInstance(snapshot lifecycle.InstanceSnapshot) lifecycle.InstanceSnapshot {
	privateRoot := snapshot.Root
	snapshot.Root = ""
	snapshot.Deployment.Artifact = nil
	snapshot.Deployment.PreparationError = sanitizedPublicText(snapshot.Deployment.PreparationError, privateRoot)
	snapshot.Configuration.Path = serverstate.FileName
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
			if check.State == "ready" && snapshot.Deployment.Mode == server.SetupManaged {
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

func sanitizedConfiguration(snapshot lifecycle.ConfigurationSnapshot) lifecycle.ConfigurationSnapshot {
	privatePath := snapshot.ConfigurationPath
	snapshot.ConfigurationPath = serverstate.FileName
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
	local.Setup = server.LocalSetup{Mode: local.Setup.Mode}
	switch local.Setup.Mode {
	case server.SetupManaged:
		local.Setup.Managed = &server.ManagedLocalState{}
	case server.SetupHook:
		local.Setup.Hook = &server.HookLocalState{}
	case server.SetupExternal:
		local.Setup.External = &server.ExternalLocalState{}
	}
	snapshot.Local = &local
	return snapshot
}
