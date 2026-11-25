package instance

import (
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
)

var AllowedProviderHosts = map[string]struct{}{
	"piston-meta.mojang.com":   {},
	"piston-data.mojang.com":   {},
	"meta.fabricmc.net":        {},
	"maven.fabricmc.net":       {},
	"maven.neoforged.net":      {},
	"maven.minecraftforge.net": {},
}

func ValidateProviderURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || (parsed.Port() != "" && parsed.Port() != "443") {
		return errors.New("provider URL must be an absolute credential-free HTTPS URL on port 443 without a fragment")
	}
	if _, allowed := AllowedProviderHosts[strings.ToLower(parsed.Hostname())]; !allowed {
		return errors.New("provider URL host is not allowlisted")
	}
	return nil
}

func ValidateProviderArtifact(artifact ProviderArtifact) error {
	if strings.TrimSpace(artifact.ID) == "" {
		return errors.New("provider artifact id must be non-empty")
	}
	if err := ValidateProviderURL(artifact.URL); err != nil {
		return err
	}
	size := 0
	switch artifact.Integrity.Algorithm {
	case "sha1":
		size = 20
	case "sha256":
		size = 32
	default:
		return errors.New("provider integrity algorithm must be sha1 or sha256")
	}
	if len(artifact.Integrity.Value) != size*2 || strings.ToLower(artifact.Integrity.Value) != artifact.Integrity.Value {
		return errors.New("provider integrity value must be a canonical lowercase digest")
	}
	decoded, err := hex.DecodeString(artifact.Integrity.Value)
	if err != nil || len(decoded) != size {
		return errors.New("provider integrity value is invalid")
	}
	return nil
}
