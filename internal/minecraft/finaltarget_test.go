//go:build !windows

package minecraft

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io"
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

func TestFinalFabricTargetStagesManifestClasspathClosure(t *testing.T) {
	root := t.TempDir()
	loader := "libraries/net/fabricmc/fabric-loader/0.16.9/fabric-loader.jar"
	intermediary := "libraries/net/fabricmc/intermediary/1.21.1/intermediary.jar"
	writeFabricTestZip(t, filepath.Join(root, filepath.FromSlash(loader)), map[string]string{"fabric.mod.json": `{"version":"0.16.9"}`})
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, filepath.FromSlash(intermediary))), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, filepath.FromSlash(intermediary)), "intermediary")
	manifest := "Manifest-Version: 1.0\r\nMain-Class: net.fabricmc.loader.impl.launch.server.FabricServerLauncher\r\nClass-Path: " + loader + " " + intermediary + "\r\n\r\n"
	writeFabricTestZip(t, filepath.Join(root, "fabric-server-launch.jar"), map[string]string{"META-INF/MANIFEST.MF": manifest})
	mustWrite(t, filepath.Join(root, "server.jar"), "server")
	platformVersion := "0.16.9"
	launcher := "fabric-server-launch.jar"
	state := instanceState{
		document: instanceconfig.Document{
			Definition: rootletinstance.Definition{
				Setup:     rootletinstance.Setup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedSetup{}},
				Minecraft: &rootletinstance.MinecraftMetadata{Platform: "fabric", Version: "1.21.1", PlatformVersion: &platformVersion},
				Process:   rootletinstance.Process{Family: rootletinstance.FamilyJava, Java: &rootletinstance.JavaProcess{Mode: rootletinstance.JavaModeJar, JVMArgs: []string{}, Args: []string{}}},
			},
			Local: rootletinstance.LocalState{Setup: rootletinstance.LocalSetup{Mode: rootletinstance.SetupManaged, Managed: &rootletinstance.ManagedLocalState{
				InstallerInput:  rootletinstance.InstallerInput{Source: "bundled"},
				GeneratedLaunch: &rootletinstance.GeneratedLaunch{Mode: rootletinstance.JavaModeJar, Jar: &launcher},
				Completed:       true,
			}}},
		},
		spec: LaunchSpec{Command: "java", Args: []string{"-jar", filepath.Join(root, launcher)}, Dir: root}, target: launcher,
	}
	launch, staged, err := stageFinalLaunch(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStagedInputs(staged)
	if len(staged) != 1 || launch.Spec.Args[2] != staged[0].Path || staged[0].Path == filepath.Join(root, launcher) {
		t.Fatalf("staged Fabric launch = %#v / %#v", launch, staged)
	}
	stagedRoot := filepath.Dir(staged[0].Path)
	stagedLoader := filepath.Join(stagedRoot, filepath.FromSlash(loader))
	stagedIntermediary := filepath.Join(stagedRoot, filepath.FromSlash(intermediary))
	stagedServer := filepath.Join(stagedRoot, "server.jar")
	beforeLoader := readTestFile(t, stagedLoader)
	beforeLauncher := readTestFile(t, staged[0].Path)
	beforeIntermediary := readTestFile(t, stagedIntermediary)
	beforeServer := readTestFile(t, stagedServer)
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(loader)), []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, launcher), filepath.Join(root, filepath.FromSlash(intermediary)), filepath.Join(root, "server.jar")} {
		if err := os.WriteFile(path, []byte("replaced"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, check := range map[string]struct{ path, want string }{
		"loader":       {stagedLoader, beforeLoader},
		"launcher":     {staged[0].Path, beforeLauncher},
		"intermediary": {stagedIntermediary, beforeIntermediary},
		"server":       {stagedServer, beforeServer},
	} {
		if got := readTestFile(t, check.path); got != check.want {
			t.Fatalf("staged Fabric %s changed after source replacement", name)
		}
	}
	if launch.Spec.Args[0] != "-Dfabric.gameJarPath="+stagedServer || launch.Spec.Args[1] != "-jar" {
		t.Fatalf("Fabric staged launch args = %#v", launch.Spec.Args)
	}
}

func writeFabricTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, content := range files {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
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

func TestFinalArgfileStagingRejectsBytesChangedAfterValidation(t *testing.T) {
	root := t.TempDir()
	target := "libraries/net/neoforged/neoforge/21.1.200/unix_args.txt"
	original := []byte("validated NeoForge args")
	path := filepath.Join(root, filepath.FromSlash(target))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(original))
	if err := os.WriteFile(path, []byte("replaced after validation"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := stageFinalTarget(context.Background(), root, target, &rootletinstance.Integrity{Algorithm: "sha256", Value: digest}); err == nil || !strings.Contains(err.Error(), "digest changed") {
		t.Fatalf("stageFinalTarget() error = %v", err)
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
