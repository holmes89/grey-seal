.PHONY: test test-integration test-e2e test-all lint vet generate build coverage coverage-integration coverage-html coverage-html-integration deadcode hooks agent-image agent-image-smoke

test:
	go test -race ./...

test-integration:
	go test -race -tags=integration ./...

test-e2e:
	go test -race -tags=e2e ./...

test-all:
	go test -race -tags="integration e2e" ./...

lint:
	golangci-lint run ./...

vet:
	go vet ./...

generate:
	go run github.com/vektra/mockery/v2@latest --config .mockery.yaml

build:
	go build -o bin/api ./cmd/api

coverage:
	go test -race -coverprofile=coverage.unit.out -covermode=atomic ./...
	go tool cover -func=coverage.unit.out

coverage-integration:
	go test -race -tags=integration -coverprofile=coverage.integration.out -covermode=atomic ./...
	go tool cover -func=coverage.integration.out

coverage-html: coverage
	go tool cover -html=coverage.unit.out -o coverage.html
	@echo "Report: coverage.html"

coverage-html-integration: coverage-integration
	go tool cover -html=coverage.integration.out -o coverage.integration.html
	@echo "Report: coverage.integration.html"

deadcode:
	go run golang.org/x/tools/cmd/deadcode@latest -test ./...

hooks:
	git config core.hooksPath .githooks
	chmod +x .githooks/pre-commit .githooks/pre-push

# greyseal-agent image (docker/greyseal-agent). Pins come from versions.env;
# the user ID, group ID, name and home path come from the host so files the
# agent writes in a run's checkout keep the host's ownership.
include docker/greyseal-agent/versions.env
AGENT_IMAGE ?= greyseal-agent:$(AGENT_IMAGE_VERSION)
CONTAINER_RUNTIME ?= docker

agent-image:
	$(CONTAINER_RUNTIME) build \
		--build-arg AGENT_IMAGE_VERSION=$(AGENT_IMAGE_VERSION) \
		--build-arg GO_VERSION=$(GO_VERSION) \
		--build-arg NODE_VERSION=$(NODE_VERSION) \
		--build-arg GH_VERSION=$(GH_VERSION) \
		--build-arg GH_SHA256=$(GH_SHA256) \
		--build-arg OPENCODE_VERSION=$(OPENCODE_VERSION) \
		--build-arg OPENCODE_SHA256=$(OPENCODE_SHA256) \
		--build-arg USER_UID=$$(id -u) \
		--build-arg USER_GID=$$(id -g) \
		--build-arg USER_NAME=$$(id -un) \
		--build-arg USER_HOME=$(HOME) \
		-t $(AGENT_IMAGE) docker/greyseal-agent

agent-image-smoke:
	CONTAINER_RUNTIME=$(CONTAINER_RUNTIME) docker/greyseal-agent/smoke.sh $(AGENT_IMAGE)
