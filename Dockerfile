# ---- base: dev tools & dependencies only (rebuilt only when tools or go.mod change) ----
FROM registry.suse.com/bci/golang:1.26 AS base

ARG TARGETARCH
ARG MK_HOST_ARCH
ENV ARCH=${TARGETARCH:-${MK_HOST_ARCH:-amd64}}
ENV GOTOOLCHAIN=auto
ENV GO111MODULE=on
ARG CONTAINER_WORKDIR=/go/src/github.com/harvester/pcidevices
ENV HOME=/go/src/github.com/harvester/pcidevices

WORKDIR /go/src/github.com/harvester/pcidevices

RUN go install golang.org/x/tools/cmd/goimports@v0.43.0
RUN go install github.com/incu6us/goimports-reviser/v3@v3.10.0
RUN curl -sSfL "https://github.com/mikefarah/yq/releases/download/v4.52.5/yq_linux_${ARCH}" -o /usr/bin/yq && \
    chmod +x /usr/bin/yq
RUN curl -sSfL "https://github.com/golangci/golangci-lint/releases/download/v2.12.2/golangci-lint-2.12.2-linux-${ARCH}.tar.gz" | \
    tar -zxvf - --strip-components=1 -C /usr/local/bin golangci-lint-2.12.2-linux-${ARCH}/golangci-lint

COPY go.mod go.sum ./
RUN go mod download


# ---- build ----
FROM base AS build
ARG MK_REPO_ID

COPY . .

RUN --mount=type=cache,target=/go/src/github.com/harvester/pcidevices/.cache/go-build,id=pcidevices-go-build-${MK_REPO_ID} \
    ./scripts/build

FROM scratch AS build-output
COPY --from=build /go/src/github.com/harvester/pcidevices/bin/ /bin/


# ---- validate ----
FROM base AS validate
ARG MK_REPO_ID

COPY . .

RUN --mount=type=cache,target=/go/src/github.com/harvester/pcidevices/.cache/go-build,id=pcidevices-go-build-${MK_REPO_ID} \
    ./scripts/validate


# ---- test ----
FROM base AS test

## Note: The following heavy preparations (hardware repository, pciutils, umockdev,
## and kubebuilder envtest) are installed before copying source code so that routine
## code edits during local development do not invalidate package and envtest caches.
RUN zypper addrepo  https://download.opensuse.org/repositories/hardware/16.0/hardware.repo && \
    zypper -n --gpg-auto-import-keys refresh && \
    zypper -n install bash git gcc docker vim less file curl wget ca-certificates pciutils umockdev awk jq docker-buildx && \
    zypper -n clean -a

## create stub libumockdev-preload.so.0 to prevent ld.so warning when umockdev-run executes
RUN gcc -shared -o /usr/lib64/libumockdev-preload.so.0 -x c /dev/null

RUN curl -sSfL -o /tmp/envtest.sha https://raw.githubusercontent.com/kubernetes-sigs/controller-tools/5d9089dd33ea98f4683d6ef25a0b1363faeb8494/envtest-releases.yaml
RUN export K8S_VERSION=v1.34.0 && \
    export OS=$(go env GOOS) && \
    export ARCH=$(go env GOARCH) && \
    export ENVTEST=envtest-${K8S_VERSION}-${OS}-${ARCH}.tar.gz && \
    echo $ENVTEST > /tmp/envtest && \
    export EXPECTED_HASH=$(yq -e '.releases[env(K8S_VERSION)][env(ENVTEST)].hash' /tmp/envtest.sha) && \
    curl -sSLo envtest-bins.tar.gz "https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-${K8S_VERSION}/envtest-${K8S_VERSION}-${OS}-${ARCH}.tar.gz" && \
    export HASH=$(shasum -a 512 envtest-bins.tar.gz | awk '{print $1}') && \
    if [ "$HASH" != "$EXPECTED_HASH" ]; then \
        echo "Hash verification failed!"; \
        exit 1; \
    fi && \
    mkdir /usr/local/kubebuilder && \
    tar -C /usr/local/kubebuilder --strip-components=1 -zvxf envtest-bins.tar.gz

ENV KUBEBUILDER_ASSETS="/usr/local/kubebuilder/envtest"

COPY . .


# ---- generate ----
FROM base AS generate
ARG MK_REPO_ID

COPY . .

RUN --mount=type=cache,target=/go/src/github.com/harvester/pcidevices/.cache/go-build,id=pcidevices-go-build-${MK_REPO_ID} \
    ./scripts/generate

FROM scratch AS generate-template-output
COPY --from=generate /go/src/github.com/harvester/pcidevices/charts/templates/ /templates/

FROM scratch AS generate-bin-data
COPY --from=generate /go/src/github.com/harvester/pcidevices/pkg/util/gousb/usbid/ /usbid/

FROM scratch AS generated-types
COPY --from=generate /go/src/github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1/ /v1beta1/
