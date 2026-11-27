package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline fixture")
}

func TestFailedRefreshKeepsExistingCatalog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	old := []byte("existing catalog\n")
	if err := os.WriteFile(path, old, 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{{"--output", path}, {"--output", path, "--minecraft", "1.21.1"}, {"--validate", path}} {
		if err := run(context.Background(), args, &stdout, &stderr, managed.NewHTTP(failingTransport{}), time.Now()); err == nil {
			t.Fatal("invalid refresh succeeded")
		}
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, old) || stdout.Len() != 0 {
			t.Fatal("failed generator modified output")
		}
	}
}

func TestReplaceCatalog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := replaceCatalog(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := replaceCatalog(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "second" {
		t.Fatalf("replacement = %q %v", data, err)
	}
}
