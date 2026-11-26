package httpapi

import (
	"regexp"
	"strings"
)

var (
	publicURLPattern          = regexp.MustCompile(`https?://[^\s"']+`)
	publicUnixPathPattern     = regexp.MustCompile(`(?:/[A-Za-z0-9._-]+){2,}`)
	publicWindowsPathPattern  = regexp.MustCompile(`[A-Za-z]:[\\/](?:[^\s"']+[\\/])*[^\s"']*`)
	publicCachePattern        = regexp.MustCompile(`\.rootlet[/\\]cache[/\\][^\s"']+`)
	publicUnixArgumentPath    = regexp.MustCompile(`(?:^|[=:@])/`)
	publicWindowsArgumentPath = regexp.MustCompile(`(?i)(?:^|[=:@])[a-z]:[\\/]`)
	publicSensitiveArgument   = regexp.MustCompile(`(?i)(?:password|passwd|secret|token|api[_-]?key|credential)\s*[:=]`)
)

func sanitizedPublicText(value string, privateValues ...string) string {
	for _, privateValue := range privateValues {
		if privateValue != "" {
			value = strings.ReplaceAll(value, privateValue, "[private path]")
		}
	}
	value = publicURLPattern.ReplaceAllString(value, "[provider URL]")
	value = publicCachePattern.ReplaceAllString(value, "[verified artifact]")
	value = publicWindowsPathPattern.ReplaceAllString(value, "[private path]")
	return publicUnixPathPattern.ReplaceAllString(value, "[private path]")
}

func sanitizedPublicArgument(value string, privateValues ...string) string {
	for _, privateValue := range privateValues {
		if privateValue != "" && strings.Contains(value, privateValue) {
			return "[private argument]"
		}
	}
	if publicURLPattern.MatchString(value) || publicCachePattern.MatchString(value) || publicUnixArgumentPath.MatchString(value) || publicWindowsArgumentPath.MatchString(value) || publicSensitiveArgument.MatchString(value) {
		return "[private argument]"
	}
	return sanitizedPublicText(value)
}

func sanitizedDiagnosticPath(value string) string {
	if publicUnixPathPattern.MatchString(value) || publicWindowsPathPattern.MatchString(value) || publicCachePattern.MatchString(value) {
		return ""
	}
	return value
}
