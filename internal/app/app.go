package app

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/tassis/rootlet/internal/httpapi"
	"github.com/tassis/rootlet/internal/lifecycle"
	"github.com/tassis/rootlet/internal/provider"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
	rootsettings "github.com/tassis/rootlet/internal/settings"
	"github.com/tassis/rootlet/internal/store/serverstate"
)

// Application owns the services composed for one server root.
type Application struct {
	Manager *lifecycle.Manager
	Handler http.Handler
	Game    *game.Provider
	api     httpapi.Dependencies
}

// Open builds Java once and supplies that same service to the manager and HTTP.
func Open(root, version string) (*Application, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	root = absoluteRoot
	settingsStore, javaService, err := newServices(root, version)
	if err != nil {
		return nil, err
	}
	return compose(root, version, settingsStore, javaService)
}

func compose(root, version string, settingsStore *rootsettings.Store, javaService applicationJavaService) (*Application, error) {
	codec := game.NewCodec()
	lookup := func(kind string) (server.KindCodec, bool) {
		if kind == game.DriverID {
			return codec, true
		}
		return server.GenericCodecs(kind)
	}
	store, err := serverstate.New(root, lookup)
	if err != nil {
		return nil, err
	}
	configuration := serverconfig.NewService(store)
	cache, err := managed.NewCache(root)
	if err != nil {
		return nil, err
	}
	gameProvider := game.New(root, &managed.Acquirer{HTTP: managed.NewHTTP(nil), Cache: cache, Lock: configuration})
	services := func(kind string) (provider.Services, bool) {
		if kind == game.DriverID {
			return gameProvider.Services(), true
		}
		_, ok := server.GenericCodecs(kind)
		return provider.Services{}, ok
	}
	wizard := game.NewWizard(gameProvider)
	wizards := func(kind string) (provider.Wizard, bool) {
		if kind == game.DriverID {
			return wizard, true
		}
		_, ok := server.GenericCodecs(kind)
		return provider.GenericWizard{}, ok
	}
	manager, err := lifecycle.New(root, lifecycle.Dependencies{
		JavaInventory: javaService, JavaInstaller: javaService, Store: store, Configuration: configuration, Providers: services,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize server manager: %w", err)
	}
	apiDependencies := httpapi.Dependencies{Lifecycle: manager, Settings: settingsStore, Java: javaService, Provider: httpapi.ProviderDependencies{Configuration: configuration, Codecs: lookup, Services: services, Wizards: wizards, Descriptors: []provider.Descriptor{game.Descriptor(), {Kind: "generic-server", Label: "Generic Process", Capabilities: []string{"lifecycle", "console", "onboarding"}}, {Kind: "generic-java", Label: "Generic Java", Capabilities: []string{"lifecycle", "console", "onboarding"}}}}}
	handler, err := httpapi.NewHandler(apiDependencies, version)
	if err != nil {
		return nil, err
	}
	return &Application{Manager: manager, Handler: handler, Game: gameProvider, api: apiDependencies}, nil
}

func newServices(root, version string) (*rootsettings.Store, *runtimejava.Service, error) {
	settingsStore, err := rootsettings.New(root)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize Rootlet settings: %w", err)
	}
	userAgent := "Rootlet/" + strings.TrimSpace(version)
	if strings.TrimSpace(version) == "" {
		userAgent = "Rootlet/dev"
	}
	catalog := runtimejava.NewAdoptiumClient(nil, userAgent)
	installer := &runtimejava.Installer{Catalog: catalog, UserAgent: userAgent}
	javaService := runtimejava.NewService(func() (string, error) {
		settings, err := settingsStore.Load()
		if err != nil {
			return "", err
		}
		return settings.Java.EffectiveManagedDirectory, nil
	}, runtimejava.NewDiscoverer(), catalog, installer)
	return settingsStore, javaService, nil
}

type applicationJavaService interface {
	httpapi.JavaRuntimeService
	lifecycle.JavaRuntimeInventory
}
