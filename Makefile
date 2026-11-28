BINARY := sshtash
BIN_DIR := bin
PKG     := ./cmd/sshtash

TOOLS_DIR     := tools
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint

.PHONY: build local serve run test bench vet lint tools tidy clean

build: ## Build the binary into bin/
	go build -o $(BIN_DIR)/$(BINARY) $(PKG)

# CONFIG=file runs with that configuration file; DATA=dir keeps the
# repositories in dir, over what the file says.
RUN_FLAGS = $(if $(CONFIG),--config $(CONFIG)) $(if $(DATA),--data $(DATA))

local: build ## Build and run the local TUI (CONFIG=file, DATA=dir)
	./$(BIN_DIR)/$(BINARY) local $(RUN_FLAGS)

serve: build ## Build and run the SSH server (CONFIG=file, DATA=dir)
	./$(BIN_DIR)/$(BINARY) serve $(RUN_FLAGS)

run: ## Run without producing a binary (pass ARGS=...)
	go run $(PKG) $(ARGS)

test: ## Run tests; the git and ssh ones must run, not skip
	SSHTASH_REQUIRE_GIT=1 go test ./...

bench: ## Run benchmarks (pass BENCH=regexp to pick some)
	go test -run '^$$' -bench '$(or $(BENCH),.)' -benchmem ./...

vet: ## Run go vet
	go vet ./...

lint: $(GOLANGCI_LINT) ## Run golangci-lint
	$(GOLANGCI_LINT) run ./...

tools: ## Install dev tools
	./$(TOOLS_DIR)/install.sh

tidy: ## Tidy module dependencies
	go mod tidy

clean: ## Remove build output
	rm -rf $(BIN_DIR) dist
