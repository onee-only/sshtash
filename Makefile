BINARY := sshtash
BIN_DIR := bin
PKG     := ./cmd/sshtash

TOOLS_DIR     := tools
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint
GOCREDITS     := $(TOOLS_DIR)/gocredits
GO_LICENSES   := $(TOOLS_DIR)/go-licenses

.PHONY: build mail-daemon plugins-known dev-config local serve run test bench vet lint credits credits-check licenses-check tools tidy clean

# PLUGINS="a b" builds those plugins in (see package plugin); PLUGINS=all,
# every one. Each is built with its tag, plugin_<name>.
comma := ,
empty :=
space := $(empty) $(empty)
PLUGIN_TAGS = $(if $(filter all,$(PLUGINS)),plugin_all,$(patsubst %,plugin_%,$(PLUGINS)))
TAGS = $(if $(strip $(PLUGINS)),-tags $(subst $(space),$(comma),$(strip $(PLUGIN_TAGS))))

build: plugins-known ## Build the binary into bin/ (PLUGINS="a b", or all)
	go build $(TAGS) -o $(BIN_DIR)/$(BINARY) $(PKG)

mail-daemon: ## Build the mail plugin's daemon, sshtash-mail, into bin/
	go build -o $(BIN_DIR)/sshtash-mail ./internal/plugin/mail/cmd/sshtash-mail

# A tag that names no plugin would be ignored: refuse it instead.
plugins-known:
	@for p in $(filter-out all,$(PLUGINS)); do \
		test -f internal/plugin/$$p/register.go || { echo "PLUGINS: no plugin $$p (no internal/plugin/$$p/register.go)" >&2; exit 1; }; \
	done

# CONFIG=file runs with that configuration file, by default
# tests/sshtash.dev.toml: the host key and the data under .temp/, and
# loopback is the admin. To it each plugin built in adds its own part,
# internal/plugin/<name>/dev.toml, in .temp/sshtash.dev.toml. DATA=dir
# keeps the repositories in dir, over what the file says.
DEV_CONFIG := tests/sshtash.dev.toml
PLUGIN_NAMES = $(if $(filter all,$(PLUGINS)),$(patsubst internal/plugin/%/register.go,%,$(wildcard internal/plugin/*/register.go)),$(PLUGINS))
DEV_PLUGIN_CONFIGS = $(if $(CONFIG),,$(wildcard $(patsubst %,internal/plugin/%/dev.toml,$(PLUGIN_NAMES))))
RUN_CONFIG = $(or $(CONFIG),$(if $(DEV_PLUGIN_CONFIGS),.temp/sshtash.dev.toml,$(DEV_CONFIG)))
RUN_FLAGS = --config $(RUN_CONFIG) $(if $(DATA),--data $(DATA))

local: build dev-config ## Build and run the local TUI (CONFIG=file, default tests/sshtash.dev.toml and the plugins'; DATA=dir)
	./$(BIN_DIR)/$(BINARY) local $(RUN_FLAGS)

serve: build dev-config ## Build and run the SSH server (CONFIG=file, default tests/sshtash.dev.toml and the plugins'; DATA=dir)
	./$(BIN_DIR)/$(BINARY) serve $(RUN_FLAGS)

# The plugins' parts each hold their own tables alone, so one after another
# they are one file.
dev-config:
	$(if $(DEV_PLUGIN_CONFIGS),@mkdir -p .temp && cat $(DEV_CONFIG) $(DEV_PLUGIN_CONFIGS) > .temp/sshtash.dev.toml)

run: plugins-known ## Run without producing a binary (pass ARGS=..., PLUGINS=...)
	go run $(TAGS) $(PKG) $(ARGS)

# The tests, vet and lint see every plugin: those built in by a tag alone
# are code too.
# Each benchmark is run once as well, so one that no longer runs is told
# of here, not when it is next timed.
test: ## Run tests, every plugin's; the git and ssh ones must run, not skip
	SSHTASH_REQUIRE_GIT=1 go test -tags plugin_all ./...
	go test -tags plugin_all -run '^$$' -bench . -benchtime 1x ./...

bench: ## Run benchmarks (pass BENCH=regexp to pick some)
	go test -tags plugin_all -run '^$$' -bench '$(or $(BENCH),.)' -benchmem ./...

vet: ## Run go vet, on every plugin too
	go vet -tags plugin_all ./...

lint: $(GOLANGCI_LINT) credits-check licenses-check ## Run golangci-lint, and check the dependencies' licenses
	$(GOLANGCI_LINT) run --build-tags plugin_all ./...

credits: $(GOCREDITS) ## Write the dependencies' notices (assets/license, internal/plugin/mail/CREDITS)
	GOCREDITS=$(abspath $(GOCREDITS)) go generate ./assets/license

# The notices are as the dependencies are: make credits writes them anew.
credits-check: $(GOCREDITS)
	cd assets/license && GOCREDITS=$(abspath $(GOCREDITS)) go run gen.go -check

# No dependency the binaries are built with has a license that asks more
# than a notice (or none known). Its warnings, of assembly it cannot read,
# are not shown.
licenses-check: $(GO_LICENSES)
	GOFLAGS=-tags=plugin_all $(GO_LICENSES) check $(PKG) ./internal/plugin/mail/cmd/sshtash-mail \
		--ignore github.com/onee-only/sshtash \
		--disallowed_types=forbidden,restricted,reciprocal,unknown \
		--logtostderr=false --stderrthreshold=ERROR --log_file=/dev/null

tools: ## Install dev tools
	./$(TOOLS_DIR)/install.sh

tidy: ## Tidy module dependencies
	go mod tidy

clean: ## Remove build output
	rm -rf $(BIN_DIR) dist
