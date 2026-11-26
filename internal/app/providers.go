package app

import (
	"github.com/tassis/rootlet/internal/httpapi"
	"github.com/tassis/rootlet/internal/provider"
	game "github.com/tassis/rootlet/internal/provider/minecraft"
	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
	"github.com/tassis/rootlet/internal/server"
	"github.com/tassis/rootlet/internal/serverconfig"
)

// providerCodecs builds the one codec lookup shared by persistence and HTTP.
func providerCodecs() server.CodecLookup {
	codec := game.NewCodec()
	return func(kind string) (server.KindCodec, bool) {
		if kind == game.DriverID {
			return codec, true
		}
		return server.GenericCodecs(kind)
	}
}

// composeProviders keeps provider capability wiring together. The operational
// service and its wizard share the same provider/cache/configuration instances.
func composeProviders(root string, configuration *serverconfig.Service, codecs server.CodecLookup) (*game.Provider, httpapi.ProviderDependencies, error) {
	cache, err := managed.NewCache(root)
	if err != nil {
		return nil, httpapi.ProviderDependencies{}, err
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
	dependencies := httpapi.ProviderDependencies{
		Configuration: configuration,
		Codecs:        codecs,
		Services:      services,
		Wizards:       wizards,
		Descriptors: []provider.Descriptor{
			game.Descriptor(),
			{Kind: "generic-server", Label: "Generic Process", Capabilities: []string{"lifecycle", "console", "onboarding"}},
			{Kind: "generic-java", Label: "Generic Java", Capabilities: []string{"lifecycle", "console", "onboarding"}},
		},
	}
	return gameProvider, dependencies, nil
}
