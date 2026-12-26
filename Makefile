PROJECT := unobin-library-aws
DIR_ROOT := $(realpath $(CURDIR))
DIR_OUT  := _output
UID := $(shell id -u)
GID := $(shell id -g)

CTR_IMAGE_GO         := ghcr.io/cloudboss/docker.io/library/golang:1.27.5-alpine3.25
CTR_IMAGE_LINT       := ghcr.io/cloudboss/docker.io/golangci/golangci-lint:v2.15.0-alpine
CTR_IMAGE_FLOCI      := ghcr.io/cloudboss/docker.io/docker.io/floci/floci:2.5.0
CTR_IMAGE_MINISTACK  := ghcr.io/cloudboss/docker.io/ministackorg/ministack:1.5.43
CTR_IMAGE_MINISTACK_PATCHED := $(PROJECT)-ministack:1.5.43-codebuild

NETWORK         := $(PROJECT)-it
FLOCI_NAME      := $(PROJECT)-floci
MINISTACK_NAME  := $(PROJECT)-ministack

UNOBIN_VERSION := $(shell awk '$$0 ~ "github.com/cloudboss/unobin v" {print $$2}' go.mod)
DOCGEN ?= go tool docgen

HAS_COMMAND_DOCKER := $(DIR_OUT)/.command-docker
BUILD_INPUTS := $(shell find . \
	\( -path './$(DIR_OUT)' -o -path './.*' \) -prune -o -type f -print)

RUN_GO = docker run --rm \
	-v $(DIR_ROOT):/code:z \
	-u $(UID):$(GID) -w /code \
	-e USER=$(shell id -un) \
	-e GOPATH=/code/$(DIR_OUT)/go \
	-e GOCACHE=/code/$(DIR_OUT)/gocache \
	-e XDG_CACHE_HOME=/code/$(DIR_OUT)/xdg-cache \
	$(CTR_IMAGE_GO)

.DEFAULT_GOAL := help

.PHONY: help deps build docs lint emulators-down emulators-up \
	test vet test-integration-live test-integration-emulator

help:
	@echo 'Targets:'
	@echo '  emulators-down               Stop the emulator containers and remove the network.'
	@echo '  emulators-up                 Start the pinned Floci and MiniStack containers.'
	@echo '  deps                         Download Go module dependencies.'
	@echo '  build                        Build library packages.'
	@echo '  docs                         Generate the reference manual.'
	@echo '  test                         Run Go tests.'
	@echo '  vet                          Run go vet.'
	@echo '  test-integration-live        Run integration tests against real AWS (UNOBIN_AWS_LIVE=1).'
	@echo '  test-integration-emulator    Run integration tests against the emulators.'

$(DIR_OUT):
	@mkdir -p $(@)

$(DIR_OUT)/%/: | $(DIR_OUT)
	@mkdir -p $(@)

$(DIR_OUT)/.command-%: | $(DIR_OUT)
	@command -v $(*) >/dev/null 2>&1 && touch $(@) || \
		{ echo 'command $(*) is required' >&2; exit 1; }

HAS_COMMAND_CURL := $(DIR_OUT)/.command-curl

docs:
	@$(DOCGEN) --root $(DIR_ROOT) --collection docs/reference-libraries.json --out docs/reference

$(DIR_OUT)/.deps $(DIR_OUT)/.build test vet: \
		| $(HAS_COMMAND_DOCKER) $(DIR_OUT)/go/ $(DIR_OUT)/gocache/ $(DIR_OUT)/xdg-cache/

deps: $(DIR_OUT)/.deps

$(DIR_OUT)/.deps: Makefile go.mod $(wildcard go.sum) .
	@rm -f $(@)
	@$(RUN_GO) go mod download
	@touch $(@)

build: $(DIR_OUT)/.build

$(DIR_OUT)/.build: $(BUILD_INPUTS) $(DIR_OUT)/.deps
	@rm -f $(@)
	@$(RUN_GO) go build ./...
	@touch $(@)

test:
	@$(RUN_GO) go test -v ./...

vet:
	@$(RUN_GO) go vet ./...

lint:
	@docker run --rm \
		-v $(DIR_ROOT):/code:z \
		-v $(DIR_ROOT)/../unobin:/unobin:z \
		-w /code $(CTR_IMAGE_LINT) golangci-lint run -v ./...

emulators-up: | $(HAS_COMMAND_CURL)
	@docker build \
		--build-arg MINISTACK_IMAGE=$(CTR_IMAGE_MINISTACK) \
		-t $(CTR_IMAGE_MINISTACK_PATCHED) \
		tests/integration/emulators/ministack
	@docker network inspect $(NETWORK) >/dev/null 2>&1 \
		|| docker network create $(NETWORK) >/dev/null
	@docker run -d --rm \
		--name $(FLOCI_NAME) \
		--network $(NETWORK) \
		-p 4566:4566 \
		-v /var/run/docker.sock:/var/run/docker.sock \
		--security-opt label=type:container_runtime_t \
		-e DEBUG=1 \
		$(CTR_IMAGE_FLOCI) >/dev/null
	@docker run -d --rm \
		--name $(MINISTACK_NAME) \
		--network $(NETWORK) \
		-p 4567:4566 \
		-v /var/run/docker.sock:/var/run/docker.sock \
		--security-opt label=type:container_runtime_t \
		-e DEBUG=1 \
		$(CTR_IMAGE_MINISTACK_PATCHED) >/dev/null
	@i=0; while [ $${i} -lt 30 ]; do \
		if curl -fsS http://localhost:4566/_localstack/health >/dev/null 2>&1 \
			&& curl -fsS http://localhost:4567/_localstack/health >/dev/null 2>&1; then \
			exit 0; \
		fi; \
		i=$$((i + 1)); \
		sleep 1; \
	done; \
	echo 'emulators did not come up in 30s' >&2; \
	docker logs $(FLOCI_NAME); \
	docker logs $(MINISTACK_NAME); \
	exit 1

emulators-down:
	@docker rm -f $(FLOCI_NAME) >/dev/null 2>&1 || true
	@docker rm -f $(MINISTACK_NAME) >/dev/null 2>&1 || true
	@docker network rm $(NETWORK) >/dev/null 2>&1 || true

# Live tier passes through the AWS_* envs from the user's shell
# so existing credentials and region are honored.
test-integration-live: | $(DIR_OUT)/xdg-cache/
	@docker run --rm \
		-v $(DIR_ROOT):/code:z \
		-v $(DIR_ROOT)/$(DIR_OUT)/xdg-cache:/awshome/.cache:z \
		-v $(HOME)/.aws:/awshome/.aws:ro,z \
		-u $(UID):$(GID) \
		-w /code \
		-e HOME=/awshome \
		-e GOPATH=/code/$(DIR_OUT)/go \
		-e GOCACHE=/code/$(DIR_OUT)/gocache \
		-e UNOBIN_VERSION=$(UNOBIN_VERSION) \
		-e SCENARIO \
		-e UNOBIN_AWS_LIVE \
		-e AWS_ACCESS_KEY_ID \
		-e AWS_SECRET_ACCESS_KEY \
		-e AWS_SESSION_TOKEN \
		-e AWS_PROFILE \
		-e AWS_REGION \
		-e AWS_DEFAULT_REGION \
		$(CTR_IMAGE_GO) sh -c './tests/integration/run.sh live'

test-integration-emulator: | $(DIR_OUT)/xdg-cache/
	@if [ -n "$(SCENARIO)" ] && \
		[ -f "$(DIR_ROOT)/tests/integration/scenarios/$(SCENARIO)/.skip-emulator" ]; then \
		UNOBIN_VERSION=$(UNOBIN_VERSION) SCENARIO="$(SCENARIO)" \
			./tests/integration/run.sh emulator; \
	else \
		$(MAKE) emulators-up || exit $${?}; \
		docker run --rm \
			--network $(NETWORK) \
			-v $(DIR_ROOT):/code:z \
			-v $(DIR_ROOT)/$(DIR_OUT)/xdg-cache:/.cache:z \
			-u $(UID):$(GID) \
			-w /code \
			-e GOPATH=/code/$(DIR_OUT)/go \
			-e GOCACHE=/code/$(DIR_OUT)/gocache \
			-e UNOBIN_VERSION=$(UNOBIN_VERSION) \
			-e SCENARIO \
			-e FLOCI_ENDPOINT=http://$(FLOCI_NAME):4566 \
			-e MINISTACK_ENDPOINT=http://$(MINISTACK_NAME):4566 \
			$(CTR_IMAGE_GO) sh -c './tests/integration/run.sh emulator'; \
		RC=$${?}; \
		$(MAKE) emulators-down; \
		exit $${RC}; \
	fi
