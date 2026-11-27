.PHONY: build frontend test clean versions release-catalog validate-catalog release-build

CATALOG := internal/provider/minecraft/catalog-data.json
CATALOG_DEFAULT := internal/provider/minecraft/catalog-default.json

build: frontend
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/rootlet ./cmd/rootlet

frontend:
	cd web && npm ci && npm run build

test:
	cd web && npm ci && npm test && npm run check && npm run build
	go test ./...

versions:
	@go run ./cmd/version-report

release-catalog:
	go run ./cmd/version-report --output $(CATALOG) --retain $(CATALOG_DEFAULT)

validate-catalog:
	go run ./cmd/version-report --validate $(CATALOG) --retain $(CATALOG_DEFAULT)

# Sequential even under make -j. Matrix jobs that already have the generated
# artifact run validate-catalog and build instead of fetching independently.
release-build:
	$(MAKE) release-catalog CATALOG=internal/provider/minecraft/catalog-data.json
	$(MAKE) validate-catalog CATALOG=internal/provider/minecraft/catalog-data.json
	$(MAKE) build

clean:
	rm -rf bin web/dist web/node_modules
