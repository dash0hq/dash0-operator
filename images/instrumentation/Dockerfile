# SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# download the opentelemetry-injector binary for the target architecture and verify it against the SHA-256 pinned in
# opentelemetry-injector/version (KEY=value lines sourced by this stage, written by opentelemetry-injector/update.sh)
FROM alpine:3.24.4 AS download-injector-binary

RUN apk add --no-cache wget

COPY opentelemetry-injector/version /tmp/opentelemetry-injector-version

ARG TARGETARCH
RUN . /tmp/opentelemetry-injector-version && \
  case ${TARGETARCH} in \
    amd64) injector_binary="libotelinject_amd64.so"; expected_sha256="${OPENTELEMETRY_INJECTOR_SHA256_AMD64:?}" ;; \
    arm64) injector_binary="libotelinject_arm64.so"; expected_sha256="${OPENTELEMETRY_INJECTOR_SHA256_ARM64:?}" ;; \
    *)     echo "architecture unsupported: ${TARGETARCH}" && exit 1 ;; \
  esac && \
  wget -q -O /libotelinject.so "https://github.com/open-telemetry/opentelemetry-injector/releases/download/${OPENTELEMETRY_INJECTOR_VERSION:?}/${injector_binary}" && \
  echo "${expected_sha256}  /libotelinject.so" | sha256sum -c -

# download OpenTelemetry Java agent
FROM eclipse-temurin:25-jdk-noble AS build-jvm
COPY jvm /dash0-instrumentation/jvm
WORKDIR /dash0-instrumentation/jvm
RUN ./mvnw dependency:copy-dependencies \
  && cp ./target/dependency/opentelemetry-javaagent-*.jar ./build/opentelemetry-javaagent.jar \
  && cp pom.xml ./build/pom.xml \
  && cp otel-javaagent-defaults.properties ./build/otel-javaagent-defaults.properties

# build Node.js artifacts
FROM node:26.3.0-alpine3.22 AS build-node-js
RUN mkdir -p /dash0-instrumentation/node.js
WORKDIR /dash0-instrumentation/node.js
COPY node.js/package* .
RUN NPM_CONFIG_UPDATE_NOTIFIER=false \
  npm ci \
  --ignore-scripts \
  --omit=dev \
  --no-audit \
  --no-fund=true \
  # The upstream OpenTelemetry JS packages ship esm/esnext builds alongside the CJS build used by require() (see the
  # "exports" map in each package's package.json). Node.js's CJS resolver only ever matches the "default"/"require"
  # condition, so these two build trees are unused dead weight in this image; every @opentelemetry/* package on the
  # host is duplicated here for the "-1.x" compatibility line as well, further multiplying the waste. The packages are
  # either hoisted to node_modules/@opentelemetry or bundled in node_modules/@dash0/opentelemetry/node_modules, so the
  # search starts at node_modules.
  && find node_modules -type d \( -name esm -o -name esnext \) -path '*/@opentelemetry/*/build/*' -exec rm -rf {} +

# download the Dash0 OpenTelemetry .NET distribution
FROM alpine:3.24.4 AS build-dotnet
RUN apk add --no-cache \
		curl \
		tar
COPY dotnet/dash0-dotnet-distribution-version .
COPY dotnet/download-instrumentation.sh .
RUN ./download-instrumentation.sh

# download the Dash0 OpenTelemetry Python distribution source tree at a pinned release. The pin file
# (images/instrumentation/python/dash0-python-distribution-version) holds a release tag (`vX.Y.Z`) of
# github.com/dash0hq/opentelemetry-python-distribution plus the SHA-256 of the source tarball GitHub serves for that
# tag, as KEY=value lines sourced by this stage; python/update.sh writes both and rewrites the whole file, so it must
# not contain comments.
FROM alpine:3.24.4 AS download-dash0-python-distribution
RUN apk add --no-cache curl tar
COPY python/dash0-python-distribution-version /tmp/dash0-python-distribution-version
RUN . /tmp/dash0-python-distribution-version && \
  case "${DASH0_PYTHON_DISTRIBUTION_VERSION:?}" in \
    v[0-9]*.[0-9]*.[0-9]*) ;; \
    *) echo "not a release tag: ${DASH0_PYTHON_DISTRIBUTION_VERSION}" && exit 1 ;; \
  esac && \
  curl -sSfL -o /tmp/dash0-python-distribution.tar.gz \
    "https://github.com/dash0hq/opentelemetry-python-distribution/archive/${DASH0_PYTHON_DISTRIBUTION_VERSION:?}.tar.gz" && \
  echo "${DASH0_PYTHON_DISTRIBUTION_SHA256:?}  /tmp/dash0-python-distribution.tar.gz" | sha256sum -c - && \
  mkdir -p /dash0-python-distribution && \
  tar -xzf /tmp/dash0-python-distribution.tar.gz --strip-components=1 -C /dash0-python-distribution && \
  rm /tmp/dash0-python-distribution.tar.gz

# install Python artifacts (glibc)
FROM python:3.14.10-trixie AS build-python-glibc
RUN mkdir -p /dash0-instrumentation/python
WORKDIR /dash0-instrumentation/python
COPY --from=download-dash0-python-distribution /dash0-python-distribution /tmp/dash0-python-distribution
ENV PIP_DISABLE_PIP_VERSION_CHECK=1
# Install the Dash0 Python distribution's workspace packages from local paths, since a release tag can exist before its
# packages are published to PyPI. Listing them in the same pip invocation lets pip resolve the inter-dependencies
# against the local sources; a workspace package that dash0-opentelemetry depends on but that is missing from this list
# is resolved from PyPI instead. The dash0-opentelemetry package pins the full instrumentation set as regular
# dependencies, so we do not need to install any additional packages on top. Keep this list in sync with the musl stage
# below.
# The [pinned] extra pins the support libraries the distribution shares with applications (wrapt, packaging and the
# like) to the versions its release was validated against; the base metadata leaves them unpinned from 0.4.2 on.
# sitecustomize.py checks the application's packages against the all-dependencies.txt next to it. The distribution ships
# that manifest with the version ranges its injected tree supports, so it is copied along with sitecustomize.py.
RUN pip install --quiet --root-user-action ignore --target . \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-pyproto \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-common \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-grpc \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-http \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-configuration \
  '/tmp/dash0-python-distribution/packages/dash0-opentelemetry[pinned]' && \
  cp dash0/opentelemetry/injector/all-dependencies.txt all-dependencies.txt && \
  cp dash0/opentelemetry/injector/sitecustomize.py sitecustomize.py

# install Python artifacts (musl)
FROM python:3.14.10-alpine3.24 AS build-python-musl
RUN mkdir -p /dash0-instrumentation/python
WORKDIR /dash0-instrumentation/python
COPY --from=download-dash0-python-distribution /dash0-python-distribution /tmp/dash0-python-distribution
ENV PIP_DISABLE_PIP_VERSION_CHECK=1
RUN pip install --quiet --root-user-action ignore --target . \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-pyproto \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-common \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-grpc \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-exporter-otlp-pyproto-http \
  /tmp/dash0-python-distribution/packages/dash0-opentelemetry-configuration \
  '/tmp/dash0-python-distribution/packages/dash0-opentelemetry[pinned]' && \
  cp dash0/opentelemetry/injector/all-dependencies.txt all-dependencies.txt && \
  cp dash0/opentelemetry/injector/sitecustomize.py sitecustomize.py

# download the Dash0 OpenTelemetry Ruby distribution source tree at a pinned release. The pin file
# (images/instrumentation/ruby/dash0-ruby-distribution-version) holds a release tag (`vX.Y.Z`) of
# github.com/dash0hq/opentelemetry-ruby-distribution plus the SHA-256 of the source tarball GitHub serves for that
# tag, as KEY=value lines sourced by this stage; ruby/update.sh writes both and rewrites the whole file, so it must not
# contain comments.
FROM alpine:3.24.4 AS download-dash0-ruby-distribution
RUN apk add --no-cache curl tar
COPY ruby/dash0-ruby-distribution-version /tmp/dash0-ruby-distribution-version
RUN . /tmp/dash0-ruby-distribution-version && \
  case "${DASH0_RUBY_DISTRIBUTION_VERSION:?}" in \
    v[0-9]*.[0-9]*.[0-9]*) ;; \
    *) echo "not a release tag: ${DASH0_RUBY_DISTRIBUTION_VERSION}" && exit 1 ;; \
  esac && \
  curl -sSfL -o /tmp/dash0-ruby-distribution.tar.gz \
    "https://github.com/dash0hq/opentelemetry-ruby-distribution/archive/${DASH0_RUBY_DISTRIBUTION_VERSION:?}.tar.gz" && \
  echo "${DASH0_RUBY_DISTRIBUTION_SHA256:?}  /tmp/dash0-ruby-distribution.tar.gz" | sha256sum -c - && \
  mkdir -p /dash0-ruby-distribution && \
  tar -xzf /tmp/dash0-ruby-distribution.tar.gz --strip-components=1 -C /dash0-ruby-distribution && \
  rm /tmp/dash0-ruby-distribution.tar.gz

# install Ruby artifacts (glibc)
FROM ruby:4.0.10-slim-trixie AS build-ruby-glibc
# A C toolchain is only needed while installing the bundle, because a transitive dependency ships as source and compiles
# a native extension. The bundle copied into the final image contains no source gems and needs no compiler.
RUN apt-get update && \
  apt-get install -y --no-install-recommends build-essential && \
  rm -rf /var/lib/apt/lists/*
COPY --from=download-dash0-ruby-distribution /dash0-ruby-distribution /tmp/dash0-ruby-distribution
COPY ruby/install-bundle.sh /tmp/install-bundle.sh
RUN /tmp/install-bundle.sh /tmp/dash0-ruby-distribution /dash0-instrumentation/ruby

# install Ruby artifacts (musl)
FROM ruby:4.0.10-alpine3.24 AS build-ruby-musl
RUN apk add --no-cache build-base
COPY --from=download-dash0-ruby-distribution /dash0-ruby-distribution /tmp/dash0-ruby-distribution
COPY ruby/install-bundle.sh /tmp/install-bundle.sh
RUN /tmp/install-bundle.sh /tmp/dash0-ruby-distribution /dash0-instrumentation/ruby

# build the final instrumentation image
FROM alpine:3.24.4
COPY copy-instrumentation.sh /

# copy artifacts (distros, injector binary) from the build stages to the final image
COPY --from=download-injector-binary /libotelinject.so /dash0-instrumentation/injector/libotelinject.so
COPY opentelemetry-injector/injector.conf /dash0-instrumentation/injector/injector.conf
COPY opentelemetry-injector/injector-with-python.conf /dash0-instrumentation/injector/injector-with-python.conf
COPY opentelemetry-injector/injector-with-ruby.conf /dash0-instrumentation/injector/injector-with-ruby.conf
COPY opentelemetry-injector/injector-with-python-and-ruby.conf /dash0-instrumentation/injector/injector-with-python-and-ruby.conf
COPY --from=build-dotnet /glibc /dash0-instrumentation/agents/dotnet/glibc
COPY --from=build-dotnet /musl /dash0-instrumentation/agents/dotnet/musl
COPY --from=build-jvm /dash0-instrumentation/jvm/build /dash0-instrumentation/agents/jvm
COPY --from=build-node-js /dash0-instrumentation/node.js /dash0-instrumentation/agents/node.js
COPY --from=build-python-glibc /dash0-instrumentation/python /dash0-instrumentation/agents/python/glibc
COPY --from=build-python-musl /dash0-instrumentation/python /dash0-instrumentation/agents/python/musl
COPY --from=build-ruby-glibc /dash0-instrumentation/ruby /dash0-instrumentation/agents/ruby/glibc
COPY --from=build-ruby-musl /dash0-instrumentation/ruby /dash0-instrumentation/agents/ruby/musl

WORKDIR /
# A numeric non-root USER lets the kubelet verify runAsNonRoot when the pod-level runAsUser is dropped. Matches
# defaultInitContainerUser. No GID is set because runAsNonRoot only validates the UID; the group is irrelevant to it
# and defaults to 0.
USER 13020
CMD ["/copy-instrumentation.sh"]
