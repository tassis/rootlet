package managed

import (
	"os"
	"testing"
)

func TestLiveFabricInstallFixture(t *testing.T) {
	if os.Getenv("ROOTLET_LIVE_PROVIDER_TESTS") != "1" {
		t.Skip("set ROOTLET_LIVE_PROVIDER_TESTS=1 to validate a real Fabric installer output tree")
	}
	root := os.Getenv("ROOTLET_FABRIC_FIXTURE_ROOT")
	if root == "" {
		t.Fatal("ROOTLET_FABRIC_FIXTURE_ROOT is required")
	}
	launch, err := InspectFabricLaunch(root, FabricSnapshot{
		Minecraft:  "1.21.1",
		Loader:     "0.16.9",
		ServerSize: 51627615,
		ServerSHA1: "59353fb40c36d304f2035d51e7d6e6baa98dc05c",
	})
	if err != nil {
		t.Fatal(err)
	}
	if launch.Launcher != fabricLauncherPath || len(launch.ClassPath) != 8 || launch.Fingerprint == "" {
		t.Fatalf("live Fabric launch = %#v", launch)
	}
}
