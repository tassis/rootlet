//go:build !windows

package minecraft

import "fmt"

func resolveHookCommand(stagedPath string, authoredArgs []string) (string, []string, error) {
	interpreter, err := resolveScriptInterpreter(stagedPath)
	if err != nil {
		return "", nil, fmt.Errorf("resolve staged Hook interpreter: %w", err)
	}
	return interpreter, append([]string{stagedPath}, authoredArgs...), nil
}
