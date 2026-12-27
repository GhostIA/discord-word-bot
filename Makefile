BINARY  := bin/discord-counter
PACKAGE := ./cmd/discord-counter
IMAGE   ?= discord-counter
# Platforms of the multi-platform image.
PLATFORMS ?= linux/amd64,linux/arm64,linux/ppc64le,linux/riscv64,linux/loong64
# Name of the Incus container and image.
INCUS_NAME ?= discord-counter
# Extra arguments for the bot, for example: make run ARGS="--word hello"
ARGS    ?=

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "%-17s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: build
build: ## Build the bot into bin/
	go build -o $(BINARY) $(PACKAGE)

.PHONY: run
run: build ## Build and run the bot; pass flags with ARGS="..."
	@$(BINARY) $(ARGS)

.PHONY: test
test: ## Run the tests with the race detector
	go test -race ./...

.PHONY: test-live
test-live: ## Test against the real Discord with a test bot's token
	@set -a; if [ -f .env ]; then . ./.env; fi; set +a; \
	go test -tags live -race -count=1 -run '^TestLive$$' ./cmd/discord-counter

.PHONY: cover
cover: ## Run the tests and show the coverage of each function
	@mkdir -p bin
	go test -coverprofile=bin/cover.out ./...
	go tool cover -func=bin/cover.out

.PHONY: fmt
fmt: ## Format the code
	gofmt -w cmd internal

.PHONY: check
check: ## Check formatting, go vet and go.mod without changing anything
	@files="$$(gofmt -l cmd internal)"; \
	if [ -n "$$files" ]; then echo "Not formatted, run make fmt:"; echo "$$files"; exit 1; fi
	go vet ./...
	go vet -tags live ./...
	go mod tidy -diff

.PHONY: clean
clean: ## Delete build output; keeps your config and counts
	rm -rf bin

.PHONY: docker-build
docker-build: ## Build the Docker image for this machine
	docker build -t $(IMAGE) .

.PHONY: docker-build-all
docker-build-all: ## Build the Docker image for every platform
	docker build --platform $(PLATFORMS) -t $(IMAGE) .

.PHONY: docker-push
docker-push: ## Build for every platform and push to IMAGE=registry/name
	@case "$(IMAGE)" in */*) ;; *) echo "Set IMAGE, for example IMAGE=ghcr.io/you/discord-counter"; exit 1;; esac
	docker build --platform $(PLATFORMS) -t $(IMAGE) --push .

.PHONY: docker-up
docker-up: ## Build the image and start the bot in the background
	docker compose up -d --build

.PHONY: docker-logs
docker-logs: ## Follow the container's logs
	docker compose logs -f

.PHONY: docker-down
docker-down: ## Stop the container; keeps the counts
	docker compose down

.PHONY: incus-build
incus-build: ## Build Incus image files for every platform into bin/incus
	docker build --target incus --platform $(PLATFORMS) \
		--output type=local,dest=bin/incus,platform-split=false .

.PHONY: incus-up
incus-up: ## Start the bot in Incus from the files in bin/incus
	@./incus/up.sh $(INCUS_NAME) bin/incus

.PHONY: incus-logs
incus-logs: ## Follow the Incus container's logs
	incus exec $(INCUS_NAME) -- tail -n 50 -F /var/log/discord-counter.log

.PHONY: incus-down
incus-down: ## Stop and delete the Incus container; keeps the counts
	incus stop $(INCUS_NAME)
	incus delete $(INCUS_NAME)

.PHONY: proxmox-build
proxmox-build: ## Build Proxmox templates for every platform into bin/proxmox
	docker build --target proxmox --platform $(PLATFORMS) \
		--output type=local,dest=bin/proxmox,platform-split=false .
	cp proxmox/up.sh bin/proxmox/
