package instance

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefinitionJSONMaterializesNullableFields(t *testing.T) {
	definition := Definition{
		Kind: KindMinecraftJava,
		Minecraft: &MinecraftMetadata{
			Version:  "1.21.1",
			Platform: "vanilla",
		},
		Setup: Setup{Mode: SetupManaged, Managed: &ManagedSetup{}},
		Process: Process{
			Family: FamilyJava,
			Java: &JavaProcess{
				JVMArgs: []string{},
				Args:    []string{},
			},
			Stop: StopPolicy{Method: "kill"},
		},
	}
	data, err := json.Marshal(definition)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	content := string(data)
	for _, expected := range []string{
		`"name":null`,
		`"kind":"minecraft-java"`,
		`"platformVersion":null`,
		`"installer":null`,
		`"minimumVersion":null`,
		`"initialHeap":null`,
		`"maximumHeap":null`,
		`"command":null`,
		`"timeoutSeconds":null`,
	} {
		if !strings.Contains(content, expected) {
			t.Fatalf("JSON %s does not contain %s", content, expected)
		}
	}
	if strings.Contains(content, `"script"`) || strings.Contains(content, `"exec"`) || strings.Contains(content, `"hook"`) || strings.Contains(content, `"external"`) {
		t.Fatalf("JSON includes inactive process family: %s", content)
	}
	if strings.Contains(content, `"mode":"jar"`) || strings.Contains(content, `"jar"`) || strings.Contains(content, `"unixArgsFile"`) {
		t.Fatalf("managed Java JSON includes authored targets: %s", content)
	}
}

func TestLocalStateJSONUsesActiveSetupUnion(t *testing.T) {
	state := LocalState{
		Java:  &JavaLocalState{Runtime: "auto"},
		Setup: LocalSetup{Mode: SetupExternal, External: &ExternalLocalState{}},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	content := string(data)
	if !strings.Contains(content, `"external":{}`) || strings.Contains(content, `"managed"`) || strings.Contains(content, `"hook"`) {
		t.Fatalf("unexpected local setup JSON: %s", content)
	}
}

func TestDiagnosticIsError(t *testing.T) {
	if !(Diagnostic{Severity: SeverityError}).IsError() {
		t.Fatal("error diagnostic was not recognized")
	}
	if (Diagnostic{Severity: SeverityWarning}).IsError() {
		t.Fatal("warning diagnostic was recognized as an error")
	}
}
