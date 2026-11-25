//go:build windows

package minecraft

func resolveStagedProcessScript(string) (string, error) {
	return "", &UnsupportedCapabilityError{Capability: "Windows script execution", Detail: "not available in Rootlet v1"}
}
