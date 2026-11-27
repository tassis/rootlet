package minecraft

import (
	"os"
	"testing"
)

func NewManager(root string) (*Provider, error) { return New(root, nil), nil }

func mustWrite(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}
