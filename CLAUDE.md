# CLAUDE.md

This file contains the Claude development guidelines for the dash0-operator repository.

## Planning and Execution

- You start making a plan without making any further code changes.
- You ask clarifying questions about the task.
- You then confirm the plan, and once confirmed, you start executing on it.

## Code Organization

The `api` directory contains the Go code from which the custom resource definitions for the Dash0 operator (Dash0OperatorConfiguration, Dash0Monitoring) are generated.
The `config` directory contains the Kustomize sources, which are generated from the Go code in `api`.
The Kustomize sources are not used, except as an intermediate stage for the Helm chart.
The `helm-chart/dash0-operator` directory contains the operator's Helm chart.
Its `docs` directory holds the user docs, which are synced to the Dash0 website (see `.github/workflows/sync-docs/transformations.yaml`).
The `olm` directory contains the tooling that generates the OLM bundle from the Helm chart (`olm/bin`, `olm/values-olm.yaml`, `olm/manifest-transformer`), the tests for the bundle, and the user docs for OLM installations in `olm/docs`, which are synced to the Dash0 website as well.
The generated bundle is committed in `bundle/`.
The `images` directory contains source code for auxiliary images, like the custom OpenTelemetry collector image and the instrumentation image.
The `internal` repository contains the Go code for the main operator manager image (also referred to as operator-controller).
This is where most of the operator's logic resides.
The directory `internal/collectors/otelcolresources` contains the files daemonset.config.yaml.template and internal/collectors/otelcolresources/deployment.config.yaml.template, which are the templates for the OpenTelemetry collectors the operator manages.
The directory `test/util` contains additional Go code only used in unit tests.
The directory `test/e2e` contains the end-to-end test suite.
The directory `test-resources` contains a collection of scripts for running semi-manual tests scenarios.

## Code Comments

When making changes, never add comments regarding the state before your changes - code comments are not a place for history lessons.
The motiviation for a specific change can be part of the commit comment (if you have been asked to commit).
Add godoc comments for public functions.
When inserting a new declaration directly before an existing function, type or variable, insert it above that declaration's godoc comment, not between the comment and the declaration; otherwise the comment silently becomes the godoc of the new declaration.
Check the surrounding lines of every inserted declaration for this.
Adding implementation comments in function bodies should be used very sparingly: If the code is understandable without a comment, prefer to not add implementation comments at all.
You may use implementation comments to explain non-obvious aspects, but keep it as short as possible.

## Formatting

Use the current year in the license header comment when adding new files.
Do not update the copyright year when editing files.
Use lines of 120 characters when formatting files with line breaks, except for markdown files.
Use 120 characters per line when formatting comments in Go code.
Markdown files have one sentence per line: every sentence starts on a new line, and a sentence is never broken across lines, no matter how long it is.
Do not reflow markdown by hand: after creating or editing a markdown file, run `test-resources/bin/markdown-reflow.sh <file>`, which reflows it with rumdl (configured in `.rumdl.toml`).
In Claude Code, the hook in `.claude/settings.json` runs the script automatically after every edit of a markdown file, so the file can differ from what you wrote; read it again before editing it further.
Files in the `exclude` list of `.rumdl.toml` have not been converted yet; the script leaves them unchanged, do not convert them as part of an unrelated change.

## Make Commands

Build, lint and test tasks in this repository are performed via the Makefile in the root of the repository.

- make build: build the Go code
- make lint: run all static code analysis checks (Go, Helm, shell scripts, GitHub Actions workflows, markdown).
- make test: run all unit tests (Go, Helm chart unit tests)
    - To only run the Go unit tests, run `make go-unit-tests`.
    - To only run the Helm chart unit tests, run `make helm-unit-tests`.
- make images: build all container images used by the operator.

## Common Workflows

### Linting

After changing Go code, run `make golangci-lint`.
After changing the Helm chart, run `make helm-chart-lint`.
After changing or creating bash scripts, run `make shellcheck-lint` to verify they have no issues.
After changing GitHub Actions workflows, composite actions or `.github/dependabot.yml`, run `make jactionlint`.
After creating or changing markdown files, run `make markdown-lint`.
After changing the Helm chart, `config/manifests`, `config/samples`, `config/scorecard`, `olm/` (except `olm/docs`), `PROJECT`, the CRDs or the OLM settings in the Makefile (`OPERATOR_SDK_VERSION`, `OLM_COMMITTED_BUNDLE_*`), run `make olm-bundle` to regenerate the committed OLM bundle in `bundle/`; `make olm-bundle-check` fails otherwise.

### Adding or changing a Helm value

The user docs exist in two places: `helm-chart/dash0-operator/docs` and `olm/docs/installation.md`.
OLM users cannot set Helm values, so a new or changed Helm value needs an entry in the OLM doc as well, in the section that matches how OLM users configure it:
* a value that becomes an environment variable of the operator manager: the table in "Operator Settings via the Subscription"
* a value for a workload the operator manages that has a `spec.components` field: the table in "Settings of the Managed Workloads"
* a value that switches on an optional feature: additionally a bullet in "Optional Features"
* a value without an OLM equivalent: the list in "Settings That Are Only Available with Helm"

Other fields of the Dash0 custom resources need no entry in the OLM doc, since the Helm docs that describe them apply to OLM installations as well.

### Changing the Kubernetes Custom Resource Definitions

Start by making changes to the Go code in `api/operator`.
Then run `make manifests generate` to update the Kustomize source files in `config/crd`.
The resulting changes in the directory `config/crd` need to be carried over to the respective files in `helm-chart/dash0-operator/templates/operator`, which are the Helm chart templates.
The test in `olm/crds` fails when a CRD template of the chart differs from `config/crd/bases`.

The drift check in `internal/controller/api_type_drift_checks_test.go` compares the generated schemas in `config/crd/bases` with the types of `dash0-api-client-go`: fields, JSON types, enum values, required fields and the variants of unions, which it merges the same way the CRDs model a union (one object with a `kind` field).
It reads the generated schemas, so run `make manifests` before running it.
When it fails after a CRD change or an update of the API client, align the CRD with the API, or add the difference with the reason to the allowed differences of that check.

CRD specs must be fully typed with structured Go types (enums, nested objects, required/optional markers, and kubebuilder validation annotations).
Do not use opaque string fields to hold structured data.
Validate the Go types against the canonical OpenAPI spec in `https://github.com/dash0hq/dash0hq/dash0/tree/main/modules/openapi-types/internal/spec/` to ensure they match the Dash0 API object schemas.

### Adding or changing a CRD: secret redaction in the agent0-connector

The agent0-connector executes read-only kubectl commands on behalf of an upstream agent and redacts credentials from the responses before they leave the cluster.
It hands out only what it can walk for credentials: `kubectl describe` and the output formats that reshape a response (`-o go-template/template/jsonpath/jsonpath-as-json/custom-columns`, `--template`) are rejected for every resource type, as is `-o kyaml`.
Allowed commands are
* `kubectl get` with a content-free format (`-o name`, `-o wide`, the default table), which renders no content at all
* `kubectl get` with `-o json`/`-o yaml`, for which the response is parsed, redacted and rendered again.

A CRD change has to be checked against the list of credential *field names* in `images/agent0-connector/src/kubectl/redaction.go`, which is a copy of knowledge that actually lives in `api/operator`.

Missing that step can be silent: the new credential is simply not matched, the response is still considered fully redacted, and the credential is sent to the backend in plaintext.
The test `api/operator/credential_field_coverage_test.go` is a heuristic that protects against this drift, but there is no guarantee that it will flag every change that would require updating the secret redaction.
It matches field names against a list of fragments (`token`, `key`, `header`, ...) and only looks at fields that hold a value directly - a string, or a map of strings.
It does not see a credential inside a list of name/value pairs, nor one in a free-text field, so a new credential field whose name matches no fragment passes it unnoticed.

When adding or changing a CRD, grep for `credentialFieldsPerConfigObject`, `isUrlField` and `queryParameterFieldsPerResourceKind`, read the `case` clauses of `redactDocumentNodeRecursively` for the field names that are credentials wherever they occur, and extend the fixtures in `images/agent0-connector/src/kubectl/redaction_test.go` for any new credential field.
Then run `go test ./api/operator/... -run TestAgent0ConnectorRedactsEveryCredentialField` to check the CRDs against the lists.

Note which of the lists a field belongs in: a field listed in `credentialFieldsPerConfigObject` is redacted unconditionally, while a header or query parameter value - including a query parameter of a URL whose field name is recognized as a URL by `isUrlField` - is only redacted when it does not look like a well-known non-secret value (see `wellKnownNonSecretValues`).
A field that always holds a credential belongs in the former, even when it is a header - which is why `incidentioConfig` lists `headers`.

A URL that is a credential as a whole belongs in `credentialFieldsPerConfigObject` even though its field is named `url`, which `isUrlField` also matches.
The two do not collide: the configuration object is redacted one level above, before the walk descends to the `url` key, and `redactUrlParts` leaves the placeholder alone, so the unconditional rule wins.
`TestWholeUrlCredentialWinsOverUrlFields` pins that ordering.

Kubernetes secrets are the one resource type that is not redacted but blocked: listing them and checking for the presence of a particular one is allowed (assuming custom RBAC rules have been applied via `operator.kubectlConnector.clusterRole.rules` or `operator.kubectlConnector.clusterRole.additionalRules`), serializing their data is not (see `sensitiveResourceTypes` and `sensitiveContentRequested` in `images/agent0-connector/src/kubectl/validation.go`).

When adding a new Dash0 CRD, it also needs to be added to the two copies of the default RBAC rules of the agent0-connector's ClusterRole: helm-chart/dash0-operator/files/agent0-connector-default-cluster-role-rules.yaml, from which the Helm chart renders the -manager-agent0-connector-ro ClusterRole, and `defaultAgent0ConnectorRbacRules` in internal/agent0connector/a0cresources/desired_state.go, which is what the operator grants to the agent0-connector service account.
The Go test "drift protection: the default rules of the Helm chart are in sync with desired_state.go" in internal/agent0connector/a0cresources/desired_state_test.go compares both lists and fails when they diverge, so this drift cannot go unnoticed.

### Adding a new reconciler with self-monitoring metrics

Any reconciler that implements `InitializeSelfMonitoringMetrics` (i.e. exposes counters or other OpenTelemetry instruments) must be added to the `selfMonitoringClients` slice in `internal/startup/operator_manager_startup.go`.
Missing that step is silent: the metric handle stays `nil`, `Reconcile` skips the counter update via its nil-guard, and the reconciler emits nothing for the entire process lifetime — no build error, no test failure, no runtime warning.
When wiring a new reconciler, grep for `selfMonitoringClients` and add the new entry before opening the PR.
Controllers that synchronize resources to the Dash0 API are the exception: they are created in `newApiSyncControllers`, and every list in `startDash0Controllers` takes them from there.
A test in `internal/startup` fails when a CRD with `status.synchronizationResults` has no controller in that function.

### OTEL_RESOURCE_ATTRIBUTES and the resource of the Go OTel SDK

`assembleResource` in images/pkg/common/otel.go builds its resource via `resource.New(ctx, resource.WithAttributes(...))`, without a `WithFromEnv` detector, and reads a few individual env vars (`K8S_CLUSTER_NAME`, ...) explicitly.
That does not mean `OTEL_RESOURCE_ATTRIBUTES` is ignored: `sdkmetric.WithResource` and `sdklog.WithResource` merge the resource they are given with `resource.Environment()`, so everything in `OTEL_RESOURCE_ATTRIBUTES` reaches the exported telemetry (see https://github.com/open-telemetry/opentelemetry-go/pull/5773).

### Listing Kubernetes resources with pagination

The `Limit` and `Continue` fields of controller-runtime's `client.ListOptions` compile with every client, but they only work with an uncached client (created via `client.New`, for example `startupTasksK8sClient`).
The cache-backed client (`mgr.GetClient()`) fails at runtime: it rejects a non-empty `Continue` with "continue list option is not supported by the cache", and it sets the continue token of every list result to the literal string "continue-not-supported".
A hand-written loop that feeds the returned token back into the next call therefore breaks on the second iteration, on every cluster, no matter how many objects there are.

Do not paginate resources that the controller-runtime cache holds anyway.
The informer keeps every object of a watched resource in memory for the lifetime of the operator, so paging the reads saves nothing.

When pagination is actually needed - an uncached read of a resource the operator does not watch, with potentially many or large objects - use client-go's pager together with the clientset instead of a controller-runtime client: `pager.New(pager.SimplePageFunc(...))` plus `pgr.PageSize`, see `internal/instrumentation/instrumenter.go` and `internal/util/cluster/kubernetes_version.go`.
The pager owns the continue token and falls back to a full relist when the API server expires it (410 Gone).

Note for unit tests: the controller-runtime fake client ignores `Limit` and never sets a continue token, so it always returns a single page and a broken pagination implementation passes unnoticed.
Use `k8s.io/client-go/kubernetes/fake` with a `PrependReactor` that hands out more than one chunk to cover the paging behaviour.
