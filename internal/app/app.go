package app

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/tassis/rootlet/internal/httpapi"
	"github.com/tassis/rootlet/internal/lifecycle"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	runtimejava "github.com/tassis/rootlet/internal/runtime/java"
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
	codecs := providerCodecs()
	store, err := serverstate.New(root, codecs)
	if err != nil {
		return nil, err
	}
	configuration := serverconfig.NewService(store)
	gameProvider, providers, err := composeProviders(root, configuration, codecs)
	if err != nil {
		return nil, err
	}
	manager, err := lifecycle.New(root, lifecycle.Dependencies{
		JavaInventory: javaService,
		JavaInstaller: javaService,
		Store:         store,
		Configuration: configuration,
		Providers:     providers.Services,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize server manager: %w", err)
	}
	apiDependencies := httpapi.Dependencies{
		Lifecycle: manager,
		Settings:  settingsStore,
		Java:      javaService,
		Provider:  providers,
	}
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
