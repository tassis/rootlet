//go:build !windows

package minecraft

func resolveStagedProcessScript(path string) (string, error) {
	return resolveScriptInterpreter(path)
}
