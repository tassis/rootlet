package java

import (
	"context"
	"errors"
)

type ManagedRootFunc func() (string, error)

type InventoryProvider interface {
	LocalInventory(context.Context) (Inventory, error)
}

type InstallerProvider interface {
	Install(context.Context, int) (Descriptor, error)
}

type Service struct {
	ManagedRoot ManagedRootFunc
	Discoverer  *Discoverer
	Catalog     CatalogProvider
	Installer   *Installer
}

func NewService(root ManagedRootFunc, discoverer *Discoverer, catalog CatalogProvider, installer *Installer) *Service {
	return &Service{ManagedRoot: root, Discoverer: discoverer, Catalog: catalog, Installer: installer}
}

func (s *Service) Inventory(ctx context.Context) (Inventory, error) {
	inventory, err := s.LocalInventory(ctx)
	if err != nil {
		return Inventory{}, err
	}
	if s.Catalog == nil {
		return inventory, nil
	}
	for index := range inventory.Runtimes {
		runtime := &inventory.Runtimes[index]
		if runtime.Source != SourceManaged || !runtime.Valid {
			continue
		}
		available, latestErr := s.Catalog.Latest(ctx, runtime.Major)
		if latestErr == nil {
			release := available.Release
			runtime.AvailableRelease = &release
		}
	}
	return inventory, nil
}

// LocalInventory discovers installed runtimes without consulting the remote catalog.
func (s *Service) LocalInventory(ctx context.Context) (Inventory, error) {
	root, err := s.managedRoot()
	if err != nil {
		return Inventory{}, err
	}
	discoverer := s.Discoverer
	if discoverer == nil {
		discoverer = NewDiscoverer()
	}
	inventory, err := discoverer.Inventory(ctx, root)
	if err != nil {
		return Inventory{}, err
	}
	return inventory, nil
}

func (s *Service) Available(ctx context.Context) (Catalog, error) {
	if s.Catalog == nil {
		return Catalog{}, errors.New("Java catalog is not configured")
	}
	return s.Catalog.Catalog(ctx)
}

func (s *Service) Install(ctx context.Context, major int) (Descriptor, error) {
	root, err := s.managedRoot()
	if err != nil {
		return Descriptor{}, err
	}
	if s.Installer == nil {
		return Descriptor{}, errors.New("Java installer is not configured")
	}
	return s.Installer.Install(ctx, root, major)
}

func (s *Service) managedRoot() (string, error) {
	if s.ManagedRoot == nil {
		return "", errors.New("managed Java directory is not configured")
	}
	return s.ManagedRoot()
}
