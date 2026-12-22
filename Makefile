# Source test-resources/.env if it exists. This avoids having to repeat settings from test-resources/.env on the command
# line when calling make directly. If test-resources/.env does not exist, the -include instruction will be silently
# ignored.
-include test-resources/.env

# Use the local Helm chart sources by default, can be overridden with a chart referencing a remote repository,
# for example dash0-operator/dash0-operator. The remote repository needs to have been installed previously, e.g. via
# helm repo add dash0-operator https://dash0hq.github.io/dash0-operator && helm repo update
OPERATOR_HELM_CHART ?= helm-chart/dash0-operator

# Variables for all operator container images:

# Use "localhost:5001/" for the local registry, leave empty for local images on Docker Desktop, set to any registry
# path (e.g., "ghcr.io/dash0hq/") for remote images.
IMAGE_REPOSITORY_PREFIX ?= ""

# Use "latest" for local dev, specific tag for CI/remote registries
IMAGE_TAG ?= latest

# Use "Always" when using a local registry, use "Never" for local images on Docker Desktop, use "" (empty) to let
# Kubernetes decide the pull policy for remote images.
PULL_POLICY ?= Always

CONTROLLER_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)operator-controller
CONTROLLER_IMAGE_TAG ?= $(IMAGE_TAG)
CONTROLLER_IMAGE ?= $(CONTROLLER_IMAGE_REPOSITORY):$(CONTROLLER_IMAGE_TAG)
CONTROLLER_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

INSTRUMENTATION_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)instrumentation
INSTRUMENTATION_IMAGE_TAG ?= $(IMAGE_TAG)
INSTRUMENTATION_IMAGE ?= $(INSTRUMENTATION_IMAGE_REPOSITORY):$(INSTRUMENTATION_IMAGE_TAG)
INSTRUMENTATION_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

COLLECTOR_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)collector
COLLECTOR_IMAGE_TAG ?= $(IMAGE_TAG)
COLLECTOR_IMAGE ?= $(COLLECTOR_IMAGE_REPOSITORY):$(COLLECTOR_IMAGE_TAG)
COLLECTOR_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

CONFIGURATION_RELOADER_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)configuration-reloader
CONFIGURATION_RELOADER_IMAGE_TAG ?= $(IMAGE_TAG)
CONFIGURATION_RELOADER_IMAGE ?= $(CONFIGURATION_RELOADER_IMAGE_REPOSITORY):$(CONFIGURATION_RELOADER_IMAGE_TAG)
CONFIGURATION_RELOADER_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)filelog-offset-sync
FILELOG_OFFSET_SYNC_IMAGE_TAG ?= $(IMAGE_TAG)
FILELOG_OFFSET_SYNC_IMAGE ?= $(FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY):$(FILELOG_OFFSET_SYNC_IMAGE_TAG)
FILELOG_OFFSET_SYNC_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)filelog-offset-volume-ownership
FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG ?= $(IMAGE_TAG)
FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE ?= $(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY):$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG)
FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

TARGET_ALLOCATOR_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)target-allocator
TARGET_ALLOCATOR_IMAGE_TAG ?= $(IMAGE_TAG)
TARGET_ALLOCATOR_IMAGE ?= $(TARGET_ALLOCATOR_IMAGE_REPOSITORY):$(TARGET_ALLOCATOR_IMAGE_TAG)
TARGET_ALLOCATOR_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

SIGNAL_CONTROL_COLLECTOR_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)signal-control-collector
SIGNAL_CONTROL_COLLECTOR_IMAGE_TAG ?= $(IMAGE_TAG)
SIGNAL_CONTROL_COLLECTOR_IMAGE ?= $(SIGNAL_CONTROL_COLLECTOR_IMAGE_REPOSITORY):$(SIGNAL_CONTROL_COLLECTOR_IMAGE_TAG)
SIGNAL_CONTROL_COLLECTOR_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

EDGE_PROXY_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)edge-proxy
EDGE_PROXY_IMAGE_TAG ?= $(IMAGE_TAG)
EDGE_PROXY_IMAGE ?= $(EDGE_PROXY_IMAGE_REPOSITORY):$(EDGE_PROXY_IMAGE_TAG)
EDGE_PROXY_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

KUBECTL_CONNECTOR_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)kubectl-connector
KUBECTL_CONNECTOR_IMAGE_TAG ?= $(IMAGE_TAG)
KUBECTL_CONNECTOR_IMAGE ?= $(KUBECTL_CONNECTOR_IMAGE_REPOSITORY):$(KUBECTL_CONNECTOR_IMAGE_TAG)
KUBECTL_CONNECTOR_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

DEBUGINFO_PROXY_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)debuginfo-proxy
DEBUGINFO_PROXY_IMAGE_TAG ?= $(IMAGE_TAG)
DEBUGINFO_PROXY_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

# Variables for test application container images:

TEST_IMAGE_REPOSITORY_PREFIX ?= $(IMAGE_REPOSITORY_PREFIX)
TEST_IMAGE_TAG ?= latest
TEST_IMAGE_PULL_POLICY ?= $(PULL_POLICY)

TEST_APP_DOTNET_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-dotnet-test-app
TEST_APP_DOTNET_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_DOTNET_6_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-dotnet-6-test-app
TEST_APP_DOTNET_6_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_DOTNET_8_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-dotnet-8-test-app
TEST_APP_DOTNET_8_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_JVM_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-jvm-spring-boot-test-app
TEST_APP_JVM_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_NODEJS_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-nodejs-20-express-test-app
TEST_APP_NODEJS_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_PYTHON_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-python-flask-test-app
TEST_APP_PYTHON_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TEST_APP_RUBY_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-operator-ruby-rails-test-app
TEST_APP_RUBY_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

# Variables for additional container images used in end-to-end tests:

DASH0_API_MOCK_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)dash0-api-mock
DASH0_API_MOCK_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

DECISION_MAKER_MOCK_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)decision-maker-mock
DECISION_MAKER_MOCK_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

CONTROL_PLANE_MOCK_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)control-plane-mock
CONTROL_PLANE_MOCK_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

OUTBOUND_CONNECTOR_MOCK_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)outbound-connector-mock
OUTBOUND_CONNECTOR_MOCK_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

TELEMETRY_MATCHER_IMAGE_REPOSITORY ?= $(TEST_IMAGE_REPOSITORY_PREFIX)telemetry-matcher
TELEMETRY_MATCHER_IMAGE_TAG ?= $(TEST_IMAGE_TAG)

# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by envtest binary.
# Maintenance note: Keep this in sync with EnvtestK8sVersion in test/util/constants.go.
ENVTEST_K8S_VERSION = 1.34.1

GINKGO_FOCUS ?=
# Only used by test-e2e: a Ginkgo label filter, the path of a JSON report to write, and the suite to run, which is either
# a directory or a suite that has been compiled beforehand with `ginkgo build` (e.g. e2e.test). Both paths are relative
# to test/e2e.
GINKGO_LABEL_FILTER ?=
GINKGO_JSON_REPORT ?=
GINKGO_SUITE ?= .

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd:allowDangerousTypes=true webhook paths="./api/..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: go-fix
go-fix: ## Run go fix against code.
	go fix ./...

.PHONY: test
test: go-unit-tests helm-unit-tests ## Run all unit tests (Go, Helm chart unit tests).

.PHONY: go-unit-tests
go-unit-tests: common-package-unit-tests nodeuid-package-unit-tests operator-manager-unit-tests kubectl-connector-unit-tests collector-telemetry-unit-tests collector-file-provider-unit-tests collector-k8sinventory-unit-tests collector-watch-stall-tests configreloader-unit-tests debuginfo-proxy-unit-tests filelog-offset-sync-unit-tests ## Run the Go unit tests for all packages.

.PHONY: operator-manager-unit-tests
operator-manager-unit-tests: manifests generate fmt vet envtest ## Run the Go unit tests for the operator code.
ifdef GINKGO_FOCUS
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test $$(go list ./... | grep -v -e /e2e) -race -ginkgo.focus="$(GINKGO_FOCUS)" -coverprofile cover.out
else
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test $$(go list ./... | grep -v -e /e2e) -race -coverprofile cover.out
endif

.PHONY: common-package-unit-tests
common-package-unit-tests: ## Run the Go unit tests for the common package (code shared between operator manager and other images, i.e. config-reloader, filelogoffsetsync).
	go test -race github.com/dash0hq/dash0-operator/images/pkg/common

.PHONY: nodeuid-package-unit-tests
nodeuid-package-unit-tests: ## Run the Go unit tests for the nodeuid package (shared between the operator manager, the other images, and the collector's internal-telemetry factory).
	cd images/pkg/nodeuid && go test -race ./...

.PHONY: kubectl-connector-unit-tests
kubectl-connector-unit-tests: ## Run the Go unit tests for the kubectl connector image Go app.
	cd images/kubectl-connector/src && go test -race ./...

.PHONY: collector-telemetry-unit-tests
collector-telemetry-unit-tests: ## Run the Go unit tests for the collector image's custom internal-telemetry factory.
	cd images/collector/src/telemetry && go test -race ./...

.PHONY: collector-file-provider-unit-tests
collector-file-provider-unit-tests: ## Run the Go unit tests for the collector image's file provider.
	cd images/collector/src/fileprovider && go test -race ./...

.PHONY: collector-k8sinventory-patched
collector-k8sinventory-patched: ## Generate the patched copy of the contrib module internal/k8sinventory, see images/collector/src/k8sinventory-patch/README.md.
	images/collector/src/k8sinventory-patch/prepare-patched-k8sinventory.sh images/collector/src/builder/config.yaml images/collector/src/k8sinventory

.PHONY: collector-k8sinventory-unit-tests
collector-k8sinventory-unit-tests: collector-k8sinventory-patched ## Run the Go unit tests for the collector image's patched copy of the contrib module internal/k8sinventory.
	cd images/collector/src/k8sinventory && go test -race ./...

.PHONY: collector-watch-stall-tests
collector-watch-stall-tests: collector-k8sinventory-patched ## Run the tests that check that the k8s_events and k8s_objects receivers recover from a stalled watch (takes about a minute).
	cd images/collector/src/watchstalltest && go test -race ./...

.PHONY: configreloader-unit-tests
configreloader-unit-tests: ## Run the Go unit tests for the configuration reloader image Go app.
	cd images/configreloader/src && go test -race ./...

.PHONY: debuginfo-proxy-unit-tests
debuginfo-proxy-unit-tests: ## Run the debuginfo upload proxy tests.
	cd images/debuginfo-proxy/src && go test -race ./...

.PHONY: filelog-offset-sync-unit-tests
filelog-offset-sync-unit-tests: ## Run the Go unit tests for the filelog offset sync image Go app.
	cd images/filelogoffsetsync/src && go test -race ./...

.PHONY: helm-unit-tests
helm-unit-tests: ## Run the Helm chart unit tests.
	cd helm-chart/dash0-operator && helm unittest -f 'tests/**/*.yaml' .

.PHONY: build-all-test-e2e
build-all-test-e2e: all-images test-e2e ## Builds (but does not push) all container images, then runs the end-to-end tests.

.PHONY: build-all-push-all-test-e2e
build-all-push-all-test-e2e: all-images push-all-images test-e2e ## Builds and pushes all container images, then runs the end-to-end tests.

# Invoking ginkgo via go run makes sure we use the version from go.mod and not a version installed globally, which
# would be used when simply running `ginkgo -v test/e2e`. An alternative would be to invoke ginkgo via go test, that
# is, `go test ./test/e2e/ -v -ginkgo.v`, but that would require us to manage go test's timeout (via the -timeout
# flag), and ginkgo's own timeout.
# --fail-on-empty makes a GINKGO_FOCUS or GINKGO_LABEL_FILTER that matches no spec fail the run instead of passing
# silently, (?i) makes the focus case-insensitive.
.PHONY: test-e2e
test-e2e: ## Run the end-to-end tests. When testing local code, container images should be built beforehand (or use target build-all-test-e2e).
	cd test/e2e && go run github.com/onsi/ginkgo/v2/ginkgo -v --timeout=90m --fail-on-empty \
		$(if $(GINKGO_FOCUS),-focus="(?i)$(GINKGO_FOCUS)") \
		$(if $(GINKGO_LABEL_FILTER),--label-filter="$(GINKGO_LABEL_FILTER)") \
		$(if $(GINKGO_JSON_REPORT),--json-report="$(GINKGO_JSON_REPORT)") \
		$(GINKGO_SUITE)

# Validates every collector configuration the operator can render against the collector binary, which rejects settings
# the OpenTelemetry collector project has removed or renamed. Requires the operator's custom collector image, build it
# with `make image-collector` beforehand or point COLLECTOR_IMAGE at an existing image. The SignalControl Edge collector
# image is not built in this repository: by default the test uses the image pinned in the Helm chart's values.yaml
# (operator.signalControlCollectorImage) and pulls it if it is missing, since that is the image all users run. Set
# SIGNAL_CONTROL_COLLECTOR_IMAGE_OVERRIDE to validate against a different one.
.PHONY: collector-configs-validate
collector-configs-validate: ## Validate the collector configurations the operator can render against their respective collector binaries.
	@if ! docker image inspect $(COLLECTOR_IMAGE) > /dev/null 2>&1; then \
	  echo "error: the collector image $(COLLECTOR_IMAGE) does not exist locally, build it via \`make image-collector\` or set COLLECTOR_IMAGE to an existing image."; \
	  exit 1; \
	fi
	RUN_COLLECTOR_CONFIGS_VALIDATION=true \
	DASH0_COLLECTOR_IMAGE=$(COLLECTOR_IMAGE) \
	DASH0_SIGNAL_CONTROL_COLLECTOR_IMAGE=$(SIGNAL_CONTROL_COLLECTOR_IMAGE_OVERRIDE) \
	go test ./internal/collectors/otelcolresources/ \
	  -run TestCollectorConfigurationsAreAcceptedByTheCollector -count=1 -v

GOLANGCI_LINT = $(shell pwd)/bin/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.14.0
golangci-lint-install:
	@if test -x $(GOLANGCI_LINT) && [ "$$($(GOLANGCI_LINT) version --short)" != "$(GOLANGCI_LINT_VERSION:v%=%)" ]; then \
		echo "$(GOLANGCI_LINT) version is not expected $(GOLANGCI_LINT_VERSION). Removing it before installing."; \
		rm -f $(GOLANGCI_LINT); \
	fi
	@[ -f $(GOLANGCI_LINT) ] || { \
	set -e ;\
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh | sh -s -- -b $(shell dirname $(GOLANGCI_LINT)) $(GOLANGCI_LINT_VERSION) ;\
	}

.PHONY: golangci-lint
golangci-lint: golangci-lint-install collector-k8sinventory-patched ## Run static code analysis for Go code.
	@echo "-------------------------------- (linting Go code)"
	@set -eo pipefail; \
	while IFS= read -r -d '' f; do \
		dir=$$(dirname "$$f"); echo $$dir; \
		(cd "$$dir" && $(GOLANGCI_LINT) run); \
	done < <(find . -maxdepth 5 -type f -name go.mod -not -path ./images/collector/src/k8sinventory/\* -print0)

.PHONY: golangci-lint-fix
golangci-lint-fix: golangci-lint-install collector-k8sinventory-patched ## Run static code analysis for Go code and fix issues automatically.
	@set -eo pipefail; \
	while IFS= read -r -d '' f; do \
		dir=$$(dirname "$$f"); echo $$dir; \
		(cd "$$dir" && $(GOLANGCI_LINT) run --fix); \
	done < <(find . -maxdepth 5 -type f -name go.mod -not -path ./images/collector/src/k8sinventory/\* -print0)

.PHONY: go-mod-tidy
go-mod-tidy: collector-k8sinventory-patched ## Run go mod tidy for all modules
	@echo "-------------------------------- (running go mod tidy for all modules)"
	@set -eo pipefail; \
	while IFS= read -r -d '' f; do \
		dir=$$(dirname "$$f"); echo $$dir; \
		(cd "$$dir" && GOBIN=$(LOCALBIN) go mod tidy); \
	done < <(find . -maxdepth 5 -type f -name go.mod -not -path ./images/collector/src/k8sinventory/\* -print0)

.PHONY: ginkgo-suite-check
ginkgo-suite-check: ## Check whether every package with Ginkgo specs has a suite bootstrap.
	@echo "-------------------------------- (verifying every package with Ginkgo specs has a suite bootstrap)"
	./test-resources/bin/ginkgo-suite-check.sh

.PHONY: internal-config-map-lint
internal-config-map-lint: ## Verify config map templates for resources managed by the collector.
	@if grep -ne '[[:space:]]$$' internal/collectors/otelcolresources/daemonset.config.yaml.template; then \
	  echo "error: internal/collectors/otelcolresources/daemonset.config.yaml.template contains whitespace followed by a new line in the line printed above. Remove the offending characters."; \
	  exit 1; \
	fi
	@if grep -ne '[[:space:]]$$' internal/collectors/otelcolresources/deployment.config.yaml.template; then \
	  echo "error: internal/collectors/otelcolresources/deployment.config.yaml.template contains whitespace followed by a new line in the line printed above. Remove the offending characters."; \
	  exit 1; \
	fi

define lint_helm_chart
$(eval HELM_LINT_OUTPUT=$(shell helm lint --quiet $(1)))
if [ -n "$(HELM_LINT_OUTPUT)" ]; then \
  echo helm lint found issues: ; \
  echo "$(HELM_LINT_OUTPUT)" ; \
  exit 1; \
fi
endef

.PHONY: helm-chart-lint
helm-chart-lint: ## Run static code analysis for the Helm chart templates.
	@echo "-------------------------------- (linting Helm charts)"
	@$(call lint_helm_chart,helm-chart/dash0-operator)
	@$(call lint_helm_chart,test-resources/dotnet/helm-chart)
	@$(call lint_helm_chart,test-resources/jvm/spring-boot/helm-chart)
	@$(call lint_helm_chart,test-resources/node.js/express/helm-chart)
	@$(call lint_helm_chart,test-resources/python/flask/helm-chart)
	@$(call lint_helm_chart,test-resources/ruby/rails/helm-chart)
	@$(call lint_helm_chart,test/e2e/dash0-api-mock/helm-chart)
	@$(call lint_helm_chart,test/e2e/control-plane-mock/helm-chart)
	@$(call lint_helm_chart,test/e2e/decision-maker-mock/helm-chart)
	@$(call lint_helm_chart,test/e2e/outbound-connector-mock/helm-chart)
	@$(call lint_helm_chart,test/e2e/otlp-sink/helm-chart)

.PHONY: shellcheck-check-installed
shellcheck-check-installed:
	@set +x
	@if ! shellcheck --version > /dev/null; then \
	echo "error: shellcheck is not installed. See https://github.com/koalaman/shellcheck?tab=readme-ov-file#installing for installation instructions."; \
	exit 1; \
	fi

.PHONY: shellcheck-lint
shellcheck-lint: shellcheck-check-installed ## Run static code analysis for all shell scripts.
	@echo "-------------------------------- (linting shell scripts)"
	find . -name \*.sh \
	  -not -path ./images/collector/opentelemetry-collector/\* \
	  -not -path ./images/collector/opentelemetry-collector-contrib/\* \
	  | xargs shellcheck -x

JACTIONLINT = $(shell pwd)/bin/jactionlint
JACTIONLINT_VERSION ?= v2.1.0
.PHONY: jactionlint-install
jactionlint-install:
	@if test -x $(JACTIONLINT) && [ "$$($(JACTIONLINT) --version | sed -n 1p)" != "$(JACTIONLINT_VERSION)" ]; then \
		echo "$(JACTIONLINT) version is not expected $(JACTIONLINT_VERSION). Removing it before installing."; \
		rm -f $(JACTIONLINT); \
	fi
	@[ -f $(JACTIONLINT) ] || GOBIN=$(shell dirname $(JACTIONLINT)) go install github.com/jdx/jactionlint/v2/cmd/jactionlint@$(JACTIONLINT_VERSION)

# Without arguments, jactionlint also lints action.yml files in any other directory, including ignored ones like
# node_modules, so the files are passed explicitly.
JACTIONLINT_FILES = $(wildcard .github/dependabot.y*ml .github/actions/*/action.y*ml .github/workflows/*.y*ml)

.PHONY: jactionlint
jactionlint: jactionlint-install shellcheck-check-installed ## Run static code analysis for GitHub Actions workflows.
	@echo "-------------------------------- (linting GitHub Actions workflows)"
ifeq ("${CI}","true")
	$(JACTIONLINT) --format=github $(JACTIONLINT_FILES)
else
	$(JACTIONLINT) $(JACTIONLINT_FILES)
endif

RUMDL = $(shell pwd)/bin/rumdl
RUMDL_VERSION ?= 0.3.4
.PHONY: rumdl-install
rumdl-install:
	@if test -x $(RUMDL) && [ "$$($(RUMDL) --version)" != "rumdl $(RUMDL_VERSION)" ]; then \
		echo "$(RUMDL) version is not expected $(RUMDL_VERSION). Removing it before installing."; \
		rm -f $(RUMDL); \
	fi
	@[ -f $(RUMDL) ] || ./test-resources/bin/rumdl-install.sh $(RUMDL_VERSION) $(RUMDL)

.PHONY: markdown-lint
markdown-lint: rumdl-install ## Check that all markdown files have one sentence per line (see .rumdl.toml).
	@echo "-------------------------------- (linting markdown files)"
ifeq ("${CI}","true")
	$(RUMDL) check --output-format github . || { echo "::error::Markdown files need to be reflowed, run make markdown-reflow."; exit 1; }
else
	$(RUMDL) check . || { echo "Run make markdown-reflow or test-resources/bin/markdown-reflow.sh <file> to fix these issues."; exit 1; }
endif

.PHONY: markdown-reflow
markdown-reflow: rumdl-install ## Reflow all markdown files to one sentence per line (see .rumdl.toml).
	$(RUMDL) check --fix .

.PHONY: npm-installed
npm-installed:
	@set +x
	@if ! npm --version > /dev/null; then \
		echo "error: npm is not installed."; \
		exit 1; \
	fi

.PHONY: instrumentation-test-lint
instrumentation-test-lint: npm-installed
	@echo "-------------------------------- (linting the instrumentation tests)"
	cd images/instrumentation/test && npm ci && npm run lint

# Pairs of go.mod and Dockerfile whose Go versions must be in sync, encoded as "dockerfile:<go.mod>:<Dockerfile>".
GO_VERSION_CHECK_GOMOD_DOCKERFILE_PAIRS := \
  dockerfile:go.mod:Dockerfile \
  dockerfile:images/kubectl-connector/src/go.mod:images/kubectl-connector/Dockerfile \
  dockerfile:images/collector/src/telemetry/go.mod:images/collector/Dockerfile \
  dockerfile:images/configreloader/src/go.mod:images/configreloader/Dockerfile \
  dockerfile:images/debuginfo-proxy/src/go.mod:images/debuginfo-proxy/Dockerfile \
  dockerfile:images/filelogoffsetsync/src/go.mod:images/filelogoffsetsync/Dockerfile \
  dockerfile:test/e2e/control-plane-mock/go.mod:test/e2e/control-plane-mock/Dockerfile \
  dockerfile:test/e2e/dash0-api-mock/go.mod:test/e2e/dash0-api-mock/Dockerfile \
  dockerfile:test/e2e/decision-maker-mock/go.mod:test/e2e/decision-maker-mock/Dockerfile \
  dockerfile:test/e2e/outbound-connector-mock/go.mod:test/e2e/outbound-connector-mock/Dockerfile \
  dockerfile:test/e2e/otlp-sink/telemetrymatcher/go.mod:test/e2e/otlp-sink/telemetrymatcher/Dockerfile

# Pairs of go.mod files whose Go versions must be in sync, encoded as "gomod:<go.mod>:<go.mod>".
GO_VERSION_CHECK_GOMOD_GOMOD_PAIRS := \
  gomod:go.mod:images/pkg/common/go.mod \
  gomod:go.mod:images/pkg/nodeuid/go.mod \
  gomod:images/collector/src/telemetry/go.mod:images/collector/src/watchstalltest/go.mod \
  gomod:images/collector/src/telemetry/go.mod:images/collector/src/fileprovider/go.mod \
  gomod:go.mod:test/e2e/go.mod \
  gomod:test/e2e/go.mod:test/e2e/pkg/shared/go.mod \
  gomod:test/e2e/pkg/shared/go.mod:test/e2e/otlp-sink/telemetrymatcher/go.mod

.PHONY: go-version-check
go-version-check: ## Check whether go.mod Go versions are in sync with the associated Dockerfile base images and go.mod files.
	@echo "-------------------------------- (verifying the Go versions are in sync)"
	./test-resources/bin/go-version-check.sh \
	  $(GO_VERSION_CHECK_GOMOD_DOCKERFILE_PAIRS) \
	  $(GO_VERSION_CHECK_GOMOD_GOMOD_PAIRS)

.PHONY: prometheus-crd-version-check
prometheus-crd-version-check: ## Check whether all references to the PrometheusRule CRD are in sync.
	@echo "-------------------------------- (verifying the Prometheus CRD version is in sync)"
	./test-resources/bin/prometheus-crd-version-check.sh

.PHONY: perses-crd-version-check
perses-crd-version-check: ## Check whether all references to the PersesDashboard CRD are in sync.
	@echo "-------------------------------- (verifying the Perses CRD version is in sync)"
	./test-resources/bin/perses-crd-version-check.sh

.PHONY: lint
lint: go-version-check golangci-lint ginkgo-suite-check internal-config-map-lint helm-chart-lint shellcheck-lint jactionlint markdown-lint instrumentation-test-lint perses-crd-version-check prometheus-crd-version-check olm-bundle-check olm-bundle-validate ## Run all static code analysis checks (Go, Helm, shell scripts, GitHub Actions workflows, markdown, OLM bundle, etc.).

.PHONY: lint-fix
lint-fix: golangci-lint-fix markdown-reflow

##@ Building/Pushing Test App and Auxiliary Images

PHONY: all-images
all-images: \
  images \
  all-auxiliary-images ## Build all production and all auxiliary images (i.e. images that are used in test scripts and/or e2e tests. If IMAGE_PLATFORMS is set, it will be passed as --platform to the build.

PHONY: all-auxiliary-images
all-auxiliary-images: \
  test-app-images \
  dash0-api-mock-image \
  decision-maker-mock-image \
  control-plane-mock-image \
  outbound-connector-mock-image \
  telemetry-matcher-image ## Build all auxiliary images that are used in test scripts and/or e2e tests, that is, test applications, dash0-api-mock, telemetry-matcher etc. If IMAGE_PLATFORMS is set, it will be passed as --platform to the build.

PHONY: test-app-images
test-app-images: \
  test-app-image-dotnet \
  test-app-image-dotnet-6 \
  test-app-image-dotnet-8 \
  test-app-image-jvm \
  test-app-image-nodejs \
  test-app-image-python \
  test-app-image-ruby ## Build all test application container images. If IMAGE_PLATFORMS is set, it will be passed as --platform to the build.

.PHONY: test-app-image-dotnet
test-app-image-dotnet: ## Build the .NET test application.
	@$(call build_container_image,$(TEST_APP_DOTNET_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_IMAGE_TAG),test-resources/dotnet)

.PHONY: test-app-image-dotnet-6
test-app-image-dotnet-6: ## Build the .NET test application with .NET 6.
	@$(call build_container_image,$(TEST_APP_DOTNET_6_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_6_IMAGE_TAG),test-resources/dotnet,,--build-arg base_image_build=mcr.microsoft.com/dotnet/sdk:6.0-bookworm-slim --build-arg base_image_run=mcr.microsoft.com/dotnet/aspnet:6.0-bookworm-slim)

.PHONY: test-app-image-dotnet-8
test-app-image-dotnet-8: ## Build the .NET test application with .NET 8.
	@$(call build_container_image,$(TEST_APP_DOTNET_8_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_8_IMAGE_TAG),test-resources/dotnet,,--build-arg base_image_build=mcr.microsoft.com/dotnet/sdk:8.0-bookworm-slim --build-arg base_image_run=mcr.microsoft.com/dotnet/aspnet:8.0-bookworm-slim)

.PHONY: test-app-image-jvm
test-app-image-jvm: ## Build the JVM test application.
	@$(call build_container_image,$(TEST_APP_JVM_IMAGE_REPOSITORY),$(TEST_APP_JVM_IMAGE_TAG),test-resources/jvm/spring-boot)

.PHONY: test-app-image-nodejs
test-app-image-nodejs: ## Build the Node.js test application.
	@$(call build_container_image,$(TEST_APP_NODEJS_IMAGE_REPOSITORY),$(TEST_APP_NODEJS_IMAGE_TAG),test-resources/node.js/express)

.PHONY: test-app-image-python
test-app-image-python: ## Build the Python test application.
	@$(call build_container_image,$(TEST_APP_PYTHON_IMAGE_REPOSITORY),$(TEST_APP_PYTHON_IMAGE_TAG),test-resources/python/flask)

.PHONY: test-app-image-ruby
test-app-image-ruby: ## Build the Ruby test application.
	@$(call build_container_image,$(TEST_APP_RUBY_IMAGE_REPOSITORY),$(TEST_APP_RUBY_IMAGE_TAG),test-resources/ruby/rails)

.PHONY: dash0-api-mock-image
dash0-api-mock-image: ## Build the Dash0 API mock container image, which is used in end-to-end tests.
	@$(call build_container_image,$(DASH0_API_MOCK_IMAGE_REPOSITORY),$(DASH0_API_MOCK_IMAGE_TAG),test/e2e/dash0-api-mock)

.PHONY: decision-maker-mock-image
decision-maker-mock-image: ## Build the Decision Maker mock container image, which is used in end-to-end tests for Signal Control.
	@$(call build_container_image,$(DECISION_MAKER_MOCK_IMAGE_REPOSITORY),$(DECISION_MAKER_MOCK_IMAGE_TAG),test/e2e/decision-maker-mock)

.PHONY: control-plane-mock-image
control-plane-mock-image: ## Build the Control Plane mock container image, which is used in end-to-end tests for Signal Control.
	@$(call build_container_image,$(CONTROL_PLANE_MOCK_IMAGE_REPOSITORY),$(CONTROL_PLANE_MOCK_IMAGE_TAG),test/e2e/control-plane-mock)

.PHONY: outbound-connector-mock-image
outbound-connector-mock-image: ## Build the outbound-connector mock container image, which is used in end-to-end tests for the kubectl connector.
	@$(call build_container_image,$(OUTBOUND_CONNECTOR_MOCK_IMAGE_REPOSITORY),$(OUTBOUND_CONNECTOR_MOCK_IMAGE_TAG),test/e2e/outbound-connector-mock)

.PHONY: telemetry-matcher-image
telemetry-matcher-image: ## Build the telemetry-matcher container image, which is used in end-to-end tests.
	@$(call build_container_image,$(TELEMETRY_MATCHER_IMAGE_REPOSITORY),$(TELEMETRY_MATCHER_IMAGE_TAG),test/e2e,test/e2e/otlp-sink/telemetrymatcher/Dockerfile)

PHONY: push-all-images
push-all-images: \
  push-images \
  push-all-auxiliary-images ## Push all production and all auxiliary images (i.e. images that are used in test scripts and/or e2e tests.

PHONY: push-all-auxiliary-images
push-all-auxiliary-images: \
  push-test-app-images \
  push-dash0-api-mock-image \
  push-decision-maker-mock-image \
  push-control-plane-mock-image \
  push-outbound-connector-mock-image \
  push-telemetry-matcher-image ## Push all auxiliary images that are used in test scripts and/or e2e tests, that is, test applications, dash0-api-mock, telemetry-matcher etc.

PHONY: push-test-app-images
push-test-app-images: \
  push-test-app-image-dotnet \
  push-test-app-image-dotnet-6 \
  push-test-app-image-dotnet-8 \
  push-test-app-image-jvm \
  push-test-app-image-nodejs \
  push-test-app-image-python \
  push-test-app-image-ruby ## Push all test application container images.

.PHONY: push-test-app-image-dotnet
push-test-app-image-dotnet: ## Push the .NET test app image.
	@$(call push_container_image,$(TEST_APP_DOTNET_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_IMAGE_TAG))

.PHONY: push-test-app-image-dotnet-6
push-test-app-image-dotnet-6: ## Push the .NET 6 test app image.
	@$(call push_container_image,$(TEST_APP_DOTNET_6_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_6_IMAGE_TAG))

.PHONY: push-test-app-image-dotnet-8
push-test-app-image-dotnet-8: ## Push the .NET 8 test app image.
	@$(call push_container_image,$(TEST_APP_DOTNET_8_IMAGE_REPOSITORY),$(TEST_APP_DOTNET_8_IMAGE_TAG))

.PHONY: push-test-app-image-jvm
push-test-app-image-jvm: ## Push the JVM test app image.
	@$(call push_container_image,$(TEST_APP_JVM_IMAGE_REPOSITORY),$(TEST_APP_JVM_IMAGE_TAG))

.PHONY: push-test-app-image-nodejs
push-test-app-image-nodejs: ## Push the Node.js test app image.
	@$(call push_container_image,$(TEST_APP_NODEJS_IMAGE_REPOSITORY),$(TEST_APP_NODEJS_IMAGE_TAG))

.PHONY: push-test-app-image-python
push-test-app-image-python: ## Push the Python test app image.
	@$(call push_container_image,$(TEST_APP_PYTHON_IMAGE_REPOSITORY),$(TEST_APP_PYTHON_IMAGE_TAG))

.PHONY: push-test-app-image-ruby
push-test-app-image-ruby: ## Push the Ruby test app image.
	@$(call push_container_image,$(TEST_APP_RUBY_IMAGE_REPOSITORY),$(TEST_APP_RUBY_IMAGE_TAG))

.PHONY: push-dash0-api-mock-image
push-dash0-api-mock-image: ## Push the Dash0 API mock container image.
	@$(call push_container_image,$(DASH0_API_MOCK_IMAGE_REPOSITORY),$(DASH0_API_MOCK_IMAGE_TAG))

.PHONY: push-decision-maker-mock-image
push-decision-maker-mock-image: ## Push the Decision Maker mock container image.
	@$(call push_container_image,$(DECISION_MAKER_MOCK_IMAGE_REPOSITORY),$(DECISION_MAKER_MOCK_IMAGE_TAG))

.PHONY: push-control-plane-mock-image
push-control-plane-mock-image: ## Push the Control Plane mock container image.
	@$(call push_container_image,$(CONTROL_PLANE_MOCK_IMAGE_REPOSITORY),$(CONTROL_PLANE_MOCK_IMAGE_TAG))

.PHONY: push-outbound-connector-mock-image
push-outbound-connector-mock-image: ## Push the outbound-connector mock container image.
	@$(call push_container_image,$(OUTBOUND_CONNECTOR_MOCK_IMAGE_REPOSITORY),$(OUTBOUND_CONNECTOR_MOCK_IMAGE_TAG))

# Regenerates the gRPC bindings for the Decision Maker mock from its vendored
# proto file. Not part of `make build` — run manually after re-vendoring the
# proto. Requires `protoc` on PATH; the protoc-gen-go and protoc-gen-go-grpc
# plugins are installed (or refreshed) automatically into the local Go bin dir.
.PHONY: proto-gen-decision-maker-mock
proto-gen-decision-maker-mock:
	@command -v protoc > /dev/null || { echo "error: protoc is not installed"; exit 1; }
	@cd test/e2e/decision-maker-mock && \
	  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10 && \
	  go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1 && \
	  PATH="$$(go env GOPATH)/bin:$$PATH" protoc \
	    --go_out=. --go_opt=paths=source_relative \
	    --go-grpc_out=. --go-grpc_opt=paths=source_relative \
	    proto/decisionmaker.proto

# Regenerates the gRPC bindings for the kubectl connector outbound-connector
# client from its vendored proto file. Not part of `make build` — run manually
# after re-vendoring the proto. Requires `protoc` on PATH; the protoc-gen-go and
# protoc-gen-go-grpc plugins are installed (or refreshed) automatically into the
# local Go bin dir.
.PHONY: proto-gen-kubectl-connector
proto-gen-kubectl-connector:
	@command -v protoc > /dev/null || { echo "error: protoc is not installed"; exit 1; }
	@cd images/kubectl-connector/src && \
	  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10 && \
	  go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1 && \
	  PATH="$$(go env GOPATH)/bin:$$PATH" protoc \
	    --go_out=. --go_opt=paths=source_relative \
	    --go-grpc_out=. --go-grpc_opt=paths=source_relative \
	    proto/outboundconnector.proto
	@cd test/e2e/outbound-connector-mock && \
	  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10 && \
	  go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1 && \
	  PATH="$$(go env GOPATH)/bin:$$PATH" protoc \
	    --go_out=. --go_opt=paths=source_relative \
	    --go-grpc_out=. --go-grpc_opt=paths=source_relative \
	    proto/outboundconnector.proto

# Regenerates the gRPC bindings for the synthetics-worker part of the outbound-connector mock from its vendored proto
# file. Not part of `make build` — run manually after re-vendoring the proto. Runs protoc in a container, so only
# Docker is required on the host.
.PHONY: proto-gen-outbound-connector-mock-synthetics
proto-gen-outbound-connector-mock-synthetics:
	@docker run --rm \
	  -v "$(CURDIR)/test/e2e/outbound-connector-mock:/src" \
	  -w /src \
	  golang:1.27.1-alpine3.24 \
	  sh -c 'apk add --no-cache protobuf protobuf-dev > /dev/null && \
	    go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10 && \
	    go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1 && \
	    protoc \
	      --go_out=. --go_opt=paths=source_relative \
	      --go-grpc_out=. --go-grpc_opt=paths=source_relative \
	      proto/synthetictasks.proto && \
	    chown $(shell id -u):$(shell id -g) proto/synthetictasks.pb.go proto/synthetictasks_grpc.pb.go'

.PHONY: push-telemetry-matcher-image
push-telemetry-matcher-image: ## Push the telemetry-matcher container image.
	@$(call push_container_image,$(TELEMETRY_MATCHER_IMAGE_REPOSITORY),$(TELEMETRY_MATCHER_IMAGE_TAG))

##@ Build Production Code and Production Images

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager cmd/main.go

.PHONY: images
images: \
  image-controller \
  image-instrumentation \
  image-collector \
  image-config-reloader \
  image-filelog-offset-sync \
  image-filelog-offset-volume-ownership \
  image-target-allocator \
  image-kubectl-connector \
  image-debuginfo-proxy ## Build all container images. If IMAGE_PLATFORMS is set, it will be passed as --platform to the build.

define build_container_image
$(eval $@_IMAGE_REPOSITORY = $(1))
$(eval $@_IMAGE_TAG = $(2))
$(eval $@_CONTEXT = $(3))
$(eval $@_DOCKERFILE = $(4))
$(eval $@_EXTRA_BUILD_ARGS = $(5))
dockerfile=$($@_DOCKERFILE);                                                                     \
if [[ -z $$dockerfile ]]; then                                                                   \
  dockerfile=$($@_CONTEXT)/Dockerfile;                                                           \
fi;                                                                                              \
build_cmd="$(CONTAINER_TOOL) build";                                                             \
if [[ -n "$(IMAGE_PLATFORMS)" ]]; then                                                           \
  build_cmd="$$build_cmd --platform $(IMAGE_PLATFORMS)";                                         \
fi;                                                                                              \
if [[ -n "$($@_EXTRA_BUILD_ARGS)" ]]; then                                                       \
  build_cmd="$$build_cmd $($@_EXTRA_BUILD_ARGS)";                                                \
fi;                                                                                              \
build_cmd="$$build_cmd -t $($@_IMAGE_REPOSITORY):$($@_IMAGE_TAG) -f $$dockerfile $($@_CONTEXT)"; \
echo "$$build_cmd";                                                                              \
$$build_cmd;
endef

.PHONY: image-controller
image-controller: ## Build the manager container image.
	@$(call build_container_image,$(CONTROLLER_IMAGE_REPOSITORY),$(CONTROLLER_IMAGE_TAG),.)

.PHONY: image-instrumentation
image-instrumentation: ## Build the instrumentation image.
	@$(call build_container_image,$(INSTRUMENTATION_IMAGE_REPOSITORY),$(INSTRUMENTATION_IMAGE_TAG),images/instrumentation)

.PHONY: image-collector
image-collector: ## Build the OpenTelemetry collector container image.
	@$(call build_container_image,$(COLLECTOR_IMAGE_REPOSITORY),$(COLLECTOR_IMAGE_TAG),images,images/collector/Dockerfile)

.PHONY: image-config-reloader
image-config-reloader: ## Build the config reloader container image.
	@$(call build_container_image,$(CONFIGURATION_RELOADER_IMAGE_REPOSITORY),$(CONFIGURATION_RELOADER_IMAGE_TAG),images,images/configreloader/Dockerfile)

.PHONY: image-filelog-offset-sync
image-filelog-offset-sync: ## Build the filelog offset sync container image.
	@$(call build_container_image,$(FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY),$(FILELOG_OFFSET_SYNC_IMAGE_TAG),images,images/filelogoffsetsync/Dockerfile)

.PHONY: image-filelog-offset-volume-ownership
image-filelog-offset-volume-ownership: ## Build the filelog offset volume ownership container image.
	@$(call build_container_image,$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY),$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG),images,images/filelogoffsetvolumeownership/Dockerfile)

.PHONY: image-target-allocator
image-target-allocator: ## Build the OpenTelemetry target-allocator container image.
	@$(call build_container_image,$(TARGET_ALLOCATOR_IMAGE_REPOSITORY),$(TARGET_ALLOCATOR_IMAGE_TAG),images/target-allocator)

.PHONY: image-kubectl-connector
image-kubectl-connector: ## Build the kubectl connector container image.
	@$(call build_container_image,$(KUBECTL_CONNECTOR_IMAGE_REPOSITORY),$(KUBECTL_CONNECTOR_IMAGE_TAG),images,images/kubectl-connector/Dockerfile)

.PHONY: image-debuginfo-proxy
image-debuginfo-proxy: ## Build the debuginfo upload proxy container image.
	@$(call build_container_image,$(DEBUGINFO_PROXY_IMAGE_REPOSITORY),$(DEBUGINFO_PROXY_IMAGE_TAG),images,images/debuginfo-proxy/Dockerfile)

.PHONY: push-images
push-images: \
	push-image-controller \
	push-image-instrumentation \
	push-image-collector \
	push-image-config-reloader \
	push-image-filelog-offset-sync \
	push-image-filelog-offset-volume-ownership \
	push-image-target-allocator \
	push-image-kubectl-connector \
	push-image-debuginfo-proxy ## Push all container images using the full image reference.

define push_container_image
$(eval $@_IMAGE_REPOSITORY = $(1))
$(eval $@_IMAGE_TAG = $(2))
push_cmd="$(CONTAINER_TOOL) push";                                                              \
push_cmd="$$push_cmd $($@_IMAGE_REPOSITORY):$($@_IMAGE_TAG)";                                   \
echo "$$push_cmd";                                                                              \
$$push_cmd;
endef

.PHONY: push-image-controller
push-image-controller: ## Push the manager container image.
	@$(call push_container_image,$(CONTROLLER_IMAGE_REPOSITORY),$(CONTROLLER_IMAGE_TAG))

.PHONY: push-image-instrumentation
push-image-instrumentation: ## Push the instrumentation image.
	@$(call push_container_image,$(INSTRUMENTATION_IMAGE_REPOSITORY),$(INSTRUMENTATION_IMAGE_TAG))

.PHONY: push-image-collector
push-image-collector: ## Push the OpenTelemetry collector container image.
	@$(call push_container_image,$(COLLECTOR_IMAGE_REPOSITORY),$(COLLECTOR_IMAGE_TAG))

.PHONY: push-image-config-reloader
push-image-config-reloader: ## Push the config reloader container image.
	@$(call push_container_image,$(CONFIGURATION_RELOADER_IMAGE_REPOSITORY),$(CONFIGURATION_RELOADER_IMAGE_TAG))

.PHONY: push-image-filelog-offset-sync
push-image-filelog-offset-sync: ## Push the filelog offset sync container image.
	@$(call push_container_image,$(FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY),$(FILELOG_OFFSET_SYNC_IMAGE_TAG))

.PHONY: push-image-filelog-offset-volume-ownership
push-image-filelog-offset-volume-ownership: ## Push the filelog offset volume ownership container image.
	@$(call push_container_image,$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY),$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG))

.PHONY: push-image-target-allocator
push-image-target-allocator: ## Push the OpenTelemetry target-allocator container image.
	@$(call push_container_image,$(TARGET_ALLOCATOR_IMAGE_REPOSITORY),$(TARGET_ALLOCATOR_IMAGE_TAG))

.PHONY: push-image-kubectl-connector
push-image-kubectl-connector: ## Push the kubectl connector container image.
	@$(call push_container_image,$(KUBECTL_CONNECTOR_IMAGE_REPOSITORY),$(KUBECTL_CONNECTOR_IMAGE_TAG))

.PHONY: push-image-debuginfo-proxy
push-image-debuginfo-proxy: ## Push the debuginfo upload proxy container image.
	@$(call push_container_image,$(DEBUGINFO_PROXY_IMAGE_REPOSITORY),$(DEBUGINFO_PROXY_IMAGE_TAG))

# The settings for rendering the Helm chart with the images that this repository builds, used by deploy and olm-test-bundle.
HELM_BUILT_IMAGE_SETTINGS = \
	--set operator.image.repository=$(CONTROLLER_IMAGE_REPOSITORY) \
	--set operator.image.tag=$(CONTROLLER_IMAGE_TAG) \
	--set operator.image.pullPolicy=$(CONTROLLER_IMAGE_PULL_POLICY) \
	--set operator.instrumentationImage.repository=$(INSTRUMENTATION_IMAGE_REPOSITORY) \
	--set operator.instrumentationImage.tag=$(INSTRUMENTATION_IMAGE_TAG) \
	--set operator.instrumentationImage.pullPolicy=$(INSTRUMENTATION_IMAGE_PULL_POLICY) \
	--set operator.collectorImage.repository=$(COLLECTOR_IMAGE_REPOSITORY) \
	--set operator.collectorImage.tag=$(COLLECTOR_IMAGE_TAG) \
	--set operator.collectorImage.pullPolicy=$(COLLECTOR_IMAGE_PULL_POLICY) \
	--set operator.configurationReloaderImage.repository=$(CONFIGURATION_RELOADER_IMAGE_REPOSITORY) \
	--set operator.configurationReloaderImage.tag=$(CONFIGURATION_RELOADER_IMAGE_TAG) \
	--set operator.configurationReloaderImage.pullPolicy=$(CONFIGURATION_RELOADER_IMAGE_PULL_POLICY) \
	--set operator.filelogOffsetSyncImage.repository=$(FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY) \
	--set operator.filelogOffsetSyncImage.tag=$(FILELOG_OFFSET_SYNC_IMAGE_TAG) \
	--set operator.filelogOffsetSyncImage.pullPolicy=$(FILELOG_OFFSET_SYNC_IMAGE_PULL_POLICY) \
	--set operator.filelogOffsetVolumeOwnershipImage.repository=$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY) \
	--set operator.filelogOffsetVolumeOwnershipImage.tag=$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG) \
	--set operator.filelogOffsetVolumeOwnershipImage.pullPolicy=$(FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_PULL_POLICY) \
	--set operator.targetAllocatorImage.repository=$(TARGET_ALLOCATOR_IMAGE_REPOSITORY) \
	--set operator.targetAllocatorImage.tag=$(TARGET_ALLOCATOR_IMAGE_TAG) \
	--set operator.targetAllocatorImage.pullPolicy=$(TARGET_ALLOCATOR_IMAGE_PULL_POLICY) \
	--set operator.kubectlConnectorImage.repository=$(KUBECTL_CONNECTOR_IMAGE_REPOSITORY) \
	--set operator.kubectlConnectorImage.tag=$(KUBECTL_CONNECTOR_IMAGE_TAG) \
	--set operator.kubectlConnectorImage.pullPolicy=$(KUBECTL_CONNECTOR_IMAGE_PULL_POLICY) \
	--set operator.debuginfoProxyImage.repository=$(DEBUGINFO_PROXY_IMAGE_REPOSITORY) \
	--set operator.debuginfoProxyImage.tag=$(DEBUGINFO_PROXY_IMAGE_TAG) \
	--set operator.debuginfoProxyImage.pullPolicy=$(DEBUGINFO_PROXY_IMAGE_PULL_POLICY)

HELM_IMAGE_SETTINGS = \
	$(HELM_BUILT_IMAGE_SETTINGS) \
	--set operator.signalControlCollectorImage.repository=$(SIGNAL_CONTROL_COLLECTOR_IMAGE_REPOSITORY) \
	--set operator.signalControlCollectorImage.tag=$(SIGNAL_CONTROL_COLLECTOR_IMAGE_TAG) \
	--set operator.signalControlCollectorImage.pullPolicy=$(SIGNAL_CONTROL_COLLECTOR_IMAGE_PULL_POLICY) \
	--set operator.edgeProxyImage.repository=$(EDGE_PROXY_IMAGE_REPOSITORY) \
	--set operator.edgeProxyImage.tag=$(EDGE_PROXY_IMAGE_TAG) \
	--set operator.edgeProxyImage.pullPolicy=$(EDGE_PROXY_IMAGE_PULL_POLICY)

.PHONY: deploy
deploy: ## Deploy the controller via helm to the current kubectl context.
	test-resources/bin/render-templates.sh
	helm upgrade --install \
		--namespace dash0-system \
		--create-namespace \
		$(HELM_IMAGE_SETTINGS) \
		--set operator.developmentMode=true \
		dash0-operator \
		$(OPERATOR_HELM_CHART)

.PHONY: undeploy
undeploy: ## Undeploy the controller via helm from the current kubectl context.
	helm uninstall --namespace dash0-system dash0-operator --timeout 30s
	$(KUBECTL) delete ns dash0-system

##@ OLM

BUNDLE_VERSION ?= 0.0.1
BUNDLE_CHANNELS ?= stable
BUNDLE_DEFAULT_CHANNEL ?= stable
BUNDLE_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)dash0-operator-bundle
BUNDLE_IMAGE_TAG ?= v$(BUNDLE_VERSION)
BUNDLE_DIR ?= bundle

# The committed bundle ignores BUNDLE_VERSION, BUNDLE_CHANNELS, BUNDLE_DEFAULT_CHANNEL and the image settings of this
# Makefile, so that these settings in the environment cannot change its content. It keeps the images of the chart, but
# sets the tags that values.yaml pins to 0.0.0, the appVersion of the chart in the repository, so that updating the
# pinned tags leaves bundle/ as is.
OLM_COMMITTED_BUNDLE_VERSION = 0.0.1
OLM_COMMITTED_BUNDLE_CHANNEL = stable
OLM_COMMITTED_BUNDLE_HELM_SETTINGS = \
	--set operator.signalControlCollectorImage.tag=0.0.0 \
	--set operator.edgeProxyImage.tag=0.0.0 \
	--set operator.syntheticsWorkerImage.tag=0.0.0 \
	--set operator.ebpfProfilerImage.tag=0.0.0

# The Signal Control collector and Edge Proxy images are not built in this repository. A test bundle keeps the images of
# the chart unless SIGNAL_CONTROL_COLLECTOR_IMAGE_* or EDGE_PROXY_IMAGE_* are set via the environment or command line.
helm_set_if_overridden = $(if $(filter environment command,$(origin $(2))),--set $(1)=$($(2)))
OLM_HELM_IMAGE_SETTINGS = \
	$(HELM_BUILT_IMAGE_SETTINGS) \
	$(call helm_set_if_overridden,operator.signalControlCollectorImage.repository,SIGNAL_CONTROL_COLLECTOR_IMAGE_REPOSITORY) \
	$(call helm_set_if_overridden,operator.signalControlCollectorImage.tag,SIGNAL_CONTROL_COLLECTOR_IMAGE_TAG) \
	$(call helm_set_if_overridden,operator.signalControlCollectorImage.pullPolicy,SIGNAL_CONTROL_COLLECTOR_IMAGE_PULL_POLICY) \
	$(call helm_set_if_overridden,operator.edgeProxyImage.repository,EDGE_PROXY_IMAGE_REPOSITORY) \
	$(call helm_set_if_overridden,operator.edgeProxyImage.tag,EDGE_PROXY_IMAGE_TAG) \
	$(call helm_set_if_overridden,operator.edgeProxyImage.pullPolicy,EDGE_PROXY_IMAGE_PULL_POLICY)

# $(1): bundle version, $(2): channels, $(3): default channel, $(4): additional arguments for helm template
define generate_olm_bundle
BUNDLE_VERSION=$(1) \
BUNDLE_CHANNELS=$(2) \
BUNDLE_DEFAULT_CHANNEL=$(3) \
BUNDLE_DIR="$(BUNDLE_DIR)" \
OPERATOR_SDK=$(OPERATOR_SDK) \
olm/bin/generate-bundle.sh $(4)
endef

# Only olm-release-bundle sets OLM_CHART_APP_VERSION, a value from the environment must not change the other bundles.
unexport OLM_CHART_APP_VERSION

.PHONY: olm-bundle
olm-bundle: operator-sdk ## Generate the committed OLM bundle from the Helm chart, into BUNDLE_DIR (default: bundle).
	OLM_TEST_BUNDLE=false $(call generate_olm_bundle,$(OLM_COMMITTED_BUNDLE_VERSION),$(OLM_COMMITTED_BUNDLE_CHANNEL),$(OLM_COMMITTED_BUNDLE_CHANNEL),$(OLM_COMMITTED_BUNDLE_HELM_SETTINGS))

.PHONY: olm-test-bundle
olm-test-bundle: operator-sdk ## Generate an OLM bundle with the BUNDLE_* and image settings of this Makefile into BUNDLE_DIR, e.g. olm/build/test-bundle.
	OLM_TEST_BUNDLE=true $(call generate_olm_bundle,$(BUNDLE_VERSION),$(BUNDLE_CHANNELS),$(BUNDLE_DEFAULT_CHANNEL),$(OLM_HELM_IMAGE_SETTINGS))

.PHONY: olm-release-bundle
olm-release-bundle: operator-sdk ## Generate an OLM bundle with the images of the chart, tagged with BUNDLE_OPERATOR_IMAGE_TAG, into BUNDLE_DIR, e.g. olm/build/release-bundle.
	@if [ -z "$(BUNDLE_OPERATOR_IMAGE_TAG)" ]; then echo "error: BUNDLE_OPERATOR_IMAGE_TAG is required"; exit 1; fi
	OLM_TEST_BUNDLE=true OLM_CHART_APP_VERSION="$(BUNDLE_OPERATOR_IMAGE_TAG)" $(call generate_olm_bundle,$(BUNDLE_VERSION),$(BUNDLE_CHANNELS),$(BUNDLE_DEFAULT_CHANNEL),)

.PHONY: olm-bundle-check
olm-bundle-check: ## Check that the committed OLM bundle in bundle/ is up to date.
	olm/bin/check-bundle.sh

.PHONY: olm-bundle-validate
olm-bundle-validate: operator-sdk ## Validate the OLM bundle in BUNDLE_DIR, including the optional operatorframework and community checks.
	$(OPERATOR_SDK) bundle validate "$(BUNDLE_DIR)" --select-optional suite=operatorframework
	$(OPERATOR_SDK) bundle validate "$(BUNDLE_DIR)" --select-optional name=community

.PHONY: olm-scorecard
olm-scorecard: operator-sdk ## Run the operator-sdk scorecard tests for the OLM bundle in BUNDLE_DIR in the current kubectl context.
	$(OPERATOR_SDK) scorecard "$(BUNDLE_DIR)" --wait-time 5m

# Without the default provenance attestation, the bundle image is a single manifest instead of an image index, which
# operator-sdk run bundle accepts on every host.
.PHONY: olm-bundle-image
olm-bundle-image: export BUILDX_NO_DEFAULT_ATTESTATIONS = 1
olm-bundle-image: ## Build the image of the OLM bundle in BUNDLE_DIR locally, the image is not pushed.
	@$(call build_container_image,$(BUNDLE_IMAGE_REPOSITORY),$(BUNDLE_IMAGE_TAG),$(BUNDLE_DIR),$(BUNDLE_DIR)/bundle.Dockerfile)

.PHONY: push-olm-bundle-image
push-olm-bundle-image: ## Push the OLM bundle image.
	@$(call push_container_image,$(BUNDLE_IMAGE_REPOSITORY),$(BUNDLE_IMAGE_TAG))

CATALOG_DIR ?= olm/build/catalog
CATALOG_IMAGE_REPOSITORY ?= $(IMAGE_REPOSITORY_PREFIX)dash0-operator-catalog
CATALOG_IMAGE_TAG ?= $(BUNDLE_IMAGE_TAG)
# Space-separated bundle image references, preferably by digest.
CATALOG_BUNDLE_IMAGES ?=
# Optional: a bundle image from which the only bundle of CATALOG_BUNDLE_IMAGES is reachable via an upgrade edge.
CATALOG_UPGRADE_FROM_BUNDLE_IMAGE ?=

.PHONY: olm-catalog
olm-catalog: opm ## Render and validate an FBC catalog with the bundle images of CATALOG_BUNDLE_IMAGES into CATALOG_DIR.
	OPM=$(OPM) CATALOG_DIR="$(CATALOG_DIR)" CATALOG_BUNDLE_IMAGES="$(CATALOG_BUNDLE_IMAGES)" CATALOG_UPGRADE_FROM_BUNDLE_IMAGE="$(CATALOG_UPGRADE_FROM_BUNDLE_IMAGE)" olm/bin/generate-catalog.sh

.PHONY: olm-catalog-image
olm-catalog-image: ## Build the image of the OLM catalog in CATALOG_DIR locally, the image is not pushed.
	@$(call build_container_image,$(CATALOG_IMAGE_REPOSITORY),$(CATALOG_IMAGE_TAG),$(CATALOG_DIR),olm/catalog/catalog.Dockerfile)

.PHONY: push-olm-catalog-image
push-olm-catalog-image: ## Push the OLM catalog image.
	@$(call push_container_image,$(CATALOG_IMAGE_REPOSITORY),$(CATALOG_IMAGE_TAG))

# The community catalog (openshift: community-operators-prod, operatorhub: community-operators of operatorhub.io), a
# clone of its repository (or of a fork of it) and the release to submit.
COMMUNITY_CATALOG ?= openshift
COMMUNITY_OPERATORS_DIR ?=
COMMUNITY_BUNDLE_VERSION ?=
# Comma-separated GitHub user names for ci.yaml, only needed for the first submission.
COMMUNITY_REVIEWERS ?=

.PHONY: olm-community-bundle
olm-community-bundle: operator-sdk ## Prepare the submission of the release COMMUNITY_BUNDLE_VERSION to the community catalog COMMUNITY_CATALOG in COMMUNITY_OPERATORS_DIR.
	OPERATOR_SDK=$(OPERATOR_SDK) CONTAINER_TOOL=$(CONTAINER_TOOL) COMMUNITY_CATALOG="$(COMMUNITY_CATALOG)" COMMUNITY_OPERATORS_DIR="$(COMMUNITY_OPERATORS_DIR)" COMMUNITY_BUNDLE_VERSION="$(COMMUNITY_BUNDLE_VERSION)" COMMUNITY_REVIEWERS="$(COMMUNITY_REVIEWERS)" olm/bin/prepare-community-bundle.sh

##@ Build Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
KUBECTL ?= kubectl
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
HUSKY ?= $(LOCALBIN)/husky
OPERATOR_SDK ?= $(LOCALBIN)/operator-sdk
OPM ?= $(LOCALBIN)/opm

## Tool Versions
KUSTOMIZE_VERSION ?= v5.7.1
CONTROLLER_TOOLS_VERSION ?= v0.19.0
# Keep the scorecard-test image tags in config/scorecard/config.yaml in sync with this version.
OPERATOR_SDK_VERSION ?= v1.42.3
# The opm binary renders the catalog, the opm image in olm/catalog/catalog.Dockerfile serves it, both versions are
# independent of each other.
OPM_VERSION ?= v1.74.0

.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary. If wrong version is installed, it will be removed before downloading.
$(KUSTOMIZE): $(LOCALBIN)
	@if test -x $(LOCALBIN)/kustomize && ! $(LOCALBIN)/kustomize version | grep -q $(KUSTOMIZE_VERSION); then \
		echo "$(LOCALBIN)/kustomize version is not expected $(KUSTOMIZE_VERSION). Removing it before installing."; \
		rm -rf $(LOCALBIN)/kustomize; \
	fi
	test -s $(LOCALBIN)/kustomize || GOBIN=$(LOCALBIN) go install sigs.k8s.io/kustomize/kustomize/v5@$(KUSTOMIZE_VERSION)

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary. If wrong version is installed, it will be overwritten.
$(CONTROLLER_GEN): $(LOCALBIN)
	test -s $(LOCALBIN)/controller-gen && $(LOCALBIN)/controller-gen --version | grep -q $(CONTROLLER_TOOLS_VERSION) || \
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: envtest
envtest: $(ENVTEST) ## Download envtest-setup locally if necessary.
$(ENVTEST): $(LOCALBIN)
	test -s $(LOCALBIN)/setup-envtest || GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest

.PHONY: operator-sdk
operator-sdk: $(LOCALBIN) ## Download operator-sdk locally if necessary. If wrong version is installed, it will be overwritten.
	@test -s $(OPERATOR_SDK) && $(OPERATOR_SDK) version | grep -q $(OPERATOR_SDK_VERSION) || { \
		set -e; \
		curl -sSfLo $(OPERATOR_SDK) https://github.com/operator-framework/operator-sdk/releases/download/$(OPERATOR_SDK_VERSION)/operator-sdk_$(shell go env GOOS)_$(shell go env GOARCH); \
		chmod +x $(OPERATOR_SDK); \
	}

.PHONY: opm
opm: $(LOCALBIN) ## Download opm locally if necessary. If wrong version is installed, it will be overwritten.
	@test -s $(OPM) && $(OPM) version | grep -q $(OPM_VERSION) || { \
		set -e; \
		curl -sSfLo $(OPM) https://github.com/operator-framework/operator-registry/releases/download/$(OPM_VERSION)/$(shell go env GOOS)-$(shell go env GOARCH)-opm; \
		chmod +x $(OPM); \
	}

.PHONY: husky-install
husky-install:
ifeq ("${CI}","true")
	@echo "CI: skipping husky-install in CI"
else
	(test -d .git && (test -s $(HUSKY) || GOBIN=$(LOCALBIN) go install github.com/automation-co/husky@latest)) || true
endif

# Install git hooks, but only if .git actually exists (this helps with git worktrees, where .git does not exist).
.PHONY: husky-setup-hooks
husky-setup-hooks: husky-install
ifeq ("${CI}","true")
	@echo "CI: skipping husky-setup-hooks in CI"
else
	(test -d .git && $(HUSKY) install) || true
endif
