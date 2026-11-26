package java

import (
	"context"
	"path/filepath"
	"testing"
)

func TestServiceLocalInventoryDoesNotConsultCatalog(t *testing.T) {
	root := t.TempDir()
	executable := writeFakeJava(t, filepath.Join(root, "temurin-21", "bin", "java"))
	catalog := &countingCatalog{}
	service := NewService(func() (string, error) { return root, nil }, &Discoverer{
		GOOS: "linux",
		Env:  func(string) string { return "" },
		Probe: func(context.Context, string) (ProbeResult, error) {
			return ProbeResult{Vendor: "Eclipse Adoptium", Version: "21.0.5", Major: 21, Architecture: "amd64"}, nil
		},
		CommonCandidates: func() []string { return nil },
	}, catalog, nil)

	local, err := service.LocalInventory(context.Background())
	if err != nil {
		t.Fatalf("LocalInventory() error = %v", err)
	}
	if len(local.Runtimes) != 1 || local.Runtimes[0].Executable != executable || catalog.latestCalls != 0 {
		t.Fatalf("local inventory/catalog calls = %+v/%d", local, catalog.latestCalls)
	}
	if _, err := service.Inventory(context.Background()); err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	if catalog.latestCalls != 1 {
		t.Fatalf("enriched inventory catalog calls = %d, want 1", catalog.latestCalls)
	}
}

type countingCatalog struct {
	latestCalls int
}

func (c *countingCatalog) Catalog(context.Context) (Catalog, error) {
	return Catalog{}, nil
}

func (c *countingCatalog) Latest(context.Context, int) (Package, error) {
	c.latestCalls++
	return Package{Release: Release{Major: 21}}, nil
}
