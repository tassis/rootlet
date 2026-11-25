//go:build !windows

package minecraft

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
	managedprovider "github.com/tassis/rootlet/internal/minecraft/managed"
)

func TestLiveFabricStagedLaunchClosure(t *testing.T) {
	if os.Getenv("ROOTLET_LIVE_PROVIDER_TESTS") != "1" {
		t.Skip("set ROOTLET_LIVE_PROVIDER_TESTS=1 to launch a real staged Fabric output tree")
	}
	root := os.Getenv("ROOTLET_FABRIC_FIXTURE_ROOT")
	java := os.Getenv("ROOTLET_JAVA_EXECUTABLE")
	if root == "" || java == "" {
		t.Fatal("ROOTLET_FABRIC_FIXTURE_ROOT and ROOTLET_JAVA_EXECUTABLE are required")
	}
	snapshot := managedprovider.FabricSnapshot{
		Minecraft: "1.21.1", Loader: "0.16.9", Installer: "1.1.2", JavaMajor: 21,
		ServerSize: 51627615, ServerSHA1: "59353fb40c36d304f2035d51e7d6e6baa98dc05c", Schema: 1,
	}
	artifactID, err := managedprovider.EncodeFabricArtifactID(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	loader := "0.16.9"
	launcher := "fabric-server-launch.jar"
	state := instanceState{
		document: instanceconfig.Document{
			Definition: rootletinstance.Definition{
				Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
				Minecraft: &rootletinstance.MinecraftMetadata{Platform: "fabric", Version: "1.21.1", PlatformVersion: &loader},
				Process: rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{
					Mode: rootletinstance.JavaModeJar, JVMArgs: []string{}, Args: []string{"nogui"},
				}},
			},
			Local: rootletinstance.LocalState{Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{
				InstallerInput: rootletinstance.InstallerInput{Source: "provider", ProviderArtifact: &rootletinstance.ProviderArtifact{
					ID: artifactID, URL: "https://maven.fabricmc.net/installer.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha256", Value: strings.Repeat("a", 64)},
				}},
				GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &launcher},
				Completed:       true,
			}}},
		},
		spec:   LaunchSpec{Command: java, Args: []string{"-jar", filepath.Join(root, launcher), "nogui"}, Dir: root},
		target: launcher,
	}
	launch, staged, err := stageFinalLaunch(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStagedInputs(staged)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var output bytes.Buffer
	if err := runPreparationCommand(ctx, launch.Spec.Command, launch.Spec.Args, launch.Spec.Dir, &output); err != nil {
		t.Fatalf("staged Fabric launch error = %v\n%s", err, output.String())
	}
	if !strings.Contains(strings.ToLower(output.String()), "eula") {
		t.Fatalf("staged Fabric launch did not reach the expected EULA stop:\n%s", output.String())
	}
}
