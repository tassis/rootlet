//go:build windows

package minecraft

import "os/exec"

func resolveHookCommand(stagedPath string, authoredArgs []string) (string, []string, error) {
	interpreter, err := exec.LookPath("cmd.exe")
	if err != nil {
		return "", nil, &UnsupportedCapabilityError{Capability: "Windows Hook preparation", Detail: "cmd.exe is unavailable"}
	}
	commandLine, err := encodeWindowsHookCommand(stagedPath, authoredArgs)
	if err != nil {
		return "", nil, err
	}
	return interpreter, []string{"/D", "/V:OFF", "/S", "/C", commandLine}, nil
}
