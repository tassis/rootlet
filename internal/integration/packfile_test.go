package integration

import (
	"strings"
	"testing"

	"github.com/tassis/rootlet/internal/packfile"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	"github.com/tassis/rootlet/internal/server"
)

func TestKindSelectedDocumentDelegatesGameRulesAndRoundTrips(t *testing.T) {
	lookup := func(kind string) (server.KindCodec, bool) { return game.NewCodec(), kind == game.DriverID }
	source := `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
version="1.21.1"
platform="vanilla"
[process.java]
jvm_args=[]
args=["nogui"]
`
	result := packfile.Decode([]byte(source), lookup)
	if result.Definition == nil || len(result.Diagnostics) != 0 || result.Definition.Process.Stop.Method != "stdin" {
		t.Fatalf("decode = %#v", result)
	}
	encoded, err := packfile.Encode(*result.Definition, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), "minecraft-java") || strings.Contains(string(encoded), "providerState") {
		t.Fatalf("invalid export: %s", encoded)
	}
	if decoded := packfile.Decode(encoded, lookup); decoded.Definition == nil {
		t.Fatalf("round trip = %#v", decoded.Diagnostics)
	}
	for _, invalid := range []string{
		strings.Replace(source, "[minecraft-java]", "[minecraft]", 1),
		strings.Replace(source, "platform=\"vanilla\"", "platform=\"unsupported\"", 1),
		source + "\n[other-game]\nvalue=true\n",
		source + "\n[process.stop]\nmethod=\"\"\n",
	} {
		if decoded := packfile.Decode([]byte(invalid), lookup); decoded.Definition != nil {
			t.Fatalf("invalid declaration accepted: %s", invalid)
		}
	}
	if decoded := packfile.Decode([]byte(source), nil); decoded.Definition != nil {
		t.Fatal("unknown kind fell back to a provider")
	}
}
