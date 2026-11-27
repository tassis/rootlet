package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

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
	Manager      *lifecycle.Manager
	Handler      http.Handler
	Game         *game.Provider
	api          httpapi.Dependencies
	requests     *requestDrain
	closeConsole func() error
	closeOnce    sync.Once
	closeErr     error
	terminal     chan struct{}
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
	requests := newRequestDrain()
	return &Application{Manager: manager, Handler: requests.wrap(handler), Game: gameProvider, api: apiDependencies, requests: requests, closeConsole: gameProvider.Close, terminal: make(chan struct{}, 1)}, nil
}

func (a *Application) StartLiveUpdates(ctx context.Context) error {
	return a.Manager.StartObserver(ctx)
}

// StopLiveUpdates seals admission and ends streams/observations before HTTP
// drain. It deliberately does not close the shared Console or stop the game.
func (a *Application) StopLiveUpdates(ctx context.Context) error {
	a.requests.seal()
	a.Manager.CloseUpdates()
	return a.Manager.StopObserver(ctx)
}

// Drain seals admission and waits for observers/handlers, without closing the
// Console still needed to stop the owned game. It is safe to retry a timeout.
func (a *Application) Drain(ctx context.Context) error {
	if err := a.StopLiveUpdates(ctx); err != nil {
		return err
	}
	idle := a.requests.seal()
	select {
	case <-idle:
	default:
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Close drains actions, stops/reaps the owned game, then releases the Console.
// Terminal operations serialize so another Close cannot interrupt RCON stop.
// Forced-but-complete stops still close resources and return their cause;
// incomplete ownership cleanup leaves resources open for an explicit retry.
func (a *Application) Close(ctx context.Context) error {
	select {
	case a.terminal <- struct{}{}:
	default:
		select {
		case a.terminal <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { <-a.terminal }()
	if err := a.Drain(ctx); err != nil {
		return err
	}
	stopErr := a.Manager.Shutdown(ctx)
	if errors.Is(stopErr, lifecycle.ErrShutdownIncomplete) {
		return stopErr
	}
	a.closeOnce.Do(func() { a.closeErr = a.closeConsole() })
	return errors.Join(stopErr, a.closeErr)
}

// A sealed drain cannot admit another request between observing zero handlers
// and closing their shared dependencies. It never wraps the ResponseWriter.
type requestDrain struct {
	mu     sync.Mutex
	active int
	sealed bool
	idle   chan struct{}
}

func newRequestDrain() *requestDrain {
	idle := make(chan struct{})
	close(idle)
	return &requestDrain{idle: idle}
}

func (d *requestDrain) seal() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sealed = true
	return d.idle
}

func (d *requestDrain) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		if d.sealed {
			d.mu.Unlock()
			http.Error(w, "Rootlet is shutting down", http.StatusServiceUnavailable)
			return
		}
		if d.active == 0 {
			d.idle = make(chan struct{})
		}
		d.active++
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			d.active--
			if d.active == 0 {
				close(d.idle)
			}
			d.mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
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
