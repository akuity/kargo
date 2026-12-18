ARG BASE_IMAGE=kargo-base

####################################################################################################
# ui-builder
####################################################################################################
FROM --platform=$BUILDPLATFORM docker.io/library/node:26.15.0 AS ui-builder

ARG PNPM_VERSION=11.13.0
RUN npm install --global pnpm@${PNPM_VERSION}

WORKDIR /ui
COPY ["ui/package.json", "ui/pnpm-lock.yaml", "ui/pnpm-workspace.yaml", "./"]

RUN --mount=type=cache,target=/root/.local/share/pnpm/store pnpm install
COPY ["ui/", "."]

ARG VERSION
RUN --mount=type=cache,target=/root/.local/share/pnpm/store NODE_ENV='production' VERSION=${VERSION} pnpm run build

####################################################################################################
# back-end-builder
####################################################################################################
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie AS back-end-builder

ARG TARGETOS
ARG TARGETARCH

ARG VERSION_PACKAGE=github.com/akuity/kargo/pkg/x/version

ARG CGO_ENABLED=0

WORKDIR /kargo
COPY ["pkg/x/client/go.mod", "pkg/x/client/"]
COPY ["pkg/x/promotion/stepconfig/go.mod", "pkg/x/promotion/stepconfig/"]
COPY ["go.mod", "go.sum", "./"]
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build go mod download
COPY api/ api/
COPY pkg/ pkg/
COPY cmd/ cmd/
COPY db/ db/
COPY --from=ui-builder /ui/build pkg/server/ui/

ARG VERSION
ARG GIT_COMMIT
ARG GIT_TREE_STATE

# -w drops DWARF. Keep the Go symbol table (no -s): without it govulncheck can't
# tell which functions are linked and reports every vulnerable symbol as called.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -trimpath \
      -ldflags "-w" \
      -o bin/credential-helper \
      ./cmd/credential-helper

RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -trimpath \
      -ldflags "-w" \
      -o bin/helm-wrapper \
      ./cmd/helm-wrapper

RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -trimpath \
      -ldflags "-w -X ${VERSION_PACKAGE}.version=${VERSION} -X ${VERSION_PACKAGE}.buildDate=$(date -u +'%Y-%m-%dT%H:%M:%SZ') -X ${VERSION_PACKAGE}.gitCommit=${GIT_COMMIT} -X ${VERSION_PACKAGE}.gitTreeState=${GIT_TREE_STATE}" \
      -o bin/kargo \
      ./cmd/controlplane \
    && bin/kargo version

WORKDIR /kargo/bin

####################################################################################################
# kargo-yaml-builder
# - builds cmd/kargo-yaml, a static (musl) binary, for the target platform
####################################################################################################
FROM docker.io/library/rust:1.100-alpine AS kargo-yaml-builder

WORKDIR /kargo-yaml
COPY cmd/kargo-yaml/ .
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/kargo-yaml/target \
    cargo build --release --locked \
    && cp target/release/kargo-yaml /usr/local/bin/kargo-yaml

####################################################################################################
# back-end-dev
# - no UI
# - relies on go build that runs on host
# - supports development
# - not used for official image builds
####################################################################################################
# Wolfi, like the published image's base (kargo-base.apko.yaml), so the dev
# image gets the same helm-4 package, which the kustomize-build step's Helm
# plugin runs. Alpine only packages Helm 3.
FROM cgr.dev/chainguard/wolfi-base:latest AS back-end-dev

RUN apk add --no-cache ca-certificates git gpg gpg-agent tini helm-4

COPY bin/credential-helper /usr/local/bin/credential-helper
COPY bin/helm-wrapper /usr/local/bin/helm-wrapper
COPY bin/controlplane/kargo /usr/local/bin/kargo

RUN adduser -D -H -u 1000 kargo
USER 1000:0

ENTRYPOINT ["/sbin/tini", "--"]
CMD ["/usr/local/bin/kargo"]

####################################################################################################
# ui-dev
# - includes UI dev dependencies
# - runs with vite
# - supports development
# - not used for official image builds
####################################################################################################
FROM --platform=$BUILDPLATFORM docker.io/library/node:26.15.0 AS ui-dev

ARG PNPM_VERSION=11.13.0
RUN npm install --global pnpm@${PNPM_VERSION}
WORKDIR /ui
COPY ["ui/package.json", "ui/pnpm-lock.yaml", "ui/pnpm-workspace.yaml", "./"]

RUN --mount=type=cache,target=/root/.local/share/pnpm/store pnpm install

COPY ["ui/", "."]

CMD ["pnpm", "dev"]

####################################################################################################
# final
# - the official image we publish
# - purposefully last so that it is the default target when building
####################################################################################################
FROM ${BASE_IMAGE}:latest-${TARGETARCH} AS final

COPY --from=back-end-builder /kargo/bin/ /usr/local/bin/
COPY --from=kargo-yaml-builder /usr/local/bin/kargo-yaml /usr/local/bin/kargo-yaml

ENTRYPOINT ["/sbin/tini", "--"]
CMD ["/usr/local/bin/kargo"]
