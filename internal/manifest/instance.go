package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const InstanceFileName = "instance.toml"
const InstanceSchemaVersion = 1

var (
	kindPattern         = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	heapPattern         = regexp.MustCompile(`^([1-9][0-9]*)([KMG])$`)
	exactVersionPattern = regexp.MustCompile(`^[0-9][0-9A-Za-z]*(?:[._+\-][0-9A-Za-z]+)*$`)
	windowsDrivePath    = regexp.MustCompile(`^[A-Za-z]:`)
)

type InstanceParseResult struct {
	Definition  *rootletinstance.Definition  `json:"definition"`
	Diagnostics []rootletinstance.Diagnostic `json:"diagnostics"`
}

func (r InstanceParseResult) Valid() bool {
	if r.Definition == nil {
		return false
	}
	return !hasDiagnosticErrors(r.Diagnostics)
}

type InstanceValidationError struct {
	Diagnostics []rootletinstance.Diagnostic
}

func (e *InstanceValidationError) Error() string {
	if len(e.Diagnostics) == 0 {
		return "instance definition is invalid"
	}
	return e.Diagnostics[0].Message
}

type rawInstanceDocument struct {
	SchemaVersion *int          `toml:"schema_version"`
	Kind          *string       `toml:"kind"`
	Name          *string       `toml:"name"`
	Setup         *rawSetup     `toml:"setup"`
	Minecraft     *rawMinecraft `toml:"minecraft"`
	Process       *rawProcess   `toml:"process"`
}

type rawSetup struct {
	Mode           *string   `toml:"mode"`
	Installer      *string   `toml:"installer"`
	Unix           *string   `toml:"unix"`
	Windows        *string   `toml:"windows"`
	Args           *[]string `toml:"args"`
	TimeoutSeconds *int      `toml:"timeout_seconds"`
}

type rawMinecraft struct {
	Version         *string `toml:"version"`
	Platform        *string `toml:"platform"`
	PlatformVersion *string `toml:"platform_version"`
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

func ParseInstance(data []byte) InstanceParseResult {
	var generic map[string]any
	if _, err := toml.Decode(string(data), &generic); err != nil {
		return InstanceParseResult{Diagnostics: []rootletinstance.Diagnostic{syntaxDiagnostic(err)}}
	}
	typeDiagnostics := validateInstanceFieldTypes(generic)
	if len(typeDiagnostics) > 0 {
		sortDiagnostics(typeDiagnostics)
		return InstanceParseResult{Diagnostics: typeDiagnostics}
	}

	var raw rawInstanceDocument
	metadata, err := toml.Decode(string(data), &raw)
	if err != nil {
		return InstanceParseResult{Diagnostics: []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticInvalidFieldType, "$", err.Error())}}
	}
	diagnostics := validateRawInstance(raw)
	diagnostics = append(diagnostics, unknownFieldDiagnostics(metadata)...)
	sortDiagnostics(diagnostics)
	if hasDiagnosticErrors(diagnostics) {
		return InstanceParseResult{Diagnostics: diagnostics}
	}
	definition := normalizeRawInstance(raw)
	return InstanceParseResult{Definition: &definition, Diagnostics: diagnostics}
}

func ExportInstance(definition rootletinstance.Definition) ([]byte, error) {
	diagnostics := validateDefinition(definition)
	sortDiagnostics(diagnostics)
	if hasDiagnosticErrors(diagnostics) {
		return nil, &InstanceValidationError{Diagnostics: diagnostics}
	}

	writable := writableInstanceDocument{
		SchemaVersion: InstanceSchemaVersion,
		Kind:          definition.Kind,
		Name:          definition.Name,
		Setup:         writableSetupFrom(definition.Setup),
		Minecraft:     writableMinecraftFrom(definition.Minecraft),
		Process:       writableProcessFrom(definition.Process),
	}
	var output bytes.Buffer
	if err := toml.NewEncoder(&output).Encode(writable); err != nil {
		return nil, fmt.Errorf("encode %s: %w", InstanceFileName, err)
	}
	return output.Bytes(), nil
}

func validateRawInstance(raw rawInstanceDocument) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if raw.SchemaVersion == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "schema_version", "schema_version is required"))
	} else if *raw.SchemaVersion != InstanceSchemaVersion {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnsupportedSchemaVersion, "schema_version", fmt.Sprintf("schema_version %d is not supported", *raw.SchemaVersion)))
	}
	if raw.Kind == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "kind", "kind is required"))
	} else if !kindPattern.MatchString(*raw.Kind) {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "kind", "kind must be lowercase kebab-case"))
	}
	if raw.Name != nil && strings.TrimSpace(*raw.Name) == "" {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "name", "name must be non-empty when present"))
	}
	diagnostics = append(diagnostics, validateRawSetup(raw.Setup)...)
	diagnostics = append(diagnostics, validateRawMinecraft(raw.Kind, raw.Setup, raw.Minecraft)...)
	diagnostics = append(diagnostics, validateRawProcess(raw.Kind, raw.Setup, raw.Process)...)
	return diagnostics
}

func validateRawSetup(setup *rawSetup) []rootletinstance.Diagnostic {
	if setup == nil {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticMissingField, "setup", "setup is required")}
	}
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if setup.Mode == nil {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticMissingField, "setup.mode", "setup.mode is required")}
	}
	switch *setup.Mode {
	case rootletinstance.SetupManaged:
		for path, present := range map[string]bool{
			"setup.unix": setup.Unix != nil, "setup.windows": setup.Windows != nil,
			"setup.args": setup.Args != nil, "setup.timeout_seconds": setup.TimeoutSeconds != nil,
		} {
			if present {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInactiveField, path, path+" is not valid for managed setup"))
			}
		}
		if setup.Installer != nil {
			if diagnostic := pathDiagnostic(*setup.Installer, "setup.installer"); diagnostic != nil {
				diagnostics = append(diagnostics, *diagnostic)
			}
		}
	case rootletinstance.SetupHook:
		if setup.Installer != nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInactiveField, "setup.installer", "setup.installer is not valid for Hook setup"))
		}
		if setup.Unix == nil && setup.Windows == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "setup", "Hook setup requires at least one platform target"))
		}
		for path, value := range map[string]*string{"setup.unix": setup.Unix, "setup.windows": setup.Windows} {
			if value != nil {
				if diagnostic := pathDiagnostic(*value, path); diagnostic != nil {
					diagnostics = append(diagnostics, *diagnostic)
				}
			}
		}
		if setup.TimeoutSeconds == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "setup.timeout_seconds", "Hook setup requires timeout_seconds"))
		} else if *setup.TimeoutSeconds <= 0 {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "setup.timeout_seconds", "timeout_seconds must be positive"))
		}
	case rootletinstance.SetupExternal:
		for path, present := range map[string]bool{
			"setup.installer": setup.Installer != nil, "setup.unix": setup.Unix != nil,
			"setup.windows": setup.Windows != nil, "setup.args": setup.Args != nil,
			"setup.timeout_seconds": setup.TimeoutSeconds != nil,
		} {
			if present {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInactiveField, path, path+" is not valid for external setup"))
			}
		}
	default:
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "setup.mode", "setup.mode must be managed, hook, or external"))
	}
	return diagnostics
}

func validateRawMinecraft(kind *string, setup *rawSetup, minecraft *rawMinecraft) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	managed := setup != nil && setup.Mode != nil && *setup.Mode == rootletinstance.SetupManaged
	minecraftKind := kind != nil && *kind == rootletinstance.KindMinecraftJava
	if managed && !minecraftKind {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnsupportedCombination, "setup.mode", "managed setup requires kind minecraft-java"))
	}
	if managed && minecraft == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "minecraft", "managed setup requires minecraft metadata"))
		return diagnostics
	}
	if minecraft == nil {
		return diagnostics
	}
	if !minecraftKind {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnsupportedCombination, "minecraft", "minecraft metadata requires kind minecraft-java"))
	}
	if managed && minecraft.Version == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "minecraft.version", "minecraft.version is required"))
	} else if minecraft.Version != nil && !isExactVersion(*minecraft.Version) {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "minecraft.version", "minecraft.version must be an exact non-empty version"))
	}
	if minecraft.Platform == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "minecraft.platform", "minecraft.platform is required"))
		return diagnostics
	}
	switch *minecraft.Platform {
	case "vanilla":
		if minecraft.PlatformVersion != nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "minecraft.platform_version", "vanilla forbids platform_version"))
		}
	case "fabric", "neoforge", "forge":
		if managed && minecraft.PlatformVersion == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "minecraft.platform_version", "the selected platform requires platform_version"))
		} else if !managed && (minecraft.Version == nil) != (minecraft.PlatformVersion == nil) {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "minecraft", "external non-vanilla version and platform_version must both be provided or both be omitted"))
		} else if minecraft.PlatformVersion != nil && !isExactVersion(*minecraft.PlatformVersion) {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "minecraft.platform_version", "platform_version must be an exact non-empty version"))
		}
	default:
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "minecraft.platform", "minecraft.platform must be vanilla, fabric, neoforge, or forge"))
	}
	return diagnostics
}

func validateRawProcess(kind *string, setup *rawSetup, process *rawProcess) []rootletinstance.Diagnostic {
	if process == nil {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticMissingField, "process", "process is required")}
	}
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	families := 0
	if process.Java != nil {
		families++
	}
	if process.Script != nil {
		families++
	}
	if process.Exec != nil {
		families++
	}
	if families == 0 {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingProcessFamily, "process", "exactly one process family table is required"))
	}
	if families > 1 {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMultipleProcessFamilies, "process", "only one of process.java, process.script, or process.exec may be present"))
	}
	managed := setup != nil && setup.Mode != nil && *setup.Mode == rootletinstance.SetupManaged
	if managed && process.Java == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnsupportedCombination, "process", "managed setup requires process.java"))
	}
	if kind != nil && *kind == rootletinstance.KindMinecraftJava && process.Java == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnsupportedCombination, "process", "kind minecraft-java requires process.java"))
	}
	if process.Java != nil {
		diagnostics = append(diagnostics, validateRawJava(process.Java, managed)...)
	}
	if process.Script != nil {
		diagnostics = append(diagnostics, validateRawScript(process.Script)...)
	}
	if process.Exec != nil {
		diagnostics = append(diagnostics, validateRawExec(process.Exec)...)
	}
	if process.Stop == nil {
		if kind == nil || *kind != rootletinstance.KindMinecraftJava || process.Java == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.stop", "process.stop is required"))
		}
	} else {
		diagnostics = append(diagnostics, validateRawStop(process.Stop)...)
	}
	return diagnostics
}

func validateRawJava(java *rawJava, managed bool) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if managed {
		for path, present := range map[string]bool{
			"process.java.mode": java.Mode != nil, "process.java.jar": java.Jar != nil,
			"process.java.unix_args_file":    java.UnixArgsFile != nil,
			"process.java.windows_args_file": java.WindowsArgsFile != nil,
		} {
			if present {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInactiveField, path, path+" is generated locally for managed setup"))
			}
		}
	} else if java.Mode == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.java.mode", "process.java.mode is required"))
	} else {
		switch *java.Mode {
		case rootletinstance.JavaModeJar:
			if java.Jar == nil {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.java.jar", "jar mode requires process.java.jar"))
			}
			if java.UnixArgsFile != nil || java.WindowsArgsFile != nil {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "process.java", "jar mode forbids argument-file targets"))
			}
		case rootletinstance.JavaModeArgfile:
			if java.UnixArgsFile == nil && java.WindowsArgsFile == nil {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.java", "argfile mode requires at least one platform argument file"))
			}
			if java.Jar != nil {
				diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "process.java.jar", "argfile mode forbids process.java.jar"))
			}
		default:
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.java.mode", "process.java.mode must be jar or argfile"))
		}
	}
	if java.MinimumVersion != nil && *java.MinimumVersion <= 0 {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.java.minimum_version", "minimum_version must be positive"))
	}
	initial, initialOK := validateHeapField(java.InitialHeap, "process.java.initial_heap", &diagnostics)
	maximum, maximumOK := validateHeapField(java.MaximumHeap, "process.java.maximum_heap", &diagnostics)
	if initialOK && maximumOK && initial > maximum {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.java.initial_heap", "initial_heap cannot exceed maximum_heap"))
	}
	for path, value := range map[string]*string{
		"process.java.jar": java.Jar, "process.java.unix_args_file": java.UnixArgsFile,
		"process.java.windows_args_file": java.WindowsArgsFile,
	} {
		if value != nil {
			if diagnostic := pathDiagnostic(*value, path); diagnostic != nil {
				diagnostics = append(diagnostics, *diagnostic)
			}
		}
	}
	return diagnostics
}

func validateRawScript(script *rawScript) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if script.Unix == nil && script.Windows == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.script", "process.script requires at least one platform target"))
	}
	for path, value := range map[string]*string{"process.script.unix": script.Unix, "process.script.windows": script.Windows} {
		if value != nil {
			if diagnostic := pathDiagnostic(*value, path); diagnostic != nil {
				diagnostics = append(diagnostics, *diagnostic)
			}
		}
	}
	return diagnostics
}

func validateRawExec(execProcess *rawExec) []rootletinstance.Diagnostic {
	if execProcess.Command == nil {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.exec.command", "process.exec.command is required")}
	}
	if *execProcess.Command == "" {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.exec.command", "process.exec.command must be non-empty")}
	}
	if strings.ContainsAny(*execProcess.Command, "/\\") || windowsDrivePath.MatchString(*execProcess.Command) {
		if diagnostic := pathDiagnostic(*execProcess.Command, "process.exec.command"); diagnostic != nil {
			return []rootletinstance.Diagnostic{*diagnostic}
		}
	} else if strings.IndexFunc(*execProcess.Command, unicode.IsSpace) >= 0 {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.exec.command", "process.exec.command must be one executable name or relative path, not a shell command string")}
	}
	return nil
}

func validateRawStop(stop *rawStop) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if stop.Method == nil {
		return []rootletinstance.Diagnostic{errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.stop.method", "process.stop.method is required")}
	}
	switch *stop.Method {
	case "stdin":
		if stop.Command == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.stop.command", "stdin stop requires a command"))
		} else if strings.TrimSpace(*stop.Command) == "" || strings.ContainsAny(*stop.Command, "\r\n") {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.stop.command", "stdin stop command must be non-empty and single-line"))
		}
		if stop.TimeoutSeconds == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.stop.timeout_seconds", "stdin stop requires timeout_seconds"))
		} else if *stop.TimeoutSeconds <= 0 {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.stop.timeout_seconds", "timeout_seconds must be positive"))
		}
	case "terminate":
		if stop.Command != nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "process.stop.command", "terminate stop forbids command"))
		}
		if stop.TimeoutSeconds == nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticMissingField, "process.stop.timeout_seconds", "terminate stop requires timeout_seconds"))
		} else if *stop.TimeoutSeconds <= 0 {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.stop.timeout_seconds", "timeout_seconds must be positive"))
		}
	case "kill":
		if stop.Command != nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "process.stop.command", "kill stop forbids command"))
		}
		if stop.TimeoutSeconds != nil {
			diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticConflictingFields, "process.stop.timeout_seconds", "kill stop forbids timeout_seconds"))
		}
	default:
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.stop.method", "process.stop.method must be stdin, terminate, or kill"))
	}
	return diagnostics
}

func normalizeRawInstance(raw rawInstanceDocument) rootletinstance.Definition {
	definition := rootletinstance.Definition{Name: copyPointer(raw.Name), Kind: valueOrZero(raw.Kind)}
	if raw.Minecraft != nil {
		definition.Minecraft = &rootletinstance.MinecraftMetadata{
			Version: valueOrZero(raw.Minecraft.Version), Platform: valueOrZero(raw.Minecraft.Platform),
			PlatformVersion: copyPointer(raw.Minecraft.PlatformVersion),
		}
	}
	definition.Setup = normalizeSetup(raw.Setup)
	definition.Process = normalizeProcess(raw)
	return definition
}

func normalizeSetup(raw *rawSetup) rootletinstance.Setup {
	setup := rootletinstance.Setup{Mode: valueOrZero(raw.Mode)}
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		setup.Managed = &rootletinstance.ManagedSetup{Installer: copyPointer(raw.Installer)}
	case rootletinstance.SetupHook:
		setup.Hook = &rootletinstance.HookSetup{
			Unix: copyPointer(raw.Unix), Windows: copyPointer(raw.Windows),
			Args: stringSlice(raw.Args), TimeoutSeconds: valueOrZero(raw.TimeoutSeconds),
		}
	case rootletinstance.SetupExternal:
		setup.External = &rootletinstance.ExternalSetup{}
	}
	return setup
}

func normalizeProcess(raw rawInstanceDocument) rootletinstance.Process {
	process := rootletinstance.Process{}
	if raw.Process.Java != nil {
		java := raw.Process.Java
		process.Family = rootletinstance.FamilyJava
		process.Java = &rootletinstance.JavaProcess{
			Mode: valueOrZero(java.Mode), MinimumVersion: copyPointer(java.MinimumVersion),
			InitialHeap: copyPointer(java.InitialHeap), MaximumHeap: copyPointer(java.MaximumHeap),
			JVMArgs: stringSlice(java.JVMArgs), Jar: copyPointer(java.Jar),
			UnixArgsFile: copyPointer(java.UnixArgsFile), WindowsArgsFile: copyPointer(java.WindowsArgsFile),
			Args: stringSlice(java.Args),
		}
	}
	if raw.Process.Script != nil {
		process.Family = rootletinstance.FamilyScript
		process.Script = &rootletinstance.ScriptProcess{
			Unix: copyPointer(raw.Process.Script.Unix), Windows: copyPointer(raw.Process.Script.Windows), Args: stringSlice(raw.Process.Script.Args),
		}
	}
	if raw.Process.Exec != nil {
		process.Family = rootletinstance.FamilyExec
		process.Exec = &rootletinstance.ExecProcess{Command: valueOrZero(raw.Process.Exec.Command), Args: stringSlice(raw.Process.Exec.Args)}
	}
	if raw.Process.Stop == nil && raw.Kind != nil && *raw.Kind == rootletinstance.KindMinecraftJava && raw.Process.Java != nil {
		command, timeout := "stop", 30
		process.Stop = rootletinstance.StopPolicy{Method: "stdin", Command: &command, TimeoutSeconds: &timeout}
	} else if raw.Process.Stop != nil {
		process.Stop = rootletinstance.StopPolicy{
			Method: valueOrZero(raw.Process.Stop.Method), Command: copyPointer(raw.Process.Stop.Command), TimeoutSeconds: copyPointer(raw.Process.Stop.TimeoutSeconds),
		}
	}
	return process
}

func validateDefinition(definition rootletinstance.Definition) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	if definition.Setup.Hook != nil && definition.Setup.Hook.Args == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "setup.args", "normalized Hook args must be an array"))
	}
	if definition.Process.Java != nil && (definition.Process.Java.JVMArgs == nil || definition.Process.Java.Args == nil) {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.java", "normalized Java args arrays must be non-null"))
	}
	if definition.Process.Script != nil && definition.Process.Script.Args == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.script.args", "normalized process.script.args must be an array"))
	}
	if definition.Process.Exec != nil && definition.Process.Exec.Args == nil {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process.exec.args", "normalized process.exec.args must be an array"))
	}
	if countSetupObjects(definition.Setup) != 1 || activeSetupObjectMissing(definition.Setup) {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "setup", "normalized setup must contain exactly its active mode object"))
	}
	if countProcessObjects(definition.Process) != 1 || activeProcessObjectMissing(definition.Process) {
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, "process", "normalized process must contain exactly its active family object"))
	}
	if len(diagnostics) > 0 {
		return diagnostics
	}
	raw := rawFromDefinition(definition)
	return append(diagnostics, validateRawInstance(raw)...)
}

func rawFromDefinition(definition rootletinstance.Definition) rawInstanceDocument {
	raw := rawInstanceDocument{
		SchemaVersion: pointer(InstanceSchemaVersion), Kind: pointer(definition.Kind), Name: definition.Name,
		Setup: rawSetupFrom(definition.Setup), Minecraft: rawMinecraftFrom(definition.Minecraft),
		Process: &rawProcess{Stop: &rawStop{Method: pointer(definition.Process.Stop.Method), Command: definition.Process.Stop.Command, TimeoutSeconds: definition.Process.Stop.TimeoutSeconds}},
	}
	switch definition.Process.Family {
	case rootletinstance.FamilyJava:
		java := definition.Process.Java
		raw.Process.Java = &rawJava{
			MinimumVersion: java.MinimumVersion, InitialHeap: java.InitialHeap, MaximumHeap: java.MaximumHeap,
			JVMArgs: &java.JVMArgs, Args: &java.Args, Jar: java.Jar, UnixArgsFile: java.UnixArgsFile, WindowsArgsFile: java.WindowsArgsFile,
		}
		if java.Mode != "" {
			raw.Process.Java.Mode = pointer(java.Mode)
		}
	case rootletinstance.FamilyScript:
		script := definition.Process.Script
		raw.Process.Script = &rawScript{Unix: script.Unix, Windows: script.Windows, Args: &script.Args}
	case rootletinstance.FamilyExec:
		execProcess := definition.Process.Exec
		raw.Process.Exec = &rawExec{Command: pointer(execProcess.Command), Args: &execProcess.Args}
	}
	return raw
}

func rawSetupFrom(setup rootletinstance.Setup) *rawSetup {
	raw := &rawSetup{Mode: pointer(setup.Mode)}
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		raw.Installer = setup.Managed.Installer
	case rootletinstance.SetupHook:
		raw.Unix, raw.Windows = setup.Hook.Unix, setup.Hook.Windows
		raw.Args, raw.TimeoutSeconds = &setup.Hook.Args, pointer(setup.Hook.TimeoutSeconds)
	}
	return raw
}

func rawMinecraftFrom(metadata *rootletinstance.MinecraftMetadata) *rawMinecraft {
	if metadata == nil {
		return nil
	}
	var version *string
	if metadata.Version != "" {
		version = pointer(metadata.Version)
	}
	return &rawMinecraft{Version: version, Platform: pointer(metadata.Platform), PlatformVersion: metadata.PlatformVersion}
}

type writableInstanceDocument struct {
	SchemaVersion int                `toml:"schema_version"`
	Kind          string             `toml:"kind"`
	Name          *string            `toml:"name,omitempty"`
	Setup         writableSetup      `toml:"setup"`
	Minecraft     *writableMinecraft `toml:"minecraft,omitempty"`
	Process       writableProcess    `toml:"process"`
}

type writableSetup struct {
	Mode           string    `toml:"mode"`
	Installer      *string   `toml:"installer,omitempty"`
	Unix           *string   `toml:"unix,omitempty"`
	Windows        *string   `toml:"windows,omitempty"`
	Args           *[]string `toml:"args,omitempty"`
	TimeoutSeconds *int      `toml:"timeout_seconds,omitempty"`
}

type writableMinecraft struct {
	Version         string  `toml:"version,omitempty"`
	Platform        string  `toml:"platform"`
	PlatformVersion *string `toml:"platform_version,omitempty"`
}

type writableProcess struct {
	Java   *writableJava   `toml:"java,omitempty"`
	Script *writableScript `toml:"script,omitempty"`
	Exec   *writableExec   `toml:"exec,omitempty"`
	Stop   writableStop    `toml:"stop"`
}

type writableJava struct {
	Mode            *string  `toml:"mode,omitempty"`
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

func writableSetupFrom(setup rootletinstance.Setup) writableSetup {
	writable := writableSetup{Mode: setup.Mode}
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		writable.Installer = setup.Managed.Installer
	case rootletinstance.SetupHook:
		writable.Unix, writable.Windows = setup.Hook.Unix, setup.Hook.Windows
		writable.Args, writable.TimeoutSeconds = &setup.Hook.Args, pointer(setup.Hook.TimeoutSeconds)
	}
	return writable
}

func writableMinecraftFrom(metadata *rootletinstance.MinecraftMetadata) *writableMinecraft {
	if metadata == nil {
		return nil
	}
	return &writableMinecraft{Version: metadata.Version, Platform: metadata.Platform, PlatformVersion: metadata.PlatformVersion}
}

func writableProcessFrom(process rootletinstance.Process) writableProcess {
	writable := writableProcess{Stop: writableStop{Method: process.Stop.Method, Command: process.Stop.Command, TimeoutSeconds: process.Stop.TimeoutSeconds}}
	switch process.Family {
	case rootletinstance.FamilyJava:
		java := process.Java
		writable.Java = &writableJava{
			MinimumVersion: java.MinimumVersion, InitialHeap: java.InitialHeap, MaximumHeap: java.MaximumHeap,
			JVMArgs: java.JVMArgs, Jar: java.Jar, UnixArgsFile: java.UnixArgsFile, WindowsArgsFile: java.WindowsArgsFile, Args: java.Args,
		}
		if java.Mode != "" {
			writable.Java.Mode = pointer(java.Mode)
		}
	case rootletinstance.FamilyScript:
		writable.Script = &writableScript{Unix: process.Script.Unix, Windows: process.Script.Windows, Args: process.Script.Args}
	case rootletinstance.FamilyExec:
		writable.Exec = &writableExec{Command: process.Exec.Command, Args: process.Exec.Args}
	}
	return writable
}

func validatePortablePath(value string) error {
	if !utf8.ValidString(value) {
		return errors.New("path must be valid UTF-8")
	}
	if value == "" {
		return errors.New("path must be non-empty")
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || windowsDrivePath.MatchString(value) {
		return errors.New("path must be relative to the instance root")
	}
	if strings.Contains(value, "\\") {
		return errors.New("path must use forward slashes")
	}
	if strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return errors.New("path must already be canonical")
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return errors.New("path must not contain empty, dot, or parent segments")
		}
	}
	return nil
}

func pathDiagnostic(value, path string) *rootletinstance.Diagnostic {
	if err := validatePortablePath(value); err != nil {
		diagnostic := errorDiagnostic(rootletinstance.DiagnosticInvalidPath, path, err.Error())
		return &diagnostic
	}
	return nil
}

func validateHeapField(value *string, path string, diagnostics *[]rootletinstance.Diagnostic) (uint64, bool) {
	if value == nil {
		return 0, false
	}
	match := heapPattern.FindStringSubmatch(*value)
	if match == nil {
		*diagnostics = append(*diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, path, "heap must be a positive integer followed by K, M, or G"))
		return 0, false
	}
	amount, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil {
		*diagnostics = append(*diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, path, "heap value is too large"))
		return 0, false
	}
	shift := uint(10)
	if match[2] == "M" {
		shift = 20
	} else if match[2] == "G" {
		shift = 30
	}
	if amount > ^uint64(0)>>shift {
		*diagnostics = append(*diagnostics, errorDiagnostic(rootletinstance.DiagnosticInvalidValue, path, "heap value is too large"))
		return 0, false
	}
	return amount << shift, true
}

func syntaxDiagnostic(err error) rootletinstance.Diagnostic {
	path := "$"
	var parseError toml.ParseError
	if errors.As(err, &parseError) && parseError.LastKey != "" {
		path = parseError.LastKey
	}
	return errorDiagnostic(rootletinstance.DiagnosticSyntaxError, path, err.Error())
}

func validateInstanceFieldTypes(document map[string]any) []rootletinstance.Diagnostic {
	diagnostics := make([]rootletinstance.Diagnostic, 0)
	validateIntegerField(document, "schema_version", "schema_version", &diagnostics)
	validateStringField(document, "kind", "kind", &diagnostics)
	validateStringField(document, "name", "name", &diagnostics)
	setup := validateTableField(document, "setup", "setup", &diagnostics)
	if setup != nil {
		validateStringField(setup, "mode", "setup.mode", &diagnostics)
		validateStringField(setup, "installer", "setup.installer", &diagnostics)
		validateStringField(setup, "unix", "setup.unix", &diagnostics)
		validateStringField(setup, "windows", "setup.windows", &diagnostics)
		validateStringArrayField(setup, "args", "setup.args", &diagnostics)
		validateIntegerField(setup, "timeout_seconds", "setup.timeout_seconds", &diagnostics)
	}
	minecraft := validateTableField(document, "minecraft", "minecraft", &diagnostics)
	if minecraft != nil {
		validateStringField(minecraft, "version", "minecraft.version", &diagnostics)
		validateStringField(minecraft, "platform", "minecraft.platform", &diagnostics)
		validateStringField(minecraft, "platform_version", "minecraft.platform_version", &diagnostics)
	}
	process := validateTableField(document, "process", "process", &diagnostics)
	if process == nil {
		return diagnostics
	}
	java := validateTableField(process, "java", "process.java", &diagnostics)
	if java != nil {
		validateStringField(java, "mode", "process.java.mode", &diagnostics)
		validateIntegerField(java, "minimum_version", "process.java.minimum_version", &diagnostics)
		validateStringField(java, "initial_heap", "process.java.initial_heap", &diagnostics)
		validateStringField(java, "maximum_heap", "process.java.maximum_heap", &diagnostics)
		validateStringArrayField(java, "jvm_args", "process.java.jvm_args", &diagnostics)
		validateStringField(java, "jar", "process.java.jar", &diagnostics)
		validateStringField(java, "unix_args_file", "process.java.unix_args_file", &diagnostics)
		validateStringField(java, "windows_args_file", "process.java.windows_args_file", &diagnostics)
		validateStringArrayField(java, "args", "process.java.args", &diagnostics)
	}
	script := validateTableField(process, "script", "process.script", &diagnostics)
	if script != nil {
		validateStringField(script, "unix", "process.script.unix", &diagnostics)
		validateStringField(script, "windows", "process.script.windows", &diagnostics)
		validateStringArrayField(script, "args", "process.script.args", &diagnostics)
	}
	execProcess := validateTableField(process, "exec", "process.exec", &diagnostics)
	if execProcess != nil {
		validateStringField(execProcess, "command", "process.exec.command", &diagnostics)
		validateStringArrayField(execProcess, "args", "process.exec.args", &diagnostics)
	}
	stop := validateTableField(process, "stop", "process.stop", &diagnostics)
	if stop != nil {
		validateStringField(stop, "method", "process.stop.method", &diagnostics)
		validateStringField(stop, "command", "process.stop.command", &diagnostics)
		validateIntegerField(stop, "timeout_seconds", "process.stop.timeout_seconds", &diagnostics)
	}
	return diagnostics
}

func validateTableField(parent map[string]any, key, path string, diagnostics *[]rootletinstance.Diagnostic) map[string]any {
	value, exists := parent[key]
	if !exists {
		return nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		*diagnostics = append(*diagnostics, fieldTypeDiagnostic(path, "table"))
		return nil
	}
	return table
}

func validateStringField(parent map[string]any, key, path string, diagnostics *[]rootletinstance.Diagnostic) {
	if value, exists := parent[key]; exists {
		if _, ok := value.(string); !ok {
			*diagnostics = append(*diagnostics, fieldTypeDiagnostic(path, "string"))
		}
	}
}

func validateIntegerField(parent map[string]any, key, path string, diagnostics *[]rootletinstance.Diagnostic) {
	if value, exists := parent[key]; exists {
		if _, ok := value.(int64); !ok {
			*diagnostics = append(*diagnostics, fieldTypeDiagnostic(path, "integer"))
		}
	}
}

func validateStringArrayField(parent map[string]any, key, path string, diagnostics *[]rootletinstance.Diagnostic) {
	value, exists := parent[key]
	if !exists {
		return
	}
	if _, ok := value.([]string); ok {
		return
	}
	array, ok := value.([]any)
	if !ok {
		*diagnostics = append(*diagnostics, fieldTypeDiagnostic(path, "array of strings"))
		return
	}
	for _, item := range array {
		if _, ok := item.(string); !ok {
			*diagnostics = append(*diagnostics, fieldTypeDiagnostic(path, "array of strings"))
			return
		}
	}
}

func fieldTypeDiagnostic(path, expected string) rootletinstance.Diagnostic {
	return errorDiagnostic(rootletinstance.DiagnosticInvalidFieldType, path, path+" must be a "+expected)
}

func unknownFieldDiagnostics(metadata toml.MetaData) []rootletinstance.Diagnostic {
	keys := metadata.Undecoded()
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	diagnostics := make([]rootletinstance.Diagnostic, 0, len(keys))
	for _, key := range keys {
		path := key.String()
		diagnostics = append(diagnostics, errorDiagnostic(rootletinstance.DiagnosticUnknownField, path, path+" is not recognized"))
	}
	return diagnostics
}

func errorDiagnostic(code, path, message string) rootletinstance.Diagnostic {
	return rootletinstance.Diagnostic{Severity: rootletinstance.SeverityError, Code: code, Path: path, Message: message}
}

func hasDiagnosticErrors(diagnostics []rootletinstance.Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.IsError() {
			return true
		}
	}
	return false
}

func sortDiagnostics(diagnostics []rootletinstance.Diagnostic) {
	sort.SliceStable(diagnostics, func(i, j int) bool {
		if diagnostics[i].Path != diagnostics[j].Path {
			return diagnostics[i].Path < diagnostics[j].Path
		}
		if diagnostics[i].Severity != diagnostics[j].Severity {
			return diagnostics[i].Severity < diagnostics[j].Severity
		}
		return diagnostics[i].Code < diagnostics[j].Code
	})
}

func countSetupObjects(setup rootletinstance.Setup) int {
	count := 0
	if setup.Managed != nil {
		count++
	}
	if setup.Hook != nil {
		count++
	}
	if setup.External != nil {
		count++
	}
	return count
}

func activeSetupObjectMissing(setup rootletinstance.Setup) bool {
	switch setup.Mode {
	case rootletinstance.SetupManaged:
		return setup.Managed == nil
	case rootletinstance.SetupHook:
		return setup.Hook == nil
	case rootletinstance.SetupExternal:
		return setup.External == nil
	default:
		return true
	}
}

func countProcessObjects(process rootletinstance.Process) int {
	count := 0
	if process.Java != nil {
		count++
	}
	if process.Script != nil {
		count++
	}
	if process.Exec != nil {
		count++
	}
	return count
}

func activeProcessObjectMissing(process rootletinstance.Process) bool {
	switch process.Family {
	case rootletinstance.FamilyJava:
		return process.Java == nil
	case rootletinstance.FamilyScript:
		return process.Script == nil
	case rootletinstance.FamilyExec:
		return process.Exec == nil
	default:
		return true
	}
}

func isExactVersion(value string) bool {
	trimmed := strings.TrimSpace(value)
	if !exactVersionPattern.MatchString(trimmed) {
		return false
	}
	for _, segment := range strings.FieldsFunc(trimmed, func(value rune) bool {
		return value == '.' || value == '-' || value == '_' || value == '+'
	}) {
		if strings.EqualFold(segment, "x") {
			return false
		}
	}
	return true
}

func stringSlice(value *[]string) []string {
	if value == nil {
		return []string{}
	}
	return append([]string{}, (*value)...)
}

func copyPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func valueOrZero[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}

func pointer[T any](value T) *T { return &value }
