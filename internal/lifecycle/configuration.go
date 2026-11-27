package lifecycle

import (
	"errors"

	rootletinstance "github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	instanceconfig "github.com/tassis/rootlet/internal/store/serverstate"
)

const (
	ConfigurationAbsent = "absent"
	ConfigurationValid  = "valid"
	ConfigurationError  = "error"
)

type ConfigurationSnapshot struct {
	IdentityLocked    bool                         `json:"identityLocked"`
	State             string                       `json:"state"`
	Exists            bool                         `json:"exists"`
	Definition        *rootletinstance.Definition  `json:"definition"`
	Local             *rootletinstance.LocalState  `json:"local"`
	Revision          *string                      `json:"revision"`
	ConfigurationPath string                       `json:"configurationPath"`
	Diagnostics       []rootletinstance.Diagnostic `json:"diagnostics"`
}

type ConfigurationUpdate struct {
	ExpectedExists bool                       `json:"expectedExists"`
	Revision       *string                    `json:"revision" minLength:"64" maxLength:"64"`
	Definition     rootletinstance.Definition `json:"definition"`
	Local          RuntimeConfiguration       `json:"local"`
}

// RuntimeConfiguration is writable input, not the private persisted LocalState.
// Setup remains a marker for the current UI contract; mutation preserves the
// adopted setup authority and never accepts providerState from a client.
type RuntimeConfiguration struct {
	Java  *rootletinstance.JavaLocalState `json:"java"`
	Setup rootletinstance.LocalSetup      `json:"setup"`
}

type BootstrapConfirmation struct {
	Configuration ConfigurationSnapshot `json:"configuration"`
	Readiness     []ReadinessCheck      `json:"readiness"`
}

func (m *Manager) Configuration() (ConfigurationSnapshot, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	return m.configurationSnapshot()
}

func (m *Manager) configurationSnapshot() (ConfigurationSnapshot, error) {
	result, err := m.instanceIO.EnsureAdopted()
	snapshot := ConfigurationSnapshot{
		State: ConfigurationAbsent, Exists: result.State.Exists, ConfigurationPath: m.instanceStore.Path(), Diagnostics: []rootletinstance.Diagnostic{},
	}
	if result.State.Revision != "" {
		revision := result.State.Revision
		snapshot.Revision = &revision
	}
	if errors.Is(err, instanceconfig.ErrManifestNotFound) || errors.Is(err, instanceconfig.ErrNotFound) {
		return snapshot, nil
	}
	if err != nil {
		var invalidLocal *instanceconfig.InvalidDocumentError
		var unsupported *instanceconfig.UnsupportedVersionError
		var invalidManifest *instanceconfig.InvalidManifestError
		switch {
		case errors.As(err, &invalidLocal), errors.As(err, &unsupported):
			snapshot.State = ConfigurationError
			snapshot.Exists = true
			snapshot.Diagnostics = []rootletinstance.Diagnostic{{Severity: rootletinstance.SeverityError, Code: "invalid-local-configuration", Path: m.instanceStore.Path(), Message: err.Error()}}
			return snapshot, nil
		case errors.As(err, &invalidManifest):
			snapshot.State = ConfigurationError
			snapshot.Diagnostics = append([]rootletinstance.Diagnostic{}, invalidManifest.Diagnostics...)
			return snapshot, nil
		default:
			return ConfigurationSnapshot{}, err
		}
	}
	snapshot.State = ConfigurationValid
	snapshot.Exists = true
	snapshot.Definition = &result.Document.Definition
	snapshot.Local = &result.Document.Local
	snapshot.IdentityLocked = result.Document.Local.IdentityInUse()
	return snapshot, nil
}

func (m *Manager) UpdateConfiguration(update ConfigurationUpdate) (ConfigurationSnapshot, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	if err := m.requireOfflineConfigurationMutation(); err != nil {
		return ConfigurationSnapshot{}, err
	}
	if !update.ExpectedExists || update.Revision == nil || len(*update.Revision) != 64 {
		return ConfigurationSnapshot{}, errors.New("an existing configuration and its current 64-character revision are required")
	}
	current, before, err := m.instanceStore.Load()
	if err != nil {
		return ConfigurationSnapshot{}, err
	}
	update.Local.Setup = current.Local.Setup
	_, _, err = m.instanceIO.Update(serverconfig.UpdateRequest{
		Expected: instanceconfig.State{Exists: true, Revision: *update.Revision}, Definition: update.Definition, Local: rootletinstance.LocalState{Java: update.Local.Java, Setup: current.Local.Setup, ProviderState: current.Local.ProviderState},
	})
	if err != nil {
		m.invalidateFailedConfigurationMutation(before, err)
		return ConfigurationSnapshot{}, err
	}
	m.clearPreparationHistory()
	return m.configurationSnapshot()
}

func (m *Manager) BootstrapInstance(request instanceconfig.BootstrapRequest) (BootstrapConfirmation, error) {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	if err := m.requireOfflineConfigurationMutation(); err != nil {
		return BootstrapConfirmation{}, err
	}
	_, before, _ := m.instanceStore.Load()
	if _, err := m.instanceIO.Bootstrap(request); err != nil {
		m.invalidateFailedConfigurationMutation(before, err)
		return BootstrapConfirmation{}, err
	}
	m.clearPreparationHistory()
	configuration, err := m.configurationSnapshot()
	if err != nil {
		return BootstrapConfirmation{}, err
	}
	return BootstrapConfirmation{Configuration: configuration, Readiness: m.instanceSnapshot(false).Readiness}, nil
}

// Only mutation attempts call this reconciliation. A failed post-replace sync
// may already have changed authority; a stale client revision by itself has not.
func (m *Manager) invalidateFailedConfigurationMutation(before instanceconfig.State, mutationErr error) {
	_, after, readErr := m.instanceStore.Load()
	known := readErr == nil || errors.Is(readErr, instanceconfig.ErrNotFound) || (after.Exists && len(after.Revision) == 64)
	if known {
		if !after.Equal(before) {
			m.InvalidateInstance()
		}
		return
	}
	if !definitelyRejectedInstanceMutation(mutationErr) {
		m.InvalidateInstance()
	}
}

func definitelyRejectedInstanceMutation(err error) bool {
	for _, rejected := range []error{instanceconfig.ErrConflict, instanceconfig.ErrDestinationConflict, instanceconfig.ErrAlreadyInitialized, instanceconfig.ErrInvalidManifest, instanceconfig.ErrExportConfirmation, rootletinstance.ErrIdentityImmutable, ErrInstanceConfigurationLocked} {
		if errors.Is(err, rejected) {
			return true
		}
	}
	var invalid *instanceconfig.InvalidDocumentError
	var unsupported *instanceconfig.UnsupportedVersionError
	var problem *rootletinstance.Problem
	return errors.As(err, &invalid) || errors.As(err, &unsupported) || (errors.As(err, &problem) && (problem.Category == rootletinstance.ProblemInvalid || problem.Category == rootletinstance.ProblemConflict))
}

func (m *Manager) requireOfflineConfigurationMutation() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status != "offline" || m.cmd != nil || m.rcon.Connected {
		return ErrInstanceConfigurationLocked
	}
	return nil
}
