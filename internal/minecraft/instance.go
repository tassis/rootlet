package minecraft

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/tassis/rootlet/internal/manifest"
)

var (
	ErrInstanceSettingsConflict = errors.New("instance settings changed since they were loaded; reload before saving")
	ErrInstanceSettingsLocked   = errors.New("stop the instance before changing launch settings")
	ErrInstanceSettingsReadOnly = errors.New("the selected driver does not expose editable launch settings")
)

type DriverDescriptor struct {
	ID           string   `json:"id,omitempty"`
	Label        string   `json:"label,omitempty"`
	Capabilities []string `json:"capabilities"`
}

type ManifestStatus struct {
	Exists bool   `json:"exists"`
	Valid  bool   `json:"valid"`
	Error  string `json:"error,omitempty"`
}

type LaunchSummary struct {
	Ready              bool     `json:"ready"`
	Type               string   `json:"type,omitempty"`
	Java               string   `json:"java,omitempty"`
	JavaRuntime        string   `json:"javaRuntime,omitempty"`
	JavaSource         string   `json:"javaSource,omitempty"`
	JavaVendor         string   `json:"javaVendor,omitempty"`
	JavaRuntimeVersion string   `json:"javaRuntimeVersion,omitempty"`
	JavaVersion        int      `json:"javaVersion,omitempty"`
	InitialMemory      string   `json:"initialMemory,omitempty"`
	MaximumMemory      string   `json:"maximumMemory,omitempty"`
	JVMArgs            []string `json:"jvmArgs"`
	ServerArgs         []string `json:"serverArgs"`
	Target             string   `json:"target,omitempty"`
	ResolvedCommand    []string `json:"resolvedCommand"`
	Error              string   `json:"error,omitempty"`
}

type ReadinessCheck struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	Action string `json:"action,omitempty"`
}

type InstanceFact struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type InstanceSnapshot struct {
	Name       string           `json:"name"`
	Version    string           `json:"version,omitempty"`
	Root       string           `json:"root"`
	Manifest   ManifestStatus   `json:"manifest"`
	Driver     DriverDescriptor `json:"driver"`
	Launch     LaunchSummary    `json:"launch"`
	Readiness  []ReadinessCheck `json:"readiness"`
	Facts      []InstanceFact   `json:"facts"`
	Configured bool             `json:"configured"`
}

type InstanceSettings struct {
	Driver    string              `json:"driver"`
	Editable  bool                `json:"editable"`
	Minecraft *LaunchConfig       `json:"minecraft,omitempty"`
	Custom    *CustomLaunchConfig `json:"custom,omitempty"`
	Revision  string              `json:"revision"`
}

type InstanceSettingsUpdate struct {
	Driver    string
	Minecraft *LaunchConfig
	Custom    *CustomLaunchConfig
	Revision  string
}

type instanceState struct {
	document      manifest.Document
	spec          LaunchSpec
	launch        LaunchSummary
	target        string
	stopCommand   string
	manifestError error
	configError   error
	launchError   error
}

func (m *Manager) Instance() InstanceSnapshot {
	state := m.loadInstanceState(context.Background())
	name := filepath.Base(m.root)
	if name == "." || name == string(filepath.Separator) {
		name = "Server Instance"
	}
	result := InstanceSnapshot{
		Name:      name,
		Root:      m.root,
		Readiness: []ReadinessCheck{},
		Facts:     []InstanceFact{},
		Driver: DriverDescriptor{
			Capabilities: []string{},
		},
		Launch: LaunchSummary{
			JVMArgs:         []string{},
			ServerArgs:      []string{},
			ResolvedCommand: []string{},
		},
	}

	manifestCheck := ReadinessCheck{ID: "manifest", Label: "Rootlet manifest", Action: "manifest"}
	if state.manifestError != nil && errors.Is(state.manifestError, manifest.ErrNotFound) {
		manifestCheck.State = "missing"
		manifestCheck.Detail = "Add rootlet.toml to the managed root."
		result.Manifest.Error = state.manifestError.Error()
		result.Readiness = append(result.Readiness, manifestCheck)
		return result
	}
	result.Manifest.Exists = true
	if state.manifestError != nil {
		manifestCheck.Action = ""
		manifestCheck.State = "blocked"
		manifestCheck.Detail = state.manifestError.Error()
		result.Manifest.Error = state.manifestError.Error()
		result.Readiness = append(result.Readiness, manifestCheck)
		return result
	}
	result.Name = firstNonEmpty(state.document.Service.Name, result.Name)
	result.Version = state.document.Service.Version
	result.Driver.ID = state.document.Service.Type
	switch state.document.Service.Type {
	case DriverID:
		result.Driver.Label = "Minecraft Java"
	case CustomDriverID:
		result.Driver.Label = "Custom Process"
	}
	if state.configError != nil {
		manifestCheck.Action = ""
		manifestCheck.State = "blocked"
		manifestCheck.Detail = state.configError.Error()
		result.Manifest.Error = state.configError.Error()
		result.Readiness = append(result.Readiness,
			manifestCheck,
			ReadinessCheck{ID: "driver", State: "ready", Label: result.Driver.Label + " driver", Detail: "Driver is available.", Action: "driver"},
			ReadinessCheck{ID: "launch", State: "blocked", Label: "Launch command", Detail: state.configError.Error()},
		)
		return result
	}
	result.Manifest.Valid = true
	manifestCheck.State = "ready"
	manifestCheck.Detail = manifest.FileName + " is valid."
	result.Readiness = append(result.Readiness, manifestCheck)
	if state.document.Service.Type != DriverID && state.document.Service.Type != CustomDriverID {
		result.Readiness = append(result.Readiness,
			ReadinessCheck{ID: "driver", State: "blocked", Label: "Service driver", Detail: fmt.Sprintf("Unsupported service type %q.", state.document.Service.Type), Action: "driver"},
			ReadinessCheck{ID: "launch", State: "blocked", Label: "Launch command", Detail: "A supported driver is required before launch can be resolved."},
		)
		return result
	}
	result.Readiness = append(result.Readiness, ReadinessCheck{ID: "driver", State: "ready", Label: result.Driver.Label + " driver", Detail: "Driver is available.", Action: "driver"})
	if state.launchError != nil {
		result.Launch = state.launch
		result.Launch.Error = state.launchError.Error()
		result.Readiness = append(result.Readiness, ReadinessCheck{ID: "launch", State: "blocked", Label: "Launch command", Detail: state.launchError.Error(), Action: "launch"})
		return result
	}

	result.Driver.Capabilities = []string{"console", "lifecycle"}
	if state.document.Service.Type == DriverID {
		result.Driver.Capabilities = append([]string{"configuration"}, result.Driver.Capabilities...)
	}
	result.Configured = true
	result.Launch = state.launch
	result.Readiness = append(result.Readiness,
		ReadinessCheck{ID: "launch", State: "ready", Label: "Launch command", Detail: state.target + " is available.", Action: "launch"},
	)
	if state.document.Service.Type == CustomDriverID {
		return result
	}

	properties, propertiesExists := readProperties(filepath.Join(m.root, "server.properties"))
	propertiesState := "missing"
	propertiesDetail := "server.properties will appear after the server generates it."
	if propertiesExists {
		propertiesState = "ready"
		propertiesDetail = "server.properties is available."
	}
	result.Readiness = append(result.Readiness, ReadinessCheck{ID: "server-properties", State: propertiesState, Label: "Server configuration", Detail: propertiesDetail, Action: "server"})
	eulaState := "blocked"
	eulaDetail := "Accept the Minecraft EULA before starting the server."
	if eulaAccepted(filepath.Join(m.root, "eula.txt")) {
		eulaState = "ready"
		eulaDetail = "Minecraft EULA accepted."
	}
	result.Readiness = append(result.Readiness, ReadinessCheck{ID: "eula", State: eulaState, Label: "Minecraft EULA", Detail: eulaDetail, Action: "eula"})

	rconState := "inactive"
	rconDetail := "RCON is optional and currently disabled."
	if strings.EqualFold(properties["enable-rcon"], "true") {
		rconState = "ready"
		rconPort := 25575
		if value := properties["rcon.port"]; value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 || parsed > 65535 {
				rconState = "blocked"
				rconDetail = "rcon.port must be a number from 1 to 65535."
			} else {
				rconPort = parsed
			}
		}
		if strings.TrimSpace(properties["rcon.password"]) == "" {
			rconState = "blocked"
			rconDetail = "Set rcon.password before enabling RCON."
		} else if rconState == "ready" {
			rconDetail = fmt.Sprintf("RCON is configured on port %d.", rconPort)
		}
	}
	result.Readiness = append(result.Readiness, ReadinessCheck{ID: "rcon", State: rconState, Label: "RCON", Detail: rconDetail, Action: "rcon"})

	result.Facts = append(result.Facts,
		InstanceFact{Key: "RAM", Value: state.launch.InitialMemory + " / " + state.launch.MaximumMemory},
		InstanceFact{Key: "PORT", Value: fmt.Sprintf("%d", intProperty(properties, "server-port", 25565))},
	)
	return result
}

func (m *Manager) InstanceSettings() (InstanceSettings, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	return m.instanceSettingsLocked()
}

func (m *Manager) UpdateInstanceSettings(update InstanceSettingsUpdate) (InstanceSettings, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status != "offline" || m.cmd != nil || m.rcon.Connected {
		return InstanceSettings{}, ErrInstanceSettingsLocked
	}

	document, currentRevision, err := manifest.LoadWithRevision(m.root)
	if err != nil && !errors.Is(err, manifest.ErrNotFound) {
		return InstanceSettings{}, err
	}
	if currentRevision != update.Revision {
		return InstanceSettings{}, ErrInstanceSettingsConflict
	}
	service := document.Service
	if errors.Is(err, manifest.ErrNotFound) {
		service.Name = filepath.Base(m.root)
	}
	service.Type = strings.TrimSpace(update.Driver)

	var launch any
	var settings InstanceSettings
	switch service.Type {
	case DriverID:
		if update.Minecraft == nil {
			return InstanceSettings{}, errors.New("minecraft launch settings are required")
		}
		config, err := normalizeMinecraftLaunch(*update.Minecraft)
		if err != nil {
			return InstanceSettings{}, err
		}
		config.JVMArgs = nonNilStrings(config.JVMArgs)
		config.ServerArgs = nonNilStrings(config.ServerArgs)
		launch = config
		settings = InstanceSettings{Driver: DriverID, Editable: true, Minecraft: &config}
	case CustomDriverID:
		if update.Custom == nil {
			return InstanceSettings{}, errors.New("custom launch settings are required")
		}
		config, err := normalizeCustomLaunch(*update.Custom)
		if err != nil {
			return InstanceSettings{}, err
		}
		config.Args = nonNilStrings(config.Args)
		launch = config
		settings = InstanceSettings{Driver: CustomDriverID, Editable: true, Custom: &config}
	default:
		return InstanceSettings{}, ErrInstanceSettingsReadOnly
	}
	_, revision, err := manifest.ReplaceConfiguration(m.root, update.Revision, service, launch)
	if errors.Is(err, manifest.ErrConflict) {
		return InstanceSettings{}, ErrInstanceSettingsConflict
	}
	if err != nil {
		return InstanceSettings{}, err
	}
	settings.Revision = revision
	return settings, nil
}

func (m *Manager) instanceSettingsLocked() (InstanceSettings, error) {
	document, revision, err := manifest.LoadWithRevision(m.root)
	if errors.Is(err, manifest.ErrNotFound) {
		config := LaunchConfig{
			Type:          "jar",
			JavaRuntime:   "auto",
			Jar:           "server.jar",
			InitialMemory: "1G",
			MaximumMemory: "2G",
			JVMArgs:       []string{},
			ServerArgs:    []string{"nogui"},
		}
		return InstanceSettings{Driver: DriverID, Editable: true, Minecraft: &config, Revision: revision}, nil
	}
	if err != nil {
		return InstanceSettings{}, err
	}
	switch document.Service.Type {
	case DriverID:
		config, err := decodeMinecraftLaunch(document)
		if err != nil {
			return InstanceSettings{}, err
		}
		config.JVMArgs = nonNilStrings(config.JVMArgs)
		config.ServerArgs = nonNilStrings(config.ServerArgs)
		return InstanceSettings{Driver: DriverID, Editable: true, Minecraft: &config, Revision: revision}, nil
	case CustomDriverID:
		config, err := decodeCustomLaunch(document)
		if err != nil {
			return InstanceSettings{}, err
		}
		config.Args = nonNilStrings(config.Args)
		return InstanceSettings{Driver: CustomDriverID, Editable: true, Custom: &config, Revision: revision}, nil
	default:
		return InstanceSettings{Driver: document.Service.Type, Editable: false, Revision: revision}, nil
	}
}

func (m *Manager) loadInstanceState(ctx context.Context) instanceState {
	document, err := manifest.Load(m.root)
	if err != nil {
		return instanceState{manifestError: err}
	}
	switch document.Service.Type {
	case DriverID:
		config, err := decodeMinecraftLaunch(document)
		if err != nil {
			return instanceState{document: document, configError: err}
		}
		state := instanceState{
			document:    document,
			stopCommand: "stop",
			launch: LaunchSummary{
				Type:            config.Type,
				Java:            config.Java,
				JavaRuntime:     config.JavaRuntime,
				JavaVersion:     config.JavaVersion,
				InitialMemory:   config.InitialMemory,
				MaximumMemory:   config.MaximumMemory,
				JVMArgs:         nonNilStrings(config.JVMArgs),
				ServerArgs:      nonNilStrings(config.ServerArgs),
				ResolvedCommand: []string{},
			},
		}
		resolved, err := resolveMinecraftConfigWithInventoryForOS(ctx, m.root, config, runtime.GOOS, m.localJavaRuntimeInventory())
		if err != nil {
			state.launchError = err
			return state
		}
		state.spec = resolved.Spec
		state.target = resolved.Target
		state.launch.Ready = true
		state.launch.Java = resolved.Spec.Command
		state.launch.JavaRuntime = resolved.Java.ID
		state.launch.JavaSource = resolved.Java.Source
		state.launch.JavaVendor = resolved.Java.Vendor
		state.launch.JavaRuntimeVersion = resolved.Java.Version
		state.launch.Target = resolved.Target
		state.launch.ResolvedCommand = append([]string{resolved.Spec.Command}, resolved.Spec.Args...)
		return state
	case CustomDriverID:
		config, err := decodeCustomLaunch(document)
		if err != nil {
			return instanceState{document: document, configError: err}
		}
		state := instanceState{
			document:    document,
			stopCommand: config.StopCommand,
			launch: LaunchSummary{
				Type:            "process",
				JVMArgs:         []string{},
				ServerArgs:      nonNilStrings(config.Args),
				Target:          config.Command,
				ResolvedCommand: []string{},
			},
		}
		resolved, err := resolveCustomLaunch(m.root, config)
		if err != nil {
			state.launchError = err
			return state
		}
		state.spec = resolved.Spec
		state.target = resolved.Target
		state.launch.Ready = true
		state.launch.ResolvedCommand = append([]string{resolved.Spec.Command}, resolved.Spec.Args...)
		return state
	default:
		return instanceState{document: document}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}
