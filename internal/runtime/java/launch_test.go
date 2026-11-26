package java

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/server"
)

type launchInventory struct {
	runtimes []Descriptor
	err      error
}

func (i launchInventory) LocalInventory(context.Context) (Inventory, error) {
	return Inventory{Runtimes: i.runtimes}, i.err
}

func TestSelectRuntimePolicies(t *testing.T) {
	major, newerMajor := 21, 22
	managed := Descriptor{ID: "managed:temurin-21", Source: SourceManaged, Major: major, Valid: true}
	system := Descriptor{ID: "system:java-21", Source: SourceSystem, Major: major, Valid: true}
	newer := Descriptor{ID: "system:java-22", Source: SourceSystem, Major: 22, Valid: true}
	for _, tc := range []struct {
		name     string
		runtime  string
		minimum  *int
		runtimes []Descriptor
		wantID   string
		warning  bool
		wantErr  string
	}{
		{name: "exact before newer", runtime: "auto", minimum: &major, runtimes: []Descriptor{newer, system}, wantID: system.ID},
		{name: "managed before system", runtime: "auto", minimum: &major, runtimes: []Descriptor{system, managed}, wantID: managed.ID},
		{name: "newer not auto selected", runtime: "auto", minimum: &major, runtimes: []Descriptor{newer}, wantErr: "exact Java 21"},
		{name: "explicit newer warns", runtime: newer.ID, minimum: &major, runtimes: []Descriptor{newer}, wantID: newer.ID, warning: true},
		{name: "explicit below minimum warns", runtime: system.ID, minimum: &newerMajor, runtimes: []Descriptor{system}, wantID: system.ID, warning: true},
		{name: "no minimum prefers managed", runtime: "auto", runtimes: []Descriptor{system, managed}, wantID: managed.ID},
		{name: "unknown explicit not replaced", runtime: "system:missing", runtimes: []Descriptor{managed}, wantErr: "was not found"},
		{name: "invalid explicit not replaced", runtime: system.ID, runtimes: []Descriptor{{ID: system.ID, Error: "broken probe"}, managed}, wantErr: "broken probe"},
		{name: "invalid fallback detail", runtime: system.ID, runtimes: []Descriptor{{ID: system.ID}}, wantErr: "the runtime failed validation"},
		{name: "empty selection", runtime: " ", wantErr: "local.java.runtime is required"},
		{name: "empty inventory", runtime: "auto", wantErr: "no valid local Java runtime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection, err := SelectRuntime(context.Background(), SelectionRequest{RuntimeID: tc.runtime, MinimumVersion: tc.minimum}, launchInventory{runtimes: tc.runtimes})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("SelectRuntime() = %#v, %v; want %q", selection, err, tc.wantErr)
				}
				return
			}
			if err != nil || selection.Runtime.ID != tc.wantID || (selection.Warning != "") != tc.warning {
				t.Fatalf("SelectRuntime() = %#v, %v", selection, err)
			}
		})
	}
	if _, err := SelectRuntime(context.Background(), SelectionRequest{RuntimeID: "auto"}, nil); err == nil {
		t.Fatal("missing inventory did not fail")
	}
	sentinel := errors.New("scan failed")
	if _, err := SelectRuntime(context.Background(), SelectionRequest{RuntimeID: "auto"}, launchInventory{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("inventory error identity was lost: %v", err)
	}
}

func TestBuildLaunchPreservesArgumentOrderAndInput(t *testing.T) {
	initial, maximum := "1G", "4G"
	root := t.TempDir()
	for _, mode := range []string{"jar", "argfile"} {
		t.Run(mode, func(t *testing.T) {
			// Spare capacity catches builders that append into the source slice.
			backing := []string{"-Dkey=value with spaces", "keep this slot"}
			process := server.JavaProcess{Mode: mode, JVMArgs: backing[:1], InitialHeap: &initial, MaximumHeap: &maximum, Args: []string{"nogui", "--literal=a b"}}
			spec, err := BuildLaunch(LaunchRequest{Process: process, Executable: "java executable", Root: root, Target: "libraries/server target"})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"-Dkey=value with spaces", "-Xms1G", "-Xmx4G"}
			target := filepath.Join(root, "libraries", "server target")
			if mode == "jar" {
				want = append(want, "-jar", target)
			} else {
				want = append(want, "@"+target)
			}
			want = append(want, "nogui", "--literal=a b")
			if spec.Command != "java executable" || spec.Dir != root || !reflect.DeepEqual(spec.Args, want) || backing[1] != "keep this slot" {
				t.Fatalf("launch = %#v, source = %#v", spec, backing)
			}
			spec.Args[0] = "changed"
			if process.JVMArgs[0] != "-Dkey=value with spaces" {
				t.Fatal("launch argv aliases the source options")
			}
		})
	}
	if _, err := BuildLaunch(LaunchRequest{Process: server.JavaProcess{Mode: "unknown"}}); err == nil {
		t.Fatal("unsupported Java launch mode was accepted")
	}
}
