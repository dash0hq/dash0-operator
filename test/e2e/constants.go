// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import "fmt"

const (
	applicationUnderTestNamespace = "e2e-test-ns"

	runtimeTypeLabelDotnet   = ".NET"
	applicationPathDotnet    = "test-resources/dotnet"
	workloadNameDotnet       = "dash0-operator-dotnet-test"
	releaseNameDotnetPrefix  = "dotnet"
	releaseNameDotnet6Prefix = "dotnet6"
	releaseNameDotnet8Prefix = "dotnet8"

	runtimeTypeLabelJvm  = "JVM"
	applicationPathJvm   = "test-resources/jvm/spring-boot"
	workloadNameJvm      = "dash0-operator-jvm-spring-boot-test"
	releaseNameJvmPrefix = "jvm"

	runtimeTypeLabelNodeJs  = "Node.js"
	applicationPathNodeJs   = "test-resources/node.js/express"
	workloadNameNodeJs      = "dash0-operator-nodejs-20-express-test"
	releaseNameNodeJsPrefix = "nodejs"

	runtimeTypeLabelPython  = "Python"
	applicationPathPython   = "test-resources/python/flask"
	workloadNamePython      = "dash0-operator-python-flask-test"
	releaseNamePythonPrefix = "python"

	runtimeTypeLabelRuby  = "Ruby"
	applicationPathRuby   = "test-resources/ruby/rails"
	workloadNameRuby      = "dash0-operator-ruby-rails-test"
	releaseNameRubyPrefix = "ruby"

	defaultIngressPort = "8080"

	// The Ginkgo labels that split the suite into the shards which test-resources/bin/e2e-shards.sh runs in parallel,
	// each against its own cluster. The label filters of the shards are defined in that script.
	e2eShard1Label = "e2e-shard-1"
	e2eShard2Label = "e2e-shard-2"
	e2eShard3Label = "e2e-shard-3"
)

var (
	chartPathDotnet = fmt.Sprintf("%s/helm-chart", applicationPathDotnet)
	chartPathJvm    = fmt.Sprintf("%s/helm-chart", applicationPathJvm)
	chartPathNodeJs = fmt.Sprintf("%s/helm-chart", applicationPathNodeJs)
	chartPathPython = fmt.Sprintf("%s/helm-chart", applicationPathPython)
	chartPathRuby   = fmt.Sprintf("%s/helm-chart", applicationPathRuby)
)
