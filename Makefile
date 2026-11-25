.PHONY: build frontend test clean

build: frontend
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/rootlet ./cmd/rootlet

frontend:
	cd web && npm ci && npm run build

test:
	cd web && npm ci && npm test && npm run check && npm run build
	go test ./...

clean:
	rm -rf bin web/dist web/node_modules
