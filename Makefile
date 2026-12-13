.PHONY: build clean test test-db fmt lint docker-build run

BINARY  ?= zenith-console
IMAGE   ?= ghcr.io/divmora/zenith-console
VERSION ?= 0.0.0-dev
LDFLAGS := -s -w -X github.com/divmora/zenith-console/internal/version.Version=$(VERSION)

build:
	@go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/zenith-console

clean:
	@rm -rf bin/ dist/ coverage.out coverage.html

test:
	@go test -race ./...

# PostgreSQL integration tests against a throwaway container.
test-db:
	@docker run -d --rm --name zc-test-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=zc -p 127.0.0.1:55438:5432 postgres:17 >/dev/null
	@until docker exec zc-test-pg pg_isready -U postgres -q; do sleep 1; done
	@ZENITH_CONSOLE_TEST_DATABASE_URL=postgres://postgres:test@127.0.0.1:55438/zc go test -race -count=1 ./... ; s=$$?; docker stop zc-test-pg >/dev/null; exit $$s

fmt:
	@gofmt -w .

lint:
	@golangci-lint run ./... || go vet ./...

docker-build:
	@docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):dev .

run: build
	@./bin/$(BINARY) serve
