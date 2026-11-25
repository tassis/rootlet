package instance

import (
	"strings"
	"testing"
)

func TestProviderArtifactTrustPolicy(t *testing.T) {
	valid := ProviderArtifact{ID: "vanilla:1.21.1", URL: "https://piston-data.mojang.com/server.jar", Integrity: Integrity{Algorithm: "sha1", Value: strings.Repeat("a", 40)}}
	if err := ValidateProviderArtifact(valid); err != nil {
		t.Fatal(err)
	}
	for _, rawURL := range []string{
		"http://piston-data.mojang.com/server.jar",
		"https://evil.example/server.jar",
		"https://user@piston-data.mojang.com/server.jar",
		"https://piston-data.mojang.com:444/server.jar",
		"https://piston-data.mojang.com/server.jar#fragment",
	} {
		candidate := valid
		candidate.URL = rawURL
		if err := ValidateProviderArtifact(candidate); err == nil {
			t.Fatalf("accepted provider URL %q", rawURL)
		}
	}
}
