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

	"github.com/tassis/rootlet/internal/process"
	"github.com/tassis/rootlet/internal/provider"
	managedprovider "github.com/tassis/rootlet/internal/provider/minecraft/managed"
	rootletinstance "github.com/tassis/rootlet/internal/server"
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
	request := provider.StageRequest{
		Root: root,
		Definition: rootletinstance.Definition{
			Setup:  rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
			Config: jsonValue(Config{Platform: "fabric", Version: "1.21.1", PlatformVersion: &loader}),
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
		Spec:   rootletinstance.LaunchSpec{Command: java, Args: []string{"-jar", filepath.Join(root, launcher), "nogui"}, Dir: root},
		Target: launcher,
	}
	launch, err := New(root, nil).Stage(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, staged := range launch.Inputs {
			_ = staged.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var output bytes.Buffer
	if err := process.RunPreparationCommand(ctx, launch.Spec.Command, launch.Spec.Args, launch.Spec.Dir, &output); err != nil {
		t.Fatalf("staged Fabric launch error = %v\n%s", err, output.String())
	}
	if !strings.Contains(strings.ToLower(output.String()), "eula") {
		t.Fatalf("staged Fabric launch did not reach the expected EULA stop:\n%s", output.String())
	}
}
