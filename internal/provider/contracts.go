// Package provider defines values shared by game implementations and lifecycle.
// It does not register or construct game implementations.
package provider

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

type PreparationRequest struct {
	Root      string
	Document  serverstate.Document
	State     serverstate.State
	Inventory java.InventoryProvider
	Installer java.InstallerProvider
	Timeout   time.Duration
	Update    func(id, state, action string, completed, total int64, unit string)
}

type PreparationResult struct {
	Launch server.GeneratedLaunch
	State  serverstate.State
}

type StageRequest struct {
	Root       string
	Definition server.Definition
	Local      server.LocalState
	Spec       server.LaunchSpec
	Target     string
}

type StageResult struct {
	Spec      server.LaunchSpec
	Inputs    []process.StagedInput
	Handled   bool
	Integrity *server.Integrity
}

type Inspection struct {
	Requirements []server.ReadinessCheck
	Readiness    []server.ReadinessCheck
	Facts        []server.InstanceFact
	MaxPlayers   int
}

type IdentityView struct {
	Platform string
	Version  string
}
type DefinitionView interface {
	Identity(server.Definition) IdentityView
	PublicConfig(server.DefinitionSnapshot) (json.RawMessage, error)
}

// Services groups independent game capabilities without requiring one giant
// implementation interface. Lifecycle uses launch/preparation/console only.
type Services struct {
	Kind             string
	Label            string
	Launch           LaunchProvider
	Preparer         Preparer
	Console          Console
	Settings         Settings
	Actions          Actions
	DefinitionView   DefinitionView
	PreparationError func(error) string
	// For mutations, Invalid/Conflict classifications mean definitely rejected
	// without a committed change. Potentially post-write failures must retain an
	// uncertain/internal classification so callers can request fresh state.
	ClassifyError func(error) error
}

type ServicesLookup func(kind string) (Services, bool)

type ConsoleSettings struct {
	Enabled  bool
	Address  string
	Password string
}

type LaunchProvider interface {
	CheckStart() error
	Inspect() Inspection
	JavaMajor(server.Definition, server.LocalState) (*int, error)
	Stage(context.Context, StageRequest) (StageResult, error)
}

type Preparer interface {
	Prepare(context.Context, PreparationRequest) (PreparationResult, error)
	Plan(context.Context, PreparationRequest) []server.PreparationPlanStep
}

type Console interface {
	Settings() ConsoleSettings
	Execute(context.Context, ConsoleSettings, string) (string, error)
	Query(context.Context, ConsoleSettings) (ConsoleObservation, error)
	RequestStop(context.Context, ConsoleSettings) error
	ObserveReply(string, string) (ConsoleObservation, bool)
	// Close ends the manager's use of this shared service, after active actions
	// drain. A process exit must not close a service reused by a later launch.
	Close() error
}

type ConsoleObservation struct {
	// nil means unknown/unparseable; a non-nil empty slice is a valid empty roster.
	Players     []string
	PlayerCount int
	MaxPlayers  int
	Warning     string
}

type Settings interface {
	// These are explicit operator-facing projections, not persisted provider state.
	// The provider owns the settings schema, validation and revision semantics.
	ReadSettings(context.Context) (json.RawMessage, error)
	UpdateSettings(context.Context, json.RawMessage) (json.RawMessage, error)
}

type Descriptor struct {
	Kind         string   `json:"kind"`
	Label        string   `json:"label"`
	Capabilities []string `json:"capabilities"`
}

type Actions interface {
	Invoke(context.Context, string, json.RawMessage) (ActionResult, error)
}

type ActionResult struct {
	Message string `json:"message"`
}
