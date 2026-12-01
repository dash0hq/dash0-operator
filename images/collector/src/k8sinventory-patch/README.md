# Patch for internal/k8sinventory

The collector image is built against a patched copy of the contrib module
`github.com/open-telemetry/opentelemetry-collector-contrib/internal/k8sinventory`, with the changes to
`watch/observer.go` and `watch/observer_test.go` from
[opentelemetry-collector-contrib#53011](https://github.com/open-telemetry/opentelemetry-collector-contrib/pull/53011)
(commit `de03135910286ae6cce936a99cd73550746d6300`).
`53011.diff` is the `internal/k8sinventory` part of that pull request, unchanged.

## Why

The `k8s_events` receiver and the `k8s_objects` receiver in watch mode share the watch observer in `watch/observer.go`.
Upstream, it only lists again after an HTTP 410 from the API server.
When the API server keeps ending the watch for a stale `resourceVersion` without a 410 (for example with an in-band
`500` watch error, or with a 410 when the watch request is made), client-go's `RetryWatcher` retries from the same
`resourceVersion` forever and logs nothing at default log levels.
The receiver then silently stops delivering events or objects until the collector restarts, see
[opentelemetry-collector-contrib#51982](https://github.com/open-telemetry/opentelemetry-collector-contrib/issues/51982).
The patch adds a stall detector that lists again after repeated short watch restarts without `resourceVersion`
progress, and lists again immediately when the watch request fails with a 410.

## How

`prepare-patched-k8sinventory.sh` downloads `internal/k8sinventory` in the contrib version of the k8s_events receiver
in `../builder/config.yaml`, removes the module's `replace` directives (they only resolve inside the contrib
repository), and applies `53011.diff`.
It writes the result to `../k8sinventory`, which the `replaces` section of `../builder/config.yaml` and the `replace`
directive of `../watchstalltest/go.mod` point to.
That directory is generated and not checked in:
* The Dockerfile of the collector image runs the script before building the collector.
* `make collector-k8sinventory-patched` runs it locally; the Makefile targets that need the patched module
  (`collector-k8sinventory-unit-tests`, `collector-watch-stall-tests`, `golangci-lint`, `go-mod-tidy`) depend on it.

Since the module always follows the contrib version of the builder config, contrib updates need no manual steps as
long as the patch applies.
The test module `../watchstalltest` checks that the k8s_events and k8s_objects receivers recover from a stalled watch;
its versions are updated together with the builder config by
`.github/workflows/scripts/update-collector-components-check-and-bump-versions.sh`.

## When the script fails

* If a contrib release contains the changes of #53011, the script fails and reports that the patch is no longer needed.
  Remove the patch (see below).
* If the patch neither applies nor is already part of the module, the script fails as well. Either upstream has released a
  different version of the fix, then remove the patch, or upstream has changed `watch/observer.go` in a way that
  conflicts with the patch, then update `53011.diff` for the new version.

## Removal

Once a contrib release that contains a fix for #51982 is used, revert the changes from the PR that has added this file.
That is, remove
* this directory,
* the `replaces` entry for `internal/k8sinventory` in `../builder/config.yaml`, the `COPY` and `RUN` instructions for
  this directory in `../../Dockerfile`, and `bash` in its `apk add` instruction,
* the target `collector-k8sinventory-patched` and its use as a prerequisite, the target
  `collector-k8sinventory-unit-tests`, and the `-not -path ./images/collector/src/k8sinventory/\*` exclusions in the
  `Makefile`,
* the entry for `/images/collector/src/k8sinventory/` in `.gitignore`,
* `patched_k8sinventory_dir`, `prepare_patched_k8sinventory`, the call of the script and the handling of
  `patch_conflict` in `.github/workflows/scripts/update-collector-components-check-and-bump-versions.sh`, and the
  `patch_conflict` paragraph of the pull request description in
  `.github/workflows/scripts/update-collector-components-create-pr.sh`,
* the step for this directory in `.claude/skills/dependency-update-impact-check/collector.md`.

Optionally, `../watchstalltest` coud be kept (without the `replace` directive for
`internal/k8sinventory` in its `go.mod`) even after removing the patch, as a regression test.
The value of a single, rather specific regression test for upstream is questionable though.
