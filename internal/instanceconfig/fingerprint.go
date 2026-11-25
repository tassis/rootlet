package instanceconfig

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

func hookFingerprint(hook rootletinstance.HookSetup, unixDigest, windowsDigest *string) string {
	fields := []string{
		"rootlet-hook-v1",
		stringValue(hook.Unix),
		stringValue(hook.Windows),
		strconv.Itoa(len(hook.Args)),
	}
	fields = append(fields, hook.Args...)
	fields = append(fields, strconv.Itoa(hook.TimeoutSeconds), stringValue(unixDigest), stringValue(windowsDigest))
	var framed strings.Builder
	for _, field := range fields {
		framed.WriteString(strconv.Itoa(len([]byte(field))))
		framed.WriteByte(':')
		framed.WriteString(field)
	}
	digest := sha256.Sum256([]byte(framed.String()))
	return fmt.Sprintf("%x", digest)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
