package packfile

import (
	"fmt"
	"regexp"
	"sort"

	"github.com/tassis/rootlet/internal/server"
)

const InstanceFileName = "instance.toml"
const InstanceSchemaVersion = 1

var kindPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type InstanceParseResult = DecodeResult

func (r DecodeResult) Valid() bool { return r.Definition != nil && !hasDiagnosticErrors(r.Diagnostics) }

type InstanceValidationError struct{ Diagnostics []server.Diagnostic }

func (e *InstanceValidationError) Error() string {
	if len(e.Diagnostics) > 0 {
		return e.Diagnostics[0].Message
	}
	return "instance definition is invalid"
}

func ParseInstance(data []byte, lookups ...server.CodecLookup) InstanceParseResult {
	lookup := server.GenericCodecs
	if len(lookups) > 0 {
		lookup = lookups[0]
	}
	return Decode(data, lookup)
}

func ExportInstance(definition server.Definition, lookups ...server.CodecLookup) ([]byte, error) {
	lookup := server.GenericCodecs
	if len(lookups) > 0 {
		lookup = lookups[0]
	}
	return Encode(definition.ProviderDefinition(), lookup)
}

type rawSetup struct {
	Mode           *string   `toml:"mode"`
	Installer      *string   `toml:"installer"`
	Unix           *string   `toml:"unix"`
	Windows        *string   `toml:"windows"`
	Args           *[]string `toml:"args"`
	TimeoutSeconds *int      `toml:"timeout_seconds"`
}
type rawProcess struct {
	Java   *rawJava   `toml:"java"`
	Script *rawScript `toml:"script"`
	Exec   *rawExec   `toml:"exec"`
	Stop   *rawStop   `toml:"stop"`
}
type rawJava struct {
	Mode            *string   `toml:"mode"`
	MinimumVersion  *int      `toml:"minimum_version"`
	InitialHeap     *string   `toml:"initial_heap"`
	MaximumHeap     *string   `toml:"maximum_heap"`
	JVMArgs         *[]string `toml:"jvm_args"`
	Jar             *string   `toml:"jar"`
	UnixArgsFile    *string   `toml:"unix_args_file"`
	WindowsArgsFile *string   `toml:"windows_args_file"`
	Args            *[]string `toml:"args"`
}
type rawScript struct {
	Unix    *string   `toml:"unix"`
	Windows *string   `toml:"windows"`
	Args    *[]string `toml:"args"`
}
type rawExec struct {
	Command *string   `toml:"command"`
	Args    *[]string `toml:"args"`
}
type rawStop struct {
	Method         *string `toml:"method"`
	Command        *string `toml:"command"`
	TimeoutSeconds *int    `toml:"timeout_seconds"`
}

func normalizeSetup(raw *rawSetup) server.Setup {
	setup := server.Setup{Mode: valueOrZero(raw.Mode)}
	switch setup.Mode {
	case server.SetupManaged:
		setup.Managed = &server.ManagedSetup{Installer: copyPointer(raw.Installer)}
	case server.SetupHook:
		setup.Hook = &server.HookSetup{Unix: copyPointer(raw.Unix), Windows: copyPointer(raw.Windows), Args: stringSlice(raw.Args), TimeoutSeconds: valueOrZero(raw.TimeoutSeconds)}
	case server.SetupExternal:
		setup.External = &server.ExternalSetup{}
	}
	return setup
}

func validateRawSetup(raw *rawSetup) []server.Diagnostic {
	diagnostics := []server.Diagnostic{}
	if raw.Mode == nil {
		return []server.Diagnostic{errorDiagnostic(server.DiagnosticMissingField, "setup.mode", "Setup mode is required.")}
	}
	for field, present := range map[string]bool{"installer": raw.Installer != nil, "unix": raw.Unix != nil, "windows": raw.Windows != nil, "args": raw.Args != nil, "timeout_seconds": raw.TimeoutSeconds != nil} {
		allowed := (*raw.Mode == server.SetupManaged && field == "installer") || (*raw.Mode == server.SetupHook && field != "installer")
		if present && !allowed {
			diagnostics = append(diagnostics, errorDiagnostic(server.DiagnosticInactiveField, "setup."+field, "Field is inactive for this setup mode."))
		}
	}
	if *raw.Mode == server.SetupHook && raw.Args == nil {
		diagnostics = append(diagnostics, errorDiagnostic(server.DiagnosticMissingField, "setup.args", "Hook args are required."))
	}
	return diagnostics
}

func normalizeProcessFields(raw *rawProcess) server.Process {
	process := server.Process{}
	if java := raw.Java; java != nil {
		process.Family = server.FamilyJava
		process.Java = &server.JavaProcess{Mode: valueOrZero(java.Mode), MinimumVersion: copyPointer(java.MinimumVersion), InitialHeap: copyPointer(java.InitialHeap), MaximumHeap: copyPointer(java.MaximumHeap), JVMArgs: stringSlice(java.JVMArgs), Jar: copyPointer(java.Jar), UnixArgsFile: copyPointer(java.UnixArgsFile), WindowsArgsFile: copyPointer(java.WindowsArgsFile), Args: stringSlice(java.Args)}
	}
	if script := raw.Script; script != nil {
		process.Family = server.FamilyScript
		process.Script = &server.ScriptProcess{Unix: copyPointer(script.Unix), Windows: copyPointer(script.Windows), Args: stringSlice(script.Args)}
	}
	if executable := raw.Exec; executable != nil {
		process.Family = server.FamilyExec
		process.Exec = &server.ExecProcess{Command: valueOrZero(executable.Command), Args: stringSlice(executable.Args)}
	}
	if stop := raw.Stop; stop != nil {
		process.Stop = server.StopPolicy{Method: valueOrZero(stop.Method), Command: copyPointer(stop.Command), TimeoutSeconds: copyPointer(stop.TimeoutSeconds)}
	}
	return process
}

type writableSetup struct {
	Mode           string    `toml:"mode"`
	Installer      *string   `toml:"installer,omitempty"`
	Unix           *string   `toml:"unix,omitempty"`
	Windows        *string   `toml:"windows,omitempty"`
	Args           *[]string `toml:"args,omitempty"`
	TimeoutSeconds *int      `toml:"timeout_seconds,omitempty"`
}
type writableProcess struct {
	Java   *writableJava   `toml:"java,omitempty"`
	Script *writableScript `toml:"script,omitempty"`
	Exec   *writableExec   `toml:"exec,omitempty"`
	Stop   writableStop    `toml:"stop"`
}
type writableJava struct {
	Mode            string   `toml:"mode,omitempty"`
	MinimumVersion  *int     `toml:"minimum_version,omitempty"`
	InitialHeap     *string  `toml:"initial_heap,omitempty"`
	MaximumHeap     *string  `toml:"maximum_heap,omitempty"`
	JVMArgs         []string `toml:"jvm_args"`
	Jar             *string  `toml:"jar,omitempty"`
	UnixArgsFile    *string  `toml:"unix_args_file,omitempty"`
	WindowsArgsFile *string  `toml:"windows_args_file,omitempty"`
	Args            []string `toml:"args"`
}
type writableScript struct {
	Unix    *string  `toml:"unix,omitempty"`
	Windows *string  `toml:"windows,omitempty"`
	Args    []string `toml:"args"`
}
type writableExec struct {
	Command string   `toml:"command"`
	Args    []string `toml:"args"`
}
type writableStop struct {
	Method         string  `toml:"method"`
	Command        *string `toml:"command,omitempty"`
	TimeoutSeconds *int    `toml:"timeout_seconds,omitempty"`
}

func writableSetupFrom(setup server.Setup) writableSetup {
	value := writableSetup{Mode: setup.Mode}
	if setup.Managed != nil {
		value.Installer = setup.Managed.Installer
	}
	if hook := setup.Hook; hook != nil {
		value.Unix, value.Windows, value.Args, value.TimeoutSeconds = hook.Unix, hook.Windows, &hook.Args, &hook.TimeoutSeconds
	}
	return value
}
func writableProcessFrom(process server.Process) writableProcess {
	value := writableProcess{Stop: writableStop{process.Stop.Method, process.Stop.Command, process.Stop.TimeoutSeconds}}
	if java := process.Java; java != nil {
		value.Java = &writableJava{java.Mode, java.MinimumVersion, java.InitialHeap, java.MaximumHeap, java.JVMArgs, java.Jar, java.UnixArgsFile, java.WindowsArgsFile, java.Args}
	}
	if script := process.Script; script != nil {
		value.Script = &writableScript{script.Unix, script.Windows, script.Args}
	}
	if executable := process.Exec; executable != nil {
		value.Exec = &writableExec{executable.Command, executable.Args}
	}
	return value
}

func errorDiagnostic(code, path, message string) server.Diagnostic {
	return server.Diagnostic{Severity: server.SeverityError, Code: code, Path: path, Message: message}
}
func syntaxDiagnostic(err error) server.Diagnostic {
	return errorDiagnostic(server.DiagnosticSyntaxError, "$", fmt.Sprintf("Invalid TOML: %v", err))
}
func hasDiagnosticErrors(values []server.Diagnostic) bool {
	for _, value := range values {
		if value.IsError() {
			return true
		}
	}
	return false
}
func sortDiagnostics(values []server.Diagnostic) {
	sort.SliceStable(values, func(i, j int) bool {
		if values[i].Path != values[j].Path {
			return values[i].Path < values[j].Path
		}
		if values[i].Code != values[j].Code {
			return values[i].Code < values[j].Code
		}
		return values[i].Message < values[j].Message
	})
}
func valueOrZero[T any](value *T) T {
	if value != nil {
		return *value
	}
	var zero T
	return zero
}
func copyPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
func stringSlice(value *[]string) []string {
	if value == nil {
		return []string{}
	}
	return append([]string{}, (*value)...)
}
