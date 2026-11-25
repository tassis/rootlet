package instanceconfig

import (
	"strings"
	"testing"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

func TestHookFingerprintUsesContractLengthFraming(t *testing.T) {
	unix, windows := "setup.sh", "setup.bat"
	unixDigest, windowsDigest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	hook := rootletinstance.HookSetup{
		Unix: &unix, Windows: &windows, Args: []string{"--server", "two words"}, TimeoutSeconds: 600,
	}
	const want = "60172fc118a9357ba5b578cab65a71620b4bc37369e87ad51a6d68721392b3a3"
	if got := hookFingerprint(hook, &unixDigest, &windowsDigest); got != want {
		t.Fatalf("hookFingerprint() = %q, want %q", got, want)
	}
	hook.Args[1] = "two  words"
	if got := hookFingerprint(hook, &unixDigest, &windowsDigest); got == want {
		t.Fatal("hookFingerprint() ignored exact argv bytes")
	}
}
