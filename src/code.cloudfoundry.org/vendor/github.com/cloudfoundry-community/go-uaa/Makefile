
.PHONY: all
all: format test build  ## Refresh generated files, format, test, and build

GO_BUILD = go build $(GO_BUILD_FLAGS) ./...
GO_TEST := go run github.com/onsi/ginkgo/v2/ginkgo -v -r --randomize-suites --randomize-all -race

GENERATED_MODELS := client group identityzone mfaprovider user
GENERATED_FILES := $(foreach model,$(GENERATED_MODELS),generated_$(model).go generated_$(model)_test.go)
GENERATOR_INPUTS := api.go go.mod go.sum clients.go groups.go identity_zones.go mfa_provider.go users.go \
                   generator/generator.go generator/model.gotemplate generator/spec.gotemplate

.PHONY: generate
generate:  ## Regenerate missing or stale Go files
	@for output in $(GENERATED_FILES); do \
		if [ ! -f "$$output" ]; then exec go generate .; fi; \
		for input in $(GENERATOR_INPUTS); do \
			if [ "$$input" -nt "$$output" ]; then exec go generate .; fi; \
		done; \
	done

.PHONY: check-generated
check-generated:  ## Verify the checked-in generated Go files
	@set -e; \
	tmp_dir=$$(mktemp -d); \
	trap 'rm -rf "$$tmp_dir"' EXIT; \
	mkdir "$$tmp_dir/checked-in" "$$tmp_dir/regenerated"; \
	cp generated_*.go "$$tmp_dir/checked-in"; \
	go build -trimpath=false -o "$$tmp_dir/generate" ./generator/generator.go; \
	(cd "$$tmp_dir/regenerated" && "$$tmp_dir/generate"); \
	diff -ru "$$tmp_dir/checked-in" "$$tmp_dir/regenerated"

.PHONY: format
format: generate  ## Format Go Code
		go fmt ./...

.PHONY: test
test: generate  ## Run Ginkgo tests
		$(GO_TEST)

.PHONY: ci
ci: GO_BUILD_FLAGS := -v
ci: check-generated  ## Check generated files, build, and test
	$(GO_BUILD)
	$(GO_TEST)

.PHONY: build
build: generate  ## Build
		$(GO_BUILD)

.PHONY: help
help:  ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)
