include $(CURDIR)/hack/tools.mk

SHELL	      ?= /bin/bash
EXTENDED_PATH ?= $(CURDIR)/hack/bin:$(PATH)

ARGO_CD_CHART_VERSION		:= 10.10.5
ARGO_ROLLOUTS_CHART_VERSION := 2.43.8
CERT_MANAGER_CHART_VERSION 	:= 1.21.2

GO_LINT_EXTRA_FLAGS 	?= --output.text.print-issued-lines --output.text.colors

GO_TEST_ARGS ?=

VERSION_PACKAGE := github.com/akuity/kargo/pkg/x/version

# Default to docker, but support alternative container runtimes that are CLI-compatible with Docker
CONTAINER_RUNTIME ?= docker

IMAGE_REPO 			?= kargo
LOCAL_REG_PORT			?= 5001
BASE_IMAGE 			?= localhost:$(LOCAL_REG_PORT)/$(IMAGE_REPO)-base
APKO_IMAGE 			?= cgr.dev/chainguard/apko
IMAGE_TAG 			?= dev
IMAGE_PUSH 			?= false
IMAGE_PLATFORMS 	?=
DOCKER_BUILD_OPTS 	=

DOCS_PORT ?= 3000

# Intelligently choose to build a multi-arch image if the intent is to push to a
# container registry (IMAGE_PUSH=true). If not pushing, build an single-arch
# image for the local architecture. Honor IMAGE_PLATFORMS above all.
ifeq ($(strip $(IMAGE_PUSH)),true)
  override DOCKER_BUILD_OPTS += --push
  ifeq ($(strip $(IMAGE_PLATFORMS)),)
    override DOCKER_BUILD_OPTS += --platform=linux/amd64,linux/arm64
  endif
endif
ifneq ($(strip $(IMAGE_PLATFORMS)),)
  override DOCKER_BUILD_OPTS += --platform=$(IMAGE_PLATFORMS)
endif

# These enable cross-compiling the CLI binary for any desired OS and CPU
# architecture. Even if building inside a container, they will default to the
# developer's native OS and CPU architecture.
#
# Note: We use `uname` instead of `go env` because if a developer intends to
# build inside a container, it's possible they may not have Go installed on the
# host machine.
#
# This only works on Linux and macOS. Windows users are advised to undertake
# Kargo development activities inside WSL2.
GOOS ?= $(shell uname -s | tr '[:upper:]' '[:lower:]')
GOARCH ?= $(shell uname -m)
ifeq ($(GOARCH), x86_64)
	override GOARCH = amd64
endif

KARGO_EXTERNAL_WEBHOOKS_SERVER_HOSTNAME ?=

# kargo-yaml is a Rust crate. cargo has to run from inside it, rather than with
# --manifest-path, because that is where rustup finds rust-toolchain.toml.
KARGO_YAML_DIR := $(CURDIR)/cmd/kargo-yaml

################################################################################
# Tests                                                                        #
#                                                                              #
# These targets are used by our continuous integration processes. Use these    #
# directly at your own risk -- they assume required tools (and correct         #
# versions thereof) to be present on your system.                              #
#                                                                              #
# If you prefer to execute these tasks in a container that is pre-loaded with  #
# required tools, refer to the hacking section toward the bottom of this file. #
################################################################################

.PHONY: lint
lint: lint-go lint-charts lint-ui lint-kargo-yaml

.PHONY: format
format: format-go format-ui format-kargo-yaml

.PHONY: lint-go
lint-go: install-golangci-lint
	{ \
		set -e; \
		for mod in $$(find . -maxdepth 5 -type f -name 'go.mod' | grep -v tools); do \
			echo "Linting $$(dirname $${mod}) ..."; \
			cd $$(dirname $${mod}); \
			$(GOLANGCI_LINT) run --config $(CURDIR)/.golangci.yaml $(GO_LINT_EXTRA_FLAGS); \
			cd - > /dev/null; \
		done; \
	}

.PHONY: format-go
format-go:
	{ \
		set -e; \
		for mod in $$(find . -maxdepth 5 -type f -name 'go.mod' | grep -v tools); do \
			echo "Fixing $$(dirname $${mod}) ..."; \
			cd $$(dirname $${mod}); \
			$(GOLANGCI_LINT) run --fix --config $(CURDIR)/.golangci.yaml; \
			cd - > /dev/null; \
		done; \
	}

.PHONY: lint-kargo-yaml
lint-kargo-yaml:
	cd $(KARGO_YAML_DIR) && cargo fmt --check
	cd $(KARGO_YAML_DIR) && cargo clippy --locked --all-targets -- -D warnings

.PHONY: format-kargo-yaml
format-kargo-yaml:
	cd $(KARGO_YAML_DIR) && cargo fmt

.PHONY: lint-charts
lint-charts: install-helm
	cd charts/kargo && \
	$(HELM) dep up && \
	$(HELM) lint .

# helm-unittest plugin version used by `make test-chart`.
HELM_UNITTEST_VERSION ?= v1.1.0

.PHONY: test-chart
test-chart: install-helm
	@# stdout of the install is redirected to silence the plugin's usage
	@# banner; errors still surface on stderr. Helm 4 verifies plugins by
	@# default, which a Git source can't support, so it is skipped: the plugin
	@# is still pinned to HELM_UNITTEST_VERSION.
	$(HELM) plugin list | grep -q unittest || \
		$(HELM) plugin install --verify=false --version $(HELM_UNITTEST_VERSION) https://github.com/helm-unittest/helm-unittest >/dev/null
	cd charts/kargo && \
	$(HELM) dep up && \
	$(HELM) unittest .

.PHONY: lint-ui
lint-ui:
	pnpm --dir=ui install --dev
	pnpm --dir=ui run lint

.PHONY: typecheck-ui
typecheck-ui:
	pnpm --dir=ui install
	pnpm --dir=ui run typecheck

.PHONY: test-unit-ui
test-unit-ui:
	pnpm --dir=ui install
	pnpm --dir=ui exec vitest run

.PHONY: format-ui
format-ui:
	pnpm --dir=ui install --dev
	pnpm --dir=ui run lint:fix

.PHONY: test-unit
test-unit: test-unit-go test-unit-kargo-yaml

.PHONY: test-unit-go
test-unit-go: install-helm
	{ \
		set -e; \
		for mod in $$(find . -maxdepth 5 -type f -name 'go.mod' | grep -v tools); do \
			echo "Testing $$(dirname $${mod}) ..."; \
			cd $$(dirname $${mod}); \
			PATH="$(EXTENDED_PATH)" go test \
				-v \
				-timeout=300s \
				-race \
				-coverprofile=coverage.txt \
				-covermode=atomic \
				-count=1 \
				./... $(GO_TEST_ARGS); \
			cd - > /dev/null; \
		done; \
	}

.PHONY: test-unit-kargo-yaml
test-unit-kargo-yaml:
	cd $(KARGO_YAML_DIR) && cargo test --locked

# The development database, which db-migrate and test-db target by default.
DATABASE_URL ?= postgres://kargo:kargo@127.0.0.1:15432/kargo?sslmode=disable

# Runs the database integration tests against DATABASE_URL. Each test creates
# and drops its own database on that server. Coverage spans every package under
# pkg/database, since much of it (sqlc queries, stores) is only reachable here.
.PHONY: test-db
test-db:
	DATABASE_URL=$(DATABASE_URL) go test \
		-race \
		-count=1 \
		-tags=integration,db \
		-coverprofile=coverage.txt \
		-covermode=atomic \
		-coverpkg=./pkg/database/... \
		./pkg/database/...

# Flags for the benchmarks of kargo-yaml, each written as -flag=value.
KARGO_YAML_BENCH_ARGS ?= -benchtime=1s

# Compares the memory and time of kargo-yaml (cmd/kargo-yaml) with the Go code
# it replaced, by input size. Memory is only measured on Linux: elsewhere, use
# hack-bench-kargo-yaml. See pkg/kargoyaml/bench_test.go for how to read the
# results.
.PHONY: bench-kargo-yaml
bench-kargo-yaml:
	cd cmd/kargo-yaml && cargo build --release --locked
	KARGO_YAML_PATH=$(CURDIR)/cmd/kargo-yaml/target/release/kargo-yaml go test \
		-run '^$$' \
		-bench . \
		-timeout=60m \
		$(KARGO_YAML_BENCH_ARGS) \
		./pkg/kargoyaml/

################################################################################
# Builds                                                                       #
#                                                                              #
# These targets are used by our continuous integration and release processes.  #
# Use these directly at your own risk -- they assume required tools            #
# correct versions thereof) to be present on your system.                      #
#                                                                              #
# If you prefer to execute these tasks in a container that is pre-loaded with  #
# required tools, refer to the hacking section toward the bottom of this file. #
################################################################################

################################################################################
# Build: Targets to help build                                                 #
################################################################################

.PHONY: clean
clean:
	rm -rf build

.PHONY: build-base-image
build-base-image:
	mkdir -p build
	chmod 0777 build
	cp kargo-base.apko.yaml build
	$(CONTAINER_RUNTIME) run \
		--rm \
		-v $(dir $(realpath $(firstword $(MAKEFILE_LIST))))build:/build \
		-w /build \
		$(APKO_IMAGE) \
		build kargo-base.apko.yaml $(BASE_IMAGE) kargo-base.tar.gz
	$(CONTAINER_RUNTIME) image load -i build/kargo-base.tar.gz

.PHONY: build-cli
build-cli:
	CGO_ENABLED=0 go build \
		-ldflags "-w -X $(VERSION_PACKAGE).version=$(VERSION) -X $(VERSION_PACKAGE).buildDate=$$(date -u +'%Y-%m-%dT%H:%M:%SZ') -X $(VERSION_PACKAGE).gitCommit=$(GIT_COMMIT) -X $(VERSION_PACKAGE).gitTreeState=$(GIT_TREE_STATE)" \
		-o bin/kargo-$(GOOS)-$(GOARCH)$(shell [ ${GOOS} = windows ] && echo .exe) \
		./cmd/cli

# Builds kargo-yaml for the local OS and CPU architecture, into
# cmd/kargo-yaml/target/release. The image builds its own static Linux binary
# (see the Dockerfile's kargo-yaml-builder stage).
.PHONY: build-kargo-yaml
build-kargo-yaml:
	cd $(KARGO_YAML_DIR) && cargo build --release --locked

.PHONY: build-governance-bot
build-governance-bot:
	CGO_ENABLED=0 go build \
		-ldflags "-w -s" \
		-o bin/governance-bot \
		./cmd/governance-bot

.PHONY: build-governance-bot-lambda
build-governance-bot-lambda:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build \
		-ldflags "-w -s" \
		-o bin/governance-bot-lambda/bootstrap \
		./cmd/governance-bot

.PHONY: package-governance-bot-lambda
package-governance-bot-lambda: build-governance-bot-lambda
	cd bin/governance-bot-lambda && zip -j governance-bot.zip bootstrap
	@echo "Package ready: bin/governance-bot-lambda/governance-bot.zip"

.PHONY: sign-and-notarize-cli
sign-and-notarize-cli: install-quill
	$(QUILL) sign-and-notarize --p12 $(QUILL_SIGN_P12) $(KARGO_BIN_PATH)

################################################################################
# Used for Nightly/Unstable builds                                              #
################################################################################

.PHONY: build-nightly-cli
build-nightly-cli:
	CGO_ENABLED=0 go build \
		-ldflags "-w -X $(VERSION_PACKAGE).version=$(VERSION) -X $(VERSION_PACKAGE).buildDate=$$(date -u +'%Y-%m-%dT%H:%M:%SZ') -X $(VERSION_PACKAGE).gitCommit=$(GIT_COMMIT) -X $(VERSION_PACKAGE).gitTreeState=$(GIT_TREE_STATE)" \
		-o bin/kargo-cli/${VERSION}/${GOOS}/${GOARCH}/kargo$(shell [ ${GOOS} = windows ] && echo .exe) ./cmd/cli


################################################################################
# Code generation: To be run after modifications to API types                  #
################################################################################

.PHONY: codegen
codegen: codegen-openapi codegen-controller codegen-schema-to-go codegen-ui codegen-docs codegen-db

.PHONY: codegen-openapi
codegen-openapi: install-jq install-openapi-generator-cli
	rm -f swagger.json
	rm -rf /tmp/swagger-build
	mkdir -p /tmp/swagger-build
	go tool swag init \
		--generalInfo pkg/server/rest_router.go \
		--output /tmp/swagger-build \
		--parseDependency \
		--parseInternal \
		--outputTypes json
	mv /tmp/swagger-build/swagger.json .
	rm -rf /tmp/swagger-build
	hack/codegen/fix-swagger-spec.sh swagger.json
	./hack/codegen/generate-go-client.sh
	pnpm --dir=ui install --dev
	pnpm --dir=ui run generate:api

.PHONY: codegen-controller
codegen-controller:
	go tool controller-gen \
		rbac:roleName=manager-role \
		crd \
		webhook \
		paths=./api/v1alpha1/... \
		output:crd:artifacts:config=charts/kargo/resources/crds
	go tool controller-gen \
		object:headerFile=hack/boilerplate.go.txt \
		paths="{./api/..., ./pkg/..., ./cmd/...}"

.PHONY: codegen-bitbucket-client
codegen-bitbucket-client:
	cd pkg/gitprovider/bitbucket/cloud && go tool oapi-codegen --config spec/oapi-codegen.yaml spec/bitbucket.gen.json
	cd pkg/gitprovider/bitbucket/datacenter && go tool oapi-codegen --config spec/oapi-codegen.yaml spec/bitbucket-datacenter.gen.json

.PHONY: codegen-schema-to-go
codegen-schema-to-go:
	npm install -g quicktype@23.0.176
	./hack/codegen/promotion-step-configs.sh
	./hack/codegen/subscriptions.sh

.PHONY: codegen-ui
codegen-ui:
	pnpm --dir=ui install --dev
	pnpm --dir=ui run generate:schema

.PHONY: codegen-docs
codegen-docs:
	npm install -g @bitnami/readme-generator-for-helm
	pnpm install --dir docs
	bash hack/helm-docs/helm-docs.sh

.PHONY: codegen-db
codegen-db:
ifneq ($(wildcard db/queries/*.sql),)
	go tool sqlc generate
endif

################################################################################
# Hack: Targets to help you hack                                               #
#                                                                              #
# These targets minimize required developer setup by executing in a container  #
# that is pre-loaded with required tools.                                      #
################################################################################

# Prevents issues with vcs stamping within docker containers.
GOFLAGS="-buildvcs=false"

# kargo-yaml's build output goes to a volume rather than the bind-mounted
# cmd/kargo-yaml/target, where it would mix with builds made on the host.
DOCKER_OPTS := -it \
	--rm \
	-e GOFLAGS=$(GOFLAGS) \
	-e GO_TEST_ARGS=$(GO_TEST_ARGS) \
	-e CARGO_TARGET_DIR=/home/user/kargo-yaml-target \
	-v gomodcache:/home/user/gocache \
	-v cargoregistry:/usr/local/cargo/registry \
	-v kargo-yaml-target:/home/user/kargo-yaml-target \
	-v $(dir $(realpath $(firstword $(MAKEFILE_LIST)))):/workspaces/kargo \
	-v /workspaces/kargo/ui/node_modules \
	-w /workspaces/kargo

DOCKER_CMD := $(CONTAINER_RUNTIME) run $(DOCKER_OPTS) kargo:dev-tools

DEV_TOOLS_BUILD_OPTS =

# Intelligently choose to load the image into the local Docker daemon
# depending on whether or not Docker Buildx is available.
BUILDX_AVAILABLE ?= $(shell $(CONTAINER_RUNTIME) buildx inspect >/dev/null 2>&1 && echo true || echo false)
ifeq ($(BUILDX_AVAILABLE),true)
	override DEV_TOOLS_BUILD_OPTS += --load
endif

ifeq ($(GOOS),linux)
	override DEV_TOOLS_BUILD_OPTS += --build-arg USER_ID=$(shell id -u)
	override DEV_TOOLS_BUILD_OPTS += --build-arg GROUP_ID=$(shell id -g)
endif

.PHONY: hack-build-dev-tools
hack-build-dev-tools:
	$(CONTAINER_RUNTIME) build $(DEV_TOOLS_BUILD_OPTS) \
		-f Dockerfile.dev -t kargo:dev-tools .

.PHONY: hack-lint
hack-lint: hack-build-dev-tools
	$(DOCKER_CMD) make lint

.PHONY: hack-format
hack-format: hack-build-dev-tools
	$(DOCKER_CMD) make format

.PHONY: hack-lint-go
hack-lint-go: hack-build-dev-tools
	$(DOCKER_CMD) make lint-go

.PHONY: hack-lint-charts
hack-lint-charts: hack-build-dev-tools
	$(DOCKER_CMD) make lint-charts

.PHONY: hack-test-chart
hack-test-chart: hack-build-dev-tools
	$(DOCKER_CMD) make test-chart

.PHONY: hack-lint-kargo-yaml
hack-lint-kargo-yaml: hack-build-dev-tools
	$(DOCKER_CMD) make lint-kargo-yaml

.PHONY: hack-lint-ui
hack-lint-ui: hack-build-dev-tools
	$(DOCKER_CMD) make lint-ui

.PHONY: hack-test-unit
hack-test-unit: hack-build-dev-tools
	$(DOCKER_CMD) make test-unit

.PHONY: hack-codegen
hack-codegen: hack-build-dev-tools
	$(DOCKER_CMD) make codegen

# Runs bench-kargo-yaml's benchmarks in a Linux container, where memory is
# measured, with kargo-yaml built as it is for the Kargo image.
# GOARCH above comes from uname -m, which is x86_64 rather than amd64 on Intel
# Linux; go and the image platform both need Go's name for the architecture.
KARGO_YAML_BENCH_GOARCH ?= $(shell go env GOARCH)

.PHONY: hack-bench-kargo-yaml
hack-bench-kargo-yaml:
	$(CONTAINER_RUNTIME) build \
		--platform linux/$(KARGO_YAML_BENCH_GOARCH) \
		--target kargo-yaml \
		--output type=local,dest=bin/kargoyaml-bench \
		.
	CGO_ENABLED=0 GOOS=linux GOARCH=$(KARGO_YAML_BENCH_GOARCH) go test -c \
		-o bin/kargoyaml-bench/kargoyaml-bench.test \
		./pkg/kargoyaml/
	$(CONTAINER_RUNTIME) run --rm \
		-v $(CURDIR)/bin/kargoyaml-bench:/kargoyaml-bench:ro \
		-e KARGO_YAML_PATH=/kargoyaml-bench/kargo-yaml \
		docker.io/library/alpine:3 \
		/kargoyaml-bench/kargoyaml-bench.test \
			-test.run '^$$' \
			-test.bench . \
			-test.timeout=60m \
			$(patsubst -%,-test.%,$(KARGO_YAML_BENCH_ARGS))

# Build an image. Example usages:
#
# Build image for local architecture (kargo:dev)
#   make hack-build
#
# Push a multi-arch image to a personal repository (myusername/kargo:latest)
#   make hack-build IMAGE_REPO=myusername/kargo IMAGE_PUSH=true IMAGE_TAG=latest
#
# Build a linux/amd64 image with a docker build option to not re-use docker build cache
# 	make hack-build IMAGE_PLATFORMS=linux/amd64 DOCKER_BUILD_OPTS=--no-cache
.PHONY: hack-build
hack-build: build-base-image
	{ \
		$(CONTAINER_RUNTIME) run -d -p $(LOCAL_REG_PORT):5000 --name tmp-registry registry:3.0.0; \
		trap '$(CONTAINER_RUNTIME) rm -f tmp-registry' EXIT; \
		$(CONTAINER_RUNTIME) push $(BASE_IMAGE):latest-amd64; \
		$(CONTAINER_RUNTIME) push $(BASE_IMAGE):latest-arm64; \
		$(CONTAINER_RUNTIME) buildx build \
			$(DOCKER_BUILD_OPTS) \
			--network host \
			--build-arg BASE_IMAGE=$(BASE_IMAGE) \
			--build-arg GIT_COMMIT=$(shell git rev-parse HEAD) \
			--build-arg GIT_TREE_STATE=$(shell if [ -z "`git status --porcelain`" ]; then echo "clean" ; else echo "dirty"; fi) \
			--tag $(IMAGE_REPO):$(IMAGE_TAG) \
			.;\
	}

.PHONY: hack-build-cli
hack-build-cli: hack-build-dev-tools
	@# Local values of GOOS and GOARCH get passed into the container.
	$(DOCKER_CMD) sh -c 'GOOS=$(GOOS) GOARCH=$(GOARCH) make build-cli'

.PHONY: hack-build-governance-bot
hack-build-governance-bot: hack-build-dev-tools
	@# Local values of GOOS and GOARCH get passed into the container.
	$(DOCKER_CMD) sh -c 'GOOS=$(GOOS) GOARCH=$(GOARCH) make build-governance-bot'

.PHONY: hack-kind-up
hack-kind-up:
	# ctlptl shells out to the `kind` binary, so build it (pinned via go.mod)
	# onto PATH before invoking ctlptl.
	go build -o hack/bin/kind sigs.k8s.io/kind
	PATH="$(EXTENDED_PATH)" go tool ctlptl apply -f hack/kind/cluster.yaml

.PHONY: hack-k3d-up
hack-k3d-up: install-k3d
	PATH="$(EXTENDED_PATH)" go tool ctlptl apply -f hack/k3d/cluster.yaml

.PHONY: hack-tilt-up
hack-tilt-up: install-tilt install-helm
	PATH="$(EXTENDED_PATH)" $(TILT) up

.PHONY: hack-tilt-down
hack-tilt-down: install-tilt
	PATH="$(EXTENDED_PATH)" $(TILT) down

# Applies pending migrations to the development database through the same
# subcommand the chart's migration Job runs, so development exercises the
# production path. Override DATABASE_URL to target another database.
.PHONY: db-migrate
db-migrate:
	DATABASE_URL=$(DATABASE_URL) go run ./cmd/controlplane migrate

# Opens psql inside the development PostgreSQL pod, so no client needs to be
# installed locally and the client always matches the server.
.PHONY: db-shell
db-shell:
	kubectl exec -it -n kargo kargo-postgres-0 -- psql -U kargo -d kargo

.PHONY: hack-kind-down
hack-kind-down:
	# ctlptl shells out to the `kind` binary, so build it (pinned via go.mod)
	# onto PATH before invoking ctlptl.
	go build -o hack/bin/kind sigs.k8s.io/kind
	PATH="$(EXTENDED_PATH)" go tool ctlptl delete -f hack/kind/cluster.yaml

.PHONY: hack-k3d-down
hack-k3d-down: install-k3d
	PATH="$(EXTENDED_PATH)" go tool ctlptl delete -f hack/k3d/cluster.yaml

.PHONY: hack-install-prereqs
hack-install-prereqs: hack-install-cert-manager hack-install-argocd hack-install-argo-rollouts

.PHONY: hack-install-cert-manager
hack-install-cert-manager: install-helm
	$(HELM) upgrade cert-manager cert-manager \
		--repo https://charts.jetstack.io \
		--version $(CERT_MANAGER_CHART_VERSION) \
		--install \
		--create-namespace \
		--namespace cert-manager \
		--set crds.enabled=true \
		--wait

.PHONY: hack-install-argocd
hack-install-argocd: install-helm
	$(HELM) upgrade argocd argo-cd \
		--repo https://argoproj.github.io/argo-helm \
		--version $(ARGO_CD_CHART_VERSION) \
		--install \
		--create-namespace \
		--namespace argocd \
		--set 'configs.secret.argocdServerAdminPassword=$$2a$$10$$5vm8wXaSdbuff0m9l21JdevzXBzJFPCi8sy6OOnpZMAG.fOXL7jvO' \
		--set 'configs.params."application\.namespaces"=*' \
		--set server.service.type=NodePort \
		--set server.service.nodePortHttp=30080 \
		--wait

.PHONY: hack-install-argo-rollouts
hack-install-argo-rollouts: install-helm
	$(HELM) upgrade argo-rollouts argo-rollouts \
		--repo https://argoproj.github.io/argo-helm \
		--version $(ARGO_ROLLOUTS_CHART_VERSION) \
		--install \
		--create-namespace \
		--namespace argo-rollouts \
		--wait

.PHONY: hack-uninstall-prereqs
hack-uninstall-prereqs: hack-uninstall-argo-rollouts hack-uninstall-argocd hack-uninstall-cert-manager

.PHONY: hack-uninstall-argo-rollouts
hack-uninstall-argo-rollouts: install-helm
	$(HELM) delete argo-rollouts --namespace argo-rollouts

.PHONY: hack-uninstall-argocd
hack-uninstall-argocd: install-helm
	$(HELM) delete argocd --namespace argocd

.PHONY: hack-uninstall-cert-manager
hack-uninstall-cert-manager: install-helm
	$(HELM) delete cert-manager --namespace cert-manager

.PHONY: hack-ngrok
hack-ngrok:
	ngrok http --hostname=$(KARGO_EXTERNAL_WEBHOOKS_SERVER_HOSTNAME) 30083

################################################################################
# Docs                                                                         #
#                                                                              #
# Convenience targets for building and running the documentation site natively #
# or in a container.                                                           #
################################################################################

.PHONY: hack-serve-docs
hack-serve-docs: hack-build-dev-tools
	$(CONTAINER_RUNTIME) run $(DOCKER_OPTS) -p $(DOCS_PORT):$(DOCS_PORT) kargo:dev-tools make serve-docs

.PHONY: serve-docs
serve-docs:
	cd docs && pnpm install && pnpm start
