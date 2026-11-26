package server

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var commonKindPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var heapPattern = regexp.MustCompile(`^[1-9][0-9]*[KMG]$`)

// ValidateEnvelope checks shared execution data after provider defaults. It does
// not inspect game config, contact providers or access the filesystem.
func ValidateEnvelope(definition DefinitionEnvelope) []Diagnostic {
	diagnostics := []Diagnostic{}
	invalid := func(path, message string) {
		diagnostics = append(diagnostics, Diagnostic{Severity: SeverityError, Code: DiagnosticInvalidValue, Path: path, Message: message})
	}
	if !commonKindPattern.MatchString(definition.Kind) {
		invalid("kind", "Kind must be lowercase kebab-case.")
	}
	for _, reserved := range []string{"schema_version", "kind", "name", "setup", "process"} {
		if definition.Kind == reserved {
			invalid("kind", "Kind conflicts with a common root field.")
		}
	}
	if definition.Name != nil && strings.TrimSpace(*definition.Name) == "" {
		invalid("name", "Name cannot be empty.")
	}
	setup := definition.Setup
	active := 0
	if setup.Managed != nil {
		active++
	}
	if setup.Hook != nil {
		active++
	}
	if setup.External != nil {
		active++
	}
	if active != 1 {
		invalid("setup", "Exactly one setup mode is required.")
	}
	path := func(value, field string) {
		if !CanonicalPath(value) {
			invalid(field, "Path must be canonical and root-relative.")
		}
	}
	args := func(values []string, field string) {
		if values == nil {
			invalid(field, "An argument array is required.")
		}
		for _, value := range values {
			if !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
				invalid(field, "Arguments must be valid UTF-8 without null bytes.")
			}
		}
	}
	switch setup.Mode {
	case SetupManaged:
		if setup.Managed == nil {
			invalid("setup.managed", "Managed setup is required.")
		} else if setup.Managed.Installer != nil {
			path(*setup.Managed.Installer, "setup.managed.installer")
		}
	case SetupHook:
		if setup.Hook == nil {
			invalid("setup.hook", "Hook setup is required.")
		} else {
			if setup.Hook.Unix == nil && setup.Hook.Windows == nil {
				invalid("setup.hook", "At least one hook target is required.")
			}
			if setup.Hook.Unix != nil {
				path(*setup.Hook.Unix, "setup.hook.unix")
			}
			if setup.Hook.Windows != nil {
				path(*setup.Hook.Windows, "setup.hook.windows")
			}
			args(setup.Hook.Args, "setup.hook.args")
			if setup.Hook.TimeoutSeconds < 1 || setup.Hook.TimeoutSeconds > 86400 {
				invalid("setup.hook.timeoutSeconds", "Hook timeout must be between 1 and 86400 seconds.")
			}
		}
	case SetupExternal:
		if setup.External == nil {
			invalid("setup.external", "External setup is required.")
		}
	default:
		invalid("setup.mode", "Unsupported setup mode.")
	}
	process := definition.Process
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
	if families != 1 {
		invalid("process", "Exactly one process family is required.")
	}
	switch process.Family {
	case FamilyJava:
		if process.Java == nil {
			invalid("process.java", "Java process is required.")
			break
		}
		java := process.Java
		args(java.JVMArgs, "process.java.jvmArgs")
		args(java.Args, "process.java.args")
		if java.MinimumVersion != nil && *java.MinimumVersion < 1 {
			invalid("process.java.minimumVersion", "Java minimum version must be positive.")
		}
		for field, value := range map[string]*string{"initialHeap": java.InitialHeap, "maximumHeap": java.MaximumHeap} {
			if value != nil {
				if _, valid := memorySize(*value); !valid {
					invalid("process.java."+field, "Memory must use a representable positive integer with K, M or G suffix.")
				}
			}
		}
		if java.InitialHeap != nil && java.MaximumHeap != nil {
			initial, initialOK := memorySize(*java.InitialHeap)
			maximum, maximumOK := memorySize(*java.MaximumHeap)
			if initialOK && maximumOK && initial > maximum {
				invalid("process.java.maximumHeap", "Maximum memory cannot be lower than initial memory.")
			}
		}
		if setup.Mode != SetupManaged {
			switch java.Mode {
			case JavaModeJar:
				if java.Jar == nil || java.UnixArgsFile != nil || java.WindowsArgsFile != nil {
					invalid("process.java", "Jar mode requires only a jar target.")
				} else {
					path(*java.Jar, "process.java.jar")
				}
			case JavaModeArgfile:
				if java.Jar != nil || (java.UnixArgsFile == nil && java.WindowsArgsFile == nil) {
					invalid("process.java", "Argument-file mode requires platform argument files.")
				}
				if java.UnixArgsFile != nil {
					path(*java.UnixArgsFile, "process.java.unixArgsFile")
				}
				if java.WindowsArgsFile != nil {
					path(*java.WindowsArgsFile, "process.java.windowsArgsFile")
				}
			default:
				invalid("process.java.mode", "Unsupported Java launch mode.")
			}
		} else if java.Mode != "" || java.Jar != nil || java.UnixArgsFile != nil || java.WindowsArgsFile != nil {
			invalid("process.java", "Managed setup owns its generated launch target.")
		}
	case FamilyScript:
		if process.Script == nil {
			invalid("process.script", "Script process is required.")
			break
		}
		if process.Script.Unix == nil && process.Script.Windows == nil {
			invalid("process.script", "At least one script target is required.")
		}
		if process.Script.Unix != nil {
			path(*process.Script.Unix, "process.script.unix")
		}
		if process.Script.Windows != nil {
			path(*process.Script.Windows, "process.script.windows")
		}
		args(process.Script.Args, "process.script.args")
	case FamilyExec:
		if process.Exec == nil {
			invalid("process.exec", "Executable process is required.")
			break
		}
		command := process.Exec.Command
		if strings.TrimSpace(command) == "" || strings.ContainsAny(command, "\\\x00\r\n") {
			invalid("process.exec.command", "Invalid executable command.")
		} else if strings.Contains(command, "/") {
			path(command, "process.exec.command")
		}
		args(process.Exec.Args, "process.exec.args")
	default:
		invalid("process.family", "Unsupported process family.")
	}
	stop := process.Stop
	switch stop.Method {
	case "stdin":
		if stop.Command == nil || strings.TrimSpace(*stop.Command) == "" || strings.ContainsAny(*stop.Command, "\x00\r\n") {
			invalid("process.stop.command", "A single-line stop command is required.")
		}
		if stop.TimeoutSeconds == nil || *stop.TimeoutSeconds < 1 {
			invalid("process.stop.timeoutSeconds", "A valid stop timeout is required.")
		}
	case "terminate":
		if stop.Command != nil {
			invalid("process.stop.command", "Terminate does not accept a command.")
		}
		if stop.TimeoutSeconds == nil || *stop.TimeoutSeconds < 1 {
			invalid("process.stop.timeoutSeconds", "A valid stop timeout is required.")
		}
	case "kill":
		if stop.Command != nil || stop.TimeoutSeconds != nil {
			invalid("process.stop", "Kill does not accept command or timeout.")
		}
	default:
		invalid("process.stop.method", "A supported stop policy is required.")
	}
	return diagnostics
}

func CanonicalPath(value string) bool {
	if value == "" || !utf8.ValidString(value) || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func memorySize(value string) (uint64, bool) {
	if !heapPattern.MatchString(value) {
		return 0, false
	}
	size, err := strconv.ParseUint(value[:len(value)-1], 10, 64)
	if err != nil {
		return 0, false
	}
	shift := uint(10)
	switch value[len(value)-1] {
	case 'M':
		shift = 20
	case 'G':
		shift = 30
	}
	if size > (^uint64(0) >> shift) {
		return 0, false
	}
	return size << shift, true
}
