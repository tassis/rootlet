package packfile

import (
	"strings"
	"testing"
)

const processDeclaration = `schema_version=1
kind="generic-server"
name="Worker"
[setup]
mode="external"
[process.exec]
command="bin/server"
args=["serve","--label","a b"]
[process.stop]
method="kill"
`

func TestProcessDeclarationPreservesRuntimeArgumentsAcrossExport(t *testing.T) {
	parsed := ParseInstance([]byte(processDeclaration))
	if !parsed.Valid() {
		t.Fatal(parsed.Diagnostics)
	}
	if args := parsed.Definition.Process.Exec.Args; len(args) != 3 || args[2] != "a b" {
		t.Fatalf("argv = %#v", args)
	}
	encoded, err := ExportInstance(parsed.Definition.Definition())
	if err != nil {
		t.Fatal(err)
	}
	again := ParseInstance(encoded)
	if !again.Valid() || again.Definition.Process.Exec.Command != "bin/server" || again.Definition.Process.Exec.Args[2] != "a b" {
		t.Fatalf("round trip = %#v", again)
	}
}

func TestProcessDeclarationRejectsUnsafeOrIncompleteInput(t *testing.T) {
	for _, source := range []string{
		strings.Replace(processDeclaration, `command="bin/server"`, `command="../outside"`, 1),
		strings.Replace(processDeclaration, `command="bin/server"`, `command="/outside"`, 1),
		strings.Replace(processDeclaration, `method="kill"`, `method="stdin"`, 1),
		strings.Replace(processDeclaration, `mode="external"`, `mode="unknown"`, 1),
		strings.Replace(processDeclaration, `kind="generic-server"`, `kind="unregistered-game"`, 1),
		processDeclaration + "\n[unselected]\nvalue=true\n",
		strings.Replace(processDeclaration, `schema_version=1`, `schema_version=99`, 1),
	} {
		if result := ParseInstance([]byte(source)); result.Valid() {
			t.Fatalf("invalid declaration accepted: %s", source)
		}
	}
}
