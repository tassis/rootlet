package minecraft

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/provider"
	"github.com/tassis/rootlet/internal/server"
)

func codecDefinition() server.ProviderDefinition {
	return server.ProviderDefinition{DefinitionEnvelope: server.DefinitionEnvelope{Kind: DriverID, Setup: server.Setup{Mode: server.SetupManaged, Managed: &server.ManagedSetup{}}, Process: server.Process{Family: server.FamilyJava, Java: &server.JavaProcess{JVMArgs: []string{}, Args: []string{"nogui"}}}}, Config: jsonValue(Config{Version: "1.21.1", Platform: "vanilla"})}
}

func codecSnapshot(t *testing.T, definition server.ProviderDefinition, declared ...string) server.DefinitionSnapshot {
	t.Helper()
	value, err := server.NewDefinitionSnapshot(definition, declared)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestCodecOwnsGameValidationAndAllowsRuntimeEdits(t *testing.T) {
	codec := NewCodec()
	definition := codecDefinition()
	current := codecSnapshot(t, definition)
	normalized, diagnostics := codec.Normalize(current)
	if len(diagnostics) != 0 || normalized.Process.Stop.Method != "stdin" {
		t.Fatalf("normalize = %#v, %#v", normalized, diagnostics)
	}
	definition.Name = func() *string { value := "Renamed"; return &value }()
	definition.Process.Java.Args = []string{"--new-argument"}
	definition.Process.Java.MaximumHeap = func() *string { value := "8G"; return &value }()
	if err := codec.ValidateUpdate(current, codecSnapshot(t, definition)); err != nil {
		t.Fatalf("runtime edit rejected: %v", err)
	}
	changedSetup := definition
	installer := "different-installer.jar"
	changedSetup.Setup = server.Setup{Mode: server.SetupManaged, Managed: &server.ManagedSetup{Installer: &installer}}
	if err := codec.ValidateUpdate(current, codecSnapshot(t, changedSetup)); !errors.Is(err, ErrIdentityImmutable) {
		t.Fatalf("adoption input changed: %v", err)
	}
	definition.Config = jsonValue(Config{Version: "1.21.4", Platform: "vanilla"})
	if err := codec.ValidateUpdate(current, codecSnapshot(t, definition)); !errors.Is(err, ErrIdentityImmutable) {
		t.Fatalf("identity edit = %v", err)
	}
	definition = codecDefinition()
	definition.Config = json.RawMessage(`{"version":"1.21.1","platform":"vanilla","hiddenAuthority":true}`)
	if _, diagnostics := codec.Normalize(codecSnapshot(t, definition)); len(diagnostics) == 0 {
		t.Fatal("unknown config field accepted")
	}
	definition = codecDefinition()
	definition.Process.Stop = server.StopPolicy{}
	explicit, _ := codec.Normalize(codecSnapshot(t, definition, "process.stop"))
	if explicit.Process.Stop.Method != "" {
		t.Fatal("codec replaced an explicitly supplied stop policy")
	}
}

func TestCodecPortableUsesKindTableAndRejectsUnknownFields(t *testing.T) {
	codec := NewCodec()
	definition := codecDefinition()
	source := "[minecraft-java]\nversion=\"1.21.1\"\nplatform=\"vanilla\"\n"
	decoded, diagnostics := codec.DecodePortable(source, codecSnapshot(t, definition))
	if len(diagnostics) > 0 {
		t.Fatal(diagnostics)
	}
	output, err := codec.EncodePortable(codecSnapshot(t, decoded))
	if err != nil || !strings.Contains(string(output), "minecraft-java") {
		t.Fatalf("encode = %s, %v", output, err)
	}
	for _, invalid := range []string{strings.Replace(source, "minecraft-java", "minecraft", 1), source + "surprise=true\n"} {
		if _, diagnostics := codec.DecodePortable(invalid, codecSnapshot(t, definition)); len(diagnostics) == 0 {
			t.Fatalf("invalid provider table accepted: %s", invalid)
		}
	}
}

func TestCodecLocalAuthorityCannotUnlockOrUndoCompletion(t *testing.T) {
	codec := NewCodec()
	input := codecSnapshot(t, codecDefinition())
	initial, err := codec.InitializeLocal(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	var local LocalConfig
	initialBytes := jsonValue(initial)
	if err := json.Unmarshal(initialBytes, &local); err != nil {
		t.Fatal(err)
	}
	artifact := server.ProviderArtifact{ID: "vanilla:1.21.1", URL: "https://piston-data.mojang.com/server.jar", Integrity: server.Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}
	local.Managed.InstallerInput.ProviderArtifact = &artifact
	locked := jsonValue(local)
	if err := codec.ValidateTransition(input, string(initialBytes), string(locked)); err != nil {
		t.Fatal(err)
	}
	if err := codec.ValidateTransition(input, string(locked), string(initialBytes)); err == nil {
		t.Fatal("locked artifact was removed")
	}
	jar := ".rootlet/cache/setup/server.jar"
	local.Managed.GeneratedLaunch = &server.GeneratedLaunch{Mode: "jar", Jar: &jar}
	local.Managed.Completed = true
	completed := jsonValue(local)
	if err := codec.ValidateTransition(input, string(locked), string(completed)); err != nil {
		t.Fatal(err)
	}
	if err := codec.ValidateTransition(input, string(completed), string(locked)); err == nil {
		t.Fatal("completion was undone")
	}
}

type wizardCatalog struct {
	calls int
	err   error
	stale bool
}

func (c *wizardCatalog) MinecraftVersions(context.Context) (VersionCatalog, error) {
	c.calls++
	return VersionCatalog{LatestRelease: "1.21.1", Versions: []string{"1.21.1"}, Stale: c.stale}, c.err
}

func TestWizardCollectsParametersWithoutStepStateOrSideEffects(t *testing.T) {
	catalog := &wizardCatalog{}
	wizard := NewWizard(catalog)
	result, err := wizard.Describe(context.Background(), provider.OnboardingDraft{Kind: DriverID})
	if err != nil || result.CanSubmit || catalog.calls != 0 {
		t.Fatalf("partial describe = %#v, %v; calls=%d", result, err, catalog.calls)
	}
	definition := codecDefinition()
	draft := provider.OnboardingDraft{Kind: DriverID, Setup: &definition.Setup, Process: &definition.Process, Config: definition.Config}
	result, err = wizard.Describe(context.Background(), draft)
	if err != nil || !result.CanSubmit || result.Catalog.State != provider.CatalogFresh {
		t.Fatalf("complete describe = %#v, %v", result, err)
	}
	draft.StopDeclared = true
	invalid, err := wizard.Describe(context.Background(), draft)
	if err != nil || invalid.CanSubmit {
		t.Fatalf("explicit invalid stop was submittable: %#v, %v", invalid, err)
	}
	draft.StopDeclared = false
	catalog.stale = true
	result, err = wizard.Describe(context.Background(), draft)
	if err != nil || !result.CanSubmit || result.Catalog.State != provider.CatalogStale {
		t.Fatalf("stale describe = %#v, %v", result, err)
	}
	catalog.err = errors.New("private upstream failure")
	result, err = wizard.Describe(context.Background(), draft)
	if err != nil || result.CanSubmit || result.Catalog.State != provider.CatalogUnavailable || strings.Contains(result.Catalog.Message, "private") {
		t.Fatalf("unavailable describe = %#v, %v", result, err)
	}
}

func TestMinecraftExternalDeploymentKeepsGameWithoutRequiringDirectJava(t *testing.T) {
	path, jar, major := "run.sh", "server.jar", 21
	processes := map[string]server.Process{
		"script": {Family: server.FamilyScript, Script: &server.ScriptProcess{Unix: &path, Args: []string{}}, Stop: server.StopPolicy{Method: "kill"}},
		"exec":   {Family: server.FamilyExec, Exec: &server.ExecProcess{Command: "cat", Args: []string{}}, Stop: server.StopPolicy{Method: "kill"}},
		"jar":    {Family: server.FamilyJava, Java: &server.JavaProcess{Mode: "jar", Jar: &jar, MinimumVersion: &major, JVMArgs: []string{}, Args: []string{}}, Stop: server.StopPolicy{Method: "kill"}},
	}
	for name, process := range processes {
		t.Run(name, func(t *testing.T) {
			definition := codecDefinition()
			definition.Setup = server.Setup{Mode: server.SetupExternal, External: &server.ExternalSetup{}}
			definition.Process, definition.Config = process, jsonValue(Config{Platform: "vanilla"})
			catalog := &wizardCatalog{}
			wizard := NewWizard(catalog)
			draft := provider.OnboardingDraft{Kind: DriverID, Setup: &definition.Setup, Process: &definition.Process, Config: definition.Config, StopDeclared: true}
			result, err := wizard.Describe(context.Background(), draft)
			if err != nil || !result.CanSubmit || catalog.calls != 0 {
				t.Fatalf("external describe = %#v/%v, catalog=%d", result, err, catalog.calls)
			}
			if name != "jar" {
				for _, group := range result.Groups {
					for _, field := range group.Fields {
						if field.Key == "runtimeId" || strings.HasPrefix(field.Key, "process.java.") {
							t.Fatalf("non-Java deployment requires direct Java field %s", field.Key)
						}
					}
				}
				draft.RuntimeID = "auto"
				invalid, err := wizard.Describe(context.Background(), draft)
				if err != nil || invalid.CanSubmit {
					t.Fatal("inactive direct Java selection was accepted", err)
				}
				definition.Setup = server.Setup{Mode: server.SetupManaged, Managed: &server.ManagedSetup{}}
				definition.Config = jsonValue(Config{Platform: "vanilla", Version: "1.21.1"})
				if _, diagnostics := NewCodec().Normalize(codecSnapshot(t, definition)); len(diagnostics) == 0 {
					t.Fatal("managed installation accepted non-Java process")
				}
			}
		})
	}
}

func TestManagedSuggestionsUseAvailableCatalogWithoutChangingDraft(t *testing.T) {
	catalog := &wizardCatalog{}
	wizard := NewWizard(catalog)
	definition := codecDefinition()
	definition.Config = jsonValue(Config{})
	draft := provider.OnboardingDraft{Kind: DriverID, Setup: &definition.Setup, Process: &definition.Process, Config: definition.Config}
	fields := func(result provider.OnboardingDescription) map[string]provider.Field {
		values := map[string]provider.Field{}
		for _, group := range result.Groups {
			for _, field := range group.Fields {
				values[field.Key] = field
			}
		}
		return values
	}
	before := string(jsonValue(draft))
	initial, err := wizard.Describe(context.Background(), draft)
	if err != nil || catalog.calls != 0 {
		t.Fatalf("initial recommendations queried catalog prematurely: %v/%d", err, catalog.calls)
	}
	values := fields(initial)
	for key, want := range map[string]string{"name": "Minecraft Server", "config.platform": "vanilla", "runtimeId": "auto", "process.java.initialHeap": "1G", "process.java.maximumHeap": "4G"} {
		if string(values[key].SuggestedValue) != string(jsonValue(want)) {
			t.Fatalf("%s suggestion = %s", key, values[key].SuggestedValue)
		}
	}
	if string(values["process.java.args"].SuggestedValue) != `["nogui"]` {
		t.Fatal("no recommended headless server arguments")
	}
	if string(jsonValue(draft)) != before {
		t.Fatal("Describe applied recommendations to client input")
	}
	draft.Config = jsonValue(Config{Platform: "vanilla"})
	result, err := wizard.Describe(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	version := fields(result)["config.version"]
	if string(version.SuggestedValue) != `"1.21.1"` || len(version.Options) == 0 || string(version.Options[0].Value) != string(version.SuggestedValue) {
		t.Fatalf("version recommendation not from available options: %#v", version)
	}
	catalog.err = errors.New("upstream unavailable")
	unavailable, err := wizard.Describe(context.Background(), draft)
	if err != nil || len(fields(unavailable)["config.version"].SuggestedValue) != 0 {
		t.Fatal("unavailable catalog invented a version", err)
	}
	if unavailable.CanSubmit {
		t.Fatal("recommendations bypassed submit validation")
	}
}
