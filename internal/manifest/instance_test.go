package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

func TestDeclarationFixtures(t *testing.T) {
	for _, name := range []string{"external-exec.toml", "hook-script.toml", "managed-minecraft.toml"} {
		data, err := os.ReadFile(filepath.Join("testdata", "valid", name))
		if err != nil {
			t.Fatal(err)
		}
		if result := ParseInstance(data); !result.Valid() {
			t.Fatalf("%s diagnostics = %#v", name, result.Diagnostics)
		}
	}
	invalid, err := os.ReadFile(filepath.Join("testdata", "invalid", "unknown-field.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if result := ParseInstance(invalid); result.Valid() || !hasDiagnostic(result.Diagnostics, rootletinstance.DiagnosticUnknownField, "future") {
		t.Fatalf("unknown-field diagnostics = %#v", result.Diagnostics)
	}
	for _, name := range []string{"external-exec.toml", "hook-script.toml", "managed-minecraft.toml"} {
		source, err := os.ReadFile(filepath.Join("testdata", "export", name))
		if err != nil {
			t.Fatal(err)
		}
		parsed := ParseInstance(source)
		if !parsed.Valid() {
			t.Fatalf("%s export diagnostics = %#v", name, parsed.Diagnostics)
		}
		exported, err := ExportInstance(*parsed.Definition)
		if err != nil {
			t.Fatal(err)
		}
		if string(exported) != string(source) {
			t.Fatalf("%s export fixture is not canonical:\n%s", name, exported)
		}
	}
}

func TestParseManagedMinecraftDefaultsAndCanonicalExport(t *testing.T) {
	source := `schema_version = 1
kind = "minecraft-java"
name = "Example Pack"

[setup]
mode = "managed"
installer = "installers/neoforge.jar"

[minecraft]
version = "1.21.1"
platform = "neoforge"
platform_version = "21.1.207"

[process.java]
minimum_version = 21
maximum_heap = "4G"
`
	result := ParseInstance([]byte(source))
	if !result.Valid() {
		t.Fatalf("ParseInstance() diagnostics = %#v", result.Diagnostics)
	}
	definition := *result.Definition
	if definition.Setup.Mode != rootletinstance.SetupManaged || definition.Setup.Managed == nil {
		t.Fatalf("setup = %#v", definition.Setup)
	}
	if definition.Process.Java == nil || definition.Process.Java.Mode != "" || definition.Process.Java.Args == nil || definition.Process.Java.JVMArgs == nil {
		t.Fatalf("java = %#v", definition.Process.Java)
	}
	if definition.Process.Stop.Method != "stdin" || valueOf(definition.Process.Stop.Command) != "stop" || valueOf(definition.Process.Stop.TimeoutSeconds) != 30 {
		t.Fatalf("stop = %#v", definition.Process.Stop)
	}

	first, err := ExportInstance(definition)
	if err != nil {
		t.Fatalf("ExportInstance() error = %v", err)
	}
	content := string(first)
	for _, expected := range []string{
		`schema_version = 1`, `kind = "minecraft-java"`, `jvm_args = []`, `args = []`,
		`method = "stdin"`, `command = "stop"`, `timeout_seconds = 30`,
	} {
		if !strings.Contains(content, expected) {
			t.Fatalf("canonical output missing %q:\n%s", expected, content)
		}
	}
	if strings.Contains(content, "unix_args_file") || strings.Contains(content, "formatVersion") {
		t.Fatalf("canonical output leaks local/generated state:\n%s", content)
	}
	secondResult := ParseInstance(first)
	if !secondResult.Valid() {
		t.Fatalf("canonical parse diagnostics = %#v", secondResult.Diagnostics)
	}
	second, err := ExportInstance(*secondResult.Definition)
	if err != nil {
		t.Fatalf("second ExportInstance() error = %v", err)
	}
	if string(second) != content {
		t.Fatalf("canonical export is not idempotent:\nfirst:\n%s\nsecond:\n%s", content, second)
	}
}

func TestParseValidSetupAndProcessMatrix(t *testing.T) {
	tests := map[string]string{
		"hook java jar": `schema_version=1
kind="minecraft-java"
[setup]
mode="hook"
unix="setup.sh"
args=[]
timeout_seconds=10
[process.java]
mode="jar"
jar="server.jar"
jvm_args=[]
args=[]
`,
		"hook script": `schema_version=1
kind="generic-server"
[setup]
mode="hook"
unix="prepare.sh"
timeout_seconds=10
[process.script]
unix="run.sh"
args=["--foreground"]
[process.stop]
method="kill"
`,
		"hook exec": `schema_version=1
kind="generic-server"
[setup]
mode="hook"
windows="prepare.bat"
timeout_seconds=10
[process.exec]
command="bin/server"
args=[]
[process.stop]
method="terminate"
timeout_seconds=5
`,
		"external java argfile": `schema_version=1
kind="generic-java"
[setup]
mode="external"
[process.java]
mode="argfile"
unix_args_file="run/unix_args.txt"
jvm_args=[]
args=[]
[process.stop]
method="kill"
`,
		"external Minecraft JAR with platform only": `schema_version=1
kind="minecraft-java"
[setup]
mode="external"
[minecraft]
platform="fabric"
[process.java]
mode="jar"
jar="server.jar"
minimum_version=21
jvm_args=[]
args=[]
`,
		"external script": `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.script]
unix="run.sh"
args=[]
[process.stop]
method="kill"
`,
		"external exec": `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=["--port", "25565"]
[process.stop]
method="kill"
`,
		"external exec path with spaces": `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="bin/my server"
args=[]
[process.stop]
method="kill"
`,
	}
	for name, source := range tests {
		t.Run(name, func(t *testing.T) {
			result := ParseInstance([]byte(source))
			if !result.Valid() {
				t.Fatalf("diagnostics = %#v", result.Diagnostics)
			}
		})
	}
}

func TestExternalMinecraftPlatformOnlyCanonicalExport(t *testing.T) {
	result := ParseInstance([]byte(`schema_version=1
kind="minecraft-java"
[setup]
mode="external"
[minecraft]
platform="fabric"
[process.java]
mode="jar"
jar="server.jar"
minimum_version=21
jvm_args=[]
args=[]
`))
	if !result.Valid() || result.Definition == nil || result.Definition.Minecraft == nil {
		t.Fatalf("platform-only diagnostics = %#v", result.Diagnostics)
	}
	if result.Definition.Minecraft.Version != "" || result.Definition.Minecraft.Platform != "fabric" || result.Definition.Minecraft.PlatformVersion != nil {
		t.Fatalf("metadata = %#v", result.Definition.Minecraft)
	}
	exported, err := ExportInstance(*result.Definition)
	if err != nil {
		t.Fatal(err)
	}
	content := string(exported)
	if strings.Contains(content, "\n  version =") || !strings.Contains(content, "platform = \"fabric\"") {
		t.Fatalf("platform-only export =\n%s", content)
	}
	if reparsed := ParseInstance(exported); !reparsed.Valid() || reparsed.Definition == nil || reparsed.Definition.Minecraft == nil || reparsed.Definition.Minecraft.Version != "" {
		t.Fatalf("reparsed platform-only definition = %#v, diagnostics = %#v", reparsed.Definition, reparsed.Diagnostics)
	}
}

func TestParseInvalidContractCases(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   string
		path   string
	}{
		{"old grammar", `schema_version=1
kind="generic-server"
[process.exec]
command="server"
[process.stop]
method="kill"
`, rootletinstance.DiagnosticMissingField, "setup"},
		{"unknown fatal", `schema_version=1
kind="generic-server"
surprise=true
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticUnknownField, "surprise"},
		{"managed authored target", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="1.21.1"
platform="vanilla"
[process.java]
mode="jar"
jar="server.jar"
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticInactiveField, "process.java.mode"},
		{"managed script", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="1.21.1"
platform="vanilla"
[process.script]
unix="run.sh"
args=[]
`, rootletinstance.DiagnosticUnsupportedCombination, "process"},
		{"dynamic version", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="latest"
platform="vanilla"
[process.java]
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticInvalidValue, "minecraft.version"},
		{"wildcard version", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="1.21.x"
platform="vanilla"
[process.java]
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticInvalidValue, "minecraft.version"},
		{"managed missing version", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
platform="vanilla"
[process.java]
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticMissingField, "minecraft.version"},
		{"vanilla loader version", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft]
version="1.21.1"
platform="vanilla"
platform_version="1"
[process.java]
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticConflictingFields, "minecraft.platform_version"},
		{"external partial loader metadata", `schema_version=1
kind="minecraft-java"
[setup]
mode="external"
[minecraft]
version="1.20.1"
platform="fabric"
[process.java]
mode="jar"
minimum_version=17
jar="server.jar"
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticConflictingFields, "minecraft"},
		{"working directory removed", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process]
working_directory="server"
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticUnknownField, "process.working_directory"},
		{"parent path", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="../server"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInvalidPath, "process.exec.command"},
		{"missing generic stop", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
`, rootletinstance.DiagnosticMissingField, "process.stop"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := ParseInstance([]byte(test.source))
			if result.Valid() || !hasDiagnostic(result.Diagnostics, test.code, test.path) {
				t.Fatalf("diagnostics = %#v; want %s at %s", result.Diagnostics, test.code, test.path)
			}
		})
	}
}

func TestParseValidationMatrixCoverage(t *testing.T) {
	tests := []struct {
		name, source, code, path string
	}{
		{"wrong field type", "schema_version=1\nkind=42\n", rootletinstance.DiagnosticInvalidFieldType, "kind"},
		{"managed inactive Hook field", `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
unix="setup.sh"
[minecraft]
version="1.21.1"
platform="vanilla"
[process.java]
args=[]
jvm_args=[]
`, rootletinstance.DiagnosticInactiveField, "setup.unix"},
		{"Hook inactive installer", `schema_version=1
kind="generic-server"
[setup]
mode="hook"
installer="installer.jar"
unix="setup.sh"
args=[]
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInactiveField, "setup.installer"},
		{"external inactive timeout", `schema_version=1
kind="generic-server"
[setup]
mode="external"
timeout_seconds=60
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInactiveField, "setup.timeout_seconds"},
		{"missing process family", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.stop]
method="kill"
`, rootletinstance.DiagnosticMissingProcessFamily, "process"},
		{"multiple process families", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.script]
unix="run.sh"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticMultipleProcessFamilies, "process"},
		{"Java target conflict", `schema_version=1
kind="generic-java"
[setup]
mode="external"
[process.java]
mode="jar"
jar="server.jar"
unix_args_file="args.txt"
args=[]
jvm_args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticConflictingFields, "process.java"},
		{"heap ordering", `schema_version=1
kind="generic-java"
[setup]
mode="external"
[process.java]
mode="jar"
jar="server.jar"
initial_heap="4G"
maximum_heap="1G"
args=[]
jvm_args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInvalidValue, "process.java.initial_heap"},
		{"heap overflow", `schema_version=1
kind="generic-java"
[setup]
mode="external"
[process.java]
mode="jar"
jar="server.jar"
maximum_heap="18446744073709551615G"
args=[]
jvm_args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInvalidValue, "process.java.maximum_heap"},
		{"stdin missing command", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.stop]
method="stdin"
timeout_seconds=10
`, rootletinstance.DiagnosticMissingField, "process.stop.command"},
		{"terminate forbids command", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.stop]
method="terminate"
command="stop"
timeout_seconds=10
`, rootletinstance.DiagnosticConflictingFields, "process.stop.command"},
		{"kill forbids timeout", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.stop]
method="kill"
timeout_seconds=10
`, rootletinstance.DiagnosticConflictingFields, "process.stop.timeout_seconds"},
		{"unknown stop", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=[]
[process.stop]
method="magic"
`, rootletinstance.DiagnosticInvalidValue, "process.stop.method"},
		{"shell command string", `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="sh -c echo"
args=[]
[process.stop]
method="kill"
`, rootletinstance.DiagnosticInvalidValue, "process.exec.command"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := ParseInstance([]byte(test.source))
			if result.Valid() || !hasDiagnostic(result.Diagnostics, test.code, test.path) {
				t.Fatalf("diagnostics = %#v; want %s at %s", result.Diagnostics, test.code, test.path)
			}
		})
	}

	for _, command := range []string{"/server", `C:\\server.exe`, `dir\\server`, "dir//server", "./server", "../server"} {
		t.Run("portable path "+command, func(t *testing.T) {
			source := `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="` + command + `"
args=[]
[process.stop]
method="kill"
`
			result := ParseInstance([]byte(source))
			if result.Valid() || !hasDiagnostic(result.Diagnostics, rootletinstance.DiagnosticInvalidPath, "process.exec.command") {
				t.Fatalf("diagnostics = %#v", result.Diagnostics)
			}
		})
	}
}

func TestDiagnosticsAreDeterministicAndCanonicallySorted(t *testing.T) {
	source := []byte(`schema_version=1
kind="generic-server"
zeta=true
alpha=true
[setup]
mode="external"
timeout_seconds=0
[process.exec]
command="../server"
args=[]
[process.stop]
method="terminate"
command="stop"
`)
	first := ParseInstance(source).Diagnostics
	second := ParseInstance(source).Diagnostics
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("diagnostics changed between parses:\n%#v\n%#v", first, second)
	}
	sorted := append([]rootletinstance.Diagnostic{}, first...)
	sortDiagnostics(sorted)
	if !reflect.DeepEqual(first, sorted) {
		t.Fatalf("diagnostics are not canonically sorted: %#v", first)
	}
}

func TestParsePreservesFamilyOwnedExactArguments(t *testing.T) {
	source := `schema_version=1
kind="generic-server"
[setup]
mode="external"
[process.exec]
command="server"
args=["", " two words ", "*.jar", "$HOME"]
[process.stop]
method="kill"
`
	result := ParseInstance([]byte(source))
	if !result.Valid() {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
	want := []string{"", " two words ", "*.jar", "$HOME"}
	if !reflect.DeepEqual(result.Definition.Process.Exec.Args, want) {
		t.Fatalf("args = %#v; want %#v", result.Definition.Process.Exec.Args, want)
	}
}

func TestExportRejectsInvalidNormalizedUnionsAndArrays(t *testing.T) {
	definition := rootletinstance.Definition{
		Kind:  "generic-server",
		Setup: rootletinstance.Setup{Mode: rootletinstance.SetupExternal, External: &rootletinstance.ExternalSetup{}},
		Process: rootletinstance.Process{
			Family: rootletinstance.FamilyExec,
			Exec:   &rootletinstance.ExecProcess{Command: "server", Args: nil},
			Stop:   rootletinstance.StopPolicy{Method: "kill"},
		},
	}
	_, err := ExportInstance(definition)
	var validationError *InstanceValidationError
	if !errors.As(err, &validationError) || !hasDiagnostic(validationError.Diagnostics, rootletinstance.DiagnosticInvalidValue, "process.exec.args") {
		t.Fatalf("ExportInstance() error = %#v", err)
	}

	definition.Process.Exec.Args = []string{}
	definition.Process.Java = &rootletinstance.JavaProcess{JVMArgs: []string{}, Args: []string{}}
	_, err = ExportInstance(definition)
	if !errors.As(err, &validationError) || !hasDiagnostic(validationError.Diagnostics, rootletinstance.DiagnosticInvalidValue, "process") {
		t.Fatalf("ExportInstance() inactive union error = %#v", err)
	}
}

func hasDiagnostic(diagnostics []rootletinstance.Diagnostic, code, path string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code && diagnostic.Path == path {
			return true
		}
	}
	return false
}

func valueOf[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}
