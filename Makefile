# MLBB Draft — common build and test tasks.
# On Windows without make, run the equivalent commands from README.md.

GO ?= go
IMAGE ?= mlbb-draft:latest

ifeq ($(OS),Windows_NT)
BIN := bin/mlbb-draft.exe
else
BIN := bin/mlbb-draft
endif

.PHONY: all build run test test-race vet fmt fmt-check clean docker docker-up docker-down import-heroes optimize

all: build

## build: compile a single static binary (CGO disabled) into bin/.
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o $(BIN) ./cmd/mlbb-draft

## run: build and start the server on the current directory's ./data (port 3000 by default).
run: build
	$(BIN) serve

## test: run the whole test suite.
test:
	$(GO) test ./... -count=1

## test-race: run the whole test suite under the race detector (needs a C compiler).
test-race:
	CGO_ENABLED=1 $(GO) test -race ./... -count=1

## vet: run go vet on every package.
vet:
	$(GO) vet ./...

## fmt: format all Go sources.
fmt:
	gofmt -w .

## fmt-check: fail if any Go file needs formatting.
fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi

## docker: build the container image.
docker:
	docker build -t $(IMAGE) .

## docker-up: build and start the container in the background.
docker-up:
	docker compose up -d --build

## docker-down: stop and remove the container (the named data volume is kept).
docker-down:
	docker compose down

## import-heroes: refresh the hero roster and portraits in ./data.
import-heroes:
	$(GO) run ./cmd/mlbb-draft import-heroes --data ./data

## optimize: recompress every stored image in ./data and rewrite references.
optimize:
	$(GO) run ./cmd/mlbb-draft optimize --data ./data

## clean: remove build output.
clean:
	rm -rf bin
