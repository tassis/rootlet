//go:build !windows

package minecraft

import (
	"context"
	"crypto/sha1"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
	"github.com/tassis/rootlet/internal/instanceconfig"
)

func TestFinalExecTargetUsesPrivateStagedBytesAfterSourceSwap(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "bin", "server"), "#!/bin/sh\nprintf original > result\n")
	state := instanceState{
		document: instanceconfig.Document{Definition: rootletinstance.Definition{Process: rootletinstance.Process{
			Family: rootletinstance.FamilyExec, Exec: &rootletinstance.ExecProcess{Command: "bin/server", Args: []string{}},
		}}},
		spec: LaunchSpec{Command: filepath.Join(root, "bin", "server"), Args: []string{}, Dir: root}, target: "bin/server",
	}
	launch, staged, err := stageFinalLaunch(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStagedInputs(staged)
	outside := filepath.Join(t.TempDir(), "outside")
	mustWrite(t, outside, "#!/bin/sh\nprintf outside > result\n")
	if err := os.Remove(filepath.Join(root, "bin", "server")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "bin", "server")); err != nil {
		t.Fatal(err)
	}
	if err := runPreparationCommand(context.Background(), launch.Spec.Command, launch.Spec.Args, root, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(readTestFile(t, filepath.Join(root, "result"))); got != "original" {
		t.Fatalf("final executable bytes = %q", got)
	}
}

func TestFinalVanillaTargetMustMatchLockedIntegrity(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "server.jar"), "corrupt")
	expected := fmt.Sprintf("%x", sha1.Sum([]byte("locked server")))
	state := instanceState{
		document: instanceconfig.Document{
			Definition: rootletinstance.Definition{
				Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged},
				Minecraft: &rootletinstance.MinecraftMetadata{Platform: "vanilla", Version: "1.21.1"},
				Process:   rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{Mode: rootletinstance.JavaModeJar, Args: []string{}, JVMArgs: []string{}}},
			},
			Local: rootletinstance.LocalState{Setup: rootletinstance.LocalSetup{Managed: &rootletinstance.ManagedLocalState{
				InstallerInput: rootletinstance.InstallerInput{Source: "provider", ProviderArtifact: &rootletinstance.ProviderArtifact{
					ID: "vanilla:1.21.1", URL: "https://piston-data.mojang.com/server.jar", Integrity: rootletinstance.Integrity{Algorithm: "sha1", Value: expected},
				}},
			}}},
		},
		spec: LaunchSpec{Command: "java", Args: []string{"-jar", filepath.Join(root, "server.jar")}, Dir: root}, target: "server.jar",
	}
	if _, staged, err := stageFinalLaunch(context.Background(), root, state); err == nil || !strings.Contains(err.Error(), "digest changed") {
		closeStagedInputs(staged)
		t.Fatalf("stageFinalLaunch() error = %v", err)
	}
}

func TestFinalScriptJarAndArgfileTargetsAreStaged(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"run.sh": "#!/bin/sh\nexit 0\n", "server.jar": "jar-bytes", "args.txt": "-jar server.jar\n",
	} {
		mustWrite(t, filepath.Join(root, name), content)
	}
	tests := []struct {
		name  string
		state instanceState
		want  string
	}{
		{
			name: "script",
			state: instanceState{document: instanceconfig.Document{Definition: rootletinstance.Definition{Process: rootletinstance.Process{Family: rootletinstance.FamilyScript, Script: &rootletinstance.ScriptProcess{Unix: stringPointerIfSet("run.sh"), Args: []string{}}}}},
				spec: LaunchSpec{Command: "/bin/sh", Args: []string{filepath.Join(root, "run.sh")}, Dir: root}, target: "run.sh"},
			want: "#!/bin/sh\nexit 0\n",
		},
		{
			name: "jar",
			state: instanceState{document: instanceconfig.Document{Definition: rootletinstance.Definition{Process: rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{Mode: rootletinstance.JavaModeJar, Args: []string{}, JVMArgs: []string{}}}}},
				spec: LaunchSpec{Command: "java", Args: []string{"-jar", filepath.Join(root, "server.jar")}, Dir: root}, target: "server.jar"},
			want: "jar-bytes",
		},
		{
			name: "argfile",
			state: instanceState{document: instanceconfig.Document{Definition: rootletinstance.Definition{Process: rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{Mode: rootletinstance.JavaModeArgfile, Args: []string{}, JVMArgs: []string{}}}}},
				spec: LaunchSpec{Command: "java", Args: []string{"@" + filepath.Join(root, "args.txt")}, Dir: root}, target: "args.txt"},
			want: "-jar server.jar\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			launch, staged, err := stageFinalLaunch(context.Background(), root, test.state)
			if err != nil {
				t.Fatal(err)
			}
			defer closeStagedInputs(staged)
			if len(staged) != 1 {
				t.Fatalf("staged targets = %#v", staged)
			}
			data, err := os.ReadFile(staged[0].Path)
			if err != nil || string(data) != test.want {
				t.Fatalf("staged bytes = %q, %v", data, err)
			}
			if test.name == "script" && launch.Spec.Args[0] != staged[0].Path {
				t.Fatalf("script args = %#v", launch.Spec.Args)
			}
			if test.name == "jar" && launch.Spec.Args[1] != staged[0].Path {
				t.Fatalf("jar args = %#v", launch.Spec.Args)
			}
			if test.name == "argfile" && launch.Spec.Args[0] != "@"+staged[0].Path {
				t.Fatalf("argfile args = %#v", launch.Spec.Args)
			}
		})
	}
}
