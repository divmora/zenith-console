.PHONY: web web-dev build clean test test-db fmt lint helm-lint docker-build run

BINARY  ?= zenith-console
IMAGE   ?= ghcr.io/divmora/zenith-console
VERSION ?= 0.0.0-dev
LDFLAGS := -s -w -X github.com/divmora/zenith-console/internal/version.Version=$(VERSION)

# Web UI: web/ (React + Vite) builds into internal/server/ui, which the
# binary embeds. The build output isn't committed: build, test and lint
# build it first when it's missing (`make web` rebuilds it after changes).
UI_INDEX := internal/server/ui/index.html

# pnpm: the one on PATH (it switches itself to the release web/package.json
# pins in packageManager), else that release run with npx, so `make web`
# works anywhere Node.js and npm are installed (GoReleaser's release job too).
PNPM := $(shell command -v pnpm >/dev/null 2>&1 && echo pnpm || echo "npx --yes $$(node -p "require('./web/package.json').packageManager")")

web:
	@cd web && $(PNPM) install --frozen-lockfile && $(PNPM) run build

$(UI_INDEX):
	@$(MAKE) --no-print-directory web

# Vite dev server on :5173, proxying the API and sign-in to a console on :8080.
web-dev:
	@cd web && $(PNPM) run dev

build: $(UI_INDEX)
	@go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/zenith-console

clean:
	@rm -rf bin/ dist/ coverage.out coverage.html

test: $(UI_INDEX)
	@go test -race ./...

# PostgreSQL integration tests against a throwaway container.
test-db: $(UI_INDEX)
	@docker run -d --rm --name zc-test-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=zc -p 127.0.0.1:55438:5432 postgres:17 >/dev/null
	@until docker exec zc-test-pg pg_isready -U postgres -q; do sleep 1; done
	@ZENITH_CONSOLE_TEST_DATABASE_URL=postgres://postgres:test@127.0.0.1:55438/zc go test -race -count=1 ./... ; s=$$?; docker stop zc-test-pg >/dev/null; exit $$s

fmt:
	@gofmt -w .

lint: $(UI_INDEX)
	@golangci-lint run ./... || go vet ./...

# Lint, render and validate the Helm chart (needs helm and kubeconform).
helm-lint:
	@./scripts/helm-check.sh

docker-build:
	@docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):dev .

run: build
	@./bin/$(BINARY) serve
