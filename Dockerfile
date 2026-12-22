# syntax=docker/dockerfile:1
#
# One Dockerfile, one image per --target:
#
#   docker buildx build --target server  -t oas-server .
#   docker buildx build --target runner  -t oas-runner .
#   docker buildx build --target fakeoak -t oas-fakeoak .
#   docker buildx build --target fakeoak-exec -t oas-fakeoak-exec .
#   docker buildx build --target fakeforge -t oas-fakeforge .

ARG GO_VERSION=1.27

# Go always runs on the build host and cross-compiles. CGO is off (pure-Go SQLite), so a
# multi-arch build needs neither QEMU nor a cross C toolchain.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH

# A stage per binary, so changing one command does not rebuild the other target.
FROM build AS build-server
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/oas-server ./cmd/oas-server

FROM build AS build-fakeoak
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags "-s -w" -o /out/oas-fakeoak ./cmd/oas-fakeoak

FROM build AS build-fakeforge
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags "-s -w" -o /out/oas-fakeforge ./cmd/oas-fakeforge

FROM build AS build-runner
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/oas-runner ./cmd/oas-runner

# The build stage runs on the build platform; the Go toolchain inside the runner image must
# match the target platform, so it comes from its own stage.
FROM golang:${GO_VERSION} AS gotoolchain

# The job container. It must start as root: oas-runner creates /work for the runner user
# (10001) and /sandbox for the sandbox user (10002), then drops to 10001 keeping only
# CAP_SETUID, CAP_SETGID and CAP_KILL, and runs the agent's `run` commands as a sandbox uid of
# its own per job (20000 to 59999, SandboxUIDFor in internal/runner/harden.go; 10002 is only the
# fixed fallback when no job id is known). `docker run --rm -e OAS_JOB_TOKEN=selfcheck-secret oas-runner oas-runner -selfcheck`
# verifies that, together with the run tool's hard limits and disk guard.
#
# The toolchains cover the common cases of the `run` tool (C/C++, Go, Python, Node). A
# repository that needs more uses its own image built FROM this one, set per repository in
# the runner_image_overrides setting; it must keep oas-runner, git and the two users.
# There is no ENTRYPOINT: Oakestra starts the service with its SLA cmd, ["oas-runner"].
FROM debian:trixie-slim AS runner
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates git ripgrep curl make build-essential pkg-config \
      python3 python3-pip python3-venv nodejs npm \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd -g 10001 oas && useradd -u 10001 -g 10001 -M -d /work -s /usr/sbin/nologin oas \
 && groupadd -g 10002 sandbox && useradd -u 10002 -g 10002 -M -d /sandbox/home -s /bin/bash sandbox \
 && find / -xdev -type f \( -perm -4000 -o -perm -2000 \) -exec chmod a-s {} +
COPY --from=gotoolchain /usr/local/go /usr/local/go
COPY --from=build-runner /out/oas-runner /usr/local/bin/oas-runner
ENV PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    GOTOOLCHAIN=local GIT_TERMINAL_PROMPT=0
WORKDIR /
CMD ["oas-runner"]


# Alpine rather than distroless so a compose healthcheck has wget. /data is created owned by
# the runtime user: a fresh named volume copies that ownership, so SQLite can write without root.
FROM alpine:3.25 AS server
RUN adduser -D -H -u 10001 oas \
 && mkdir /data && chown oas:oas /data
COPY --from=build-server /out/oas-server /usr/local/bin/oas-server
USER oas
ENV OAS_DATA_DIR=/data
VOLUME /data
# 8080 is the public listener runner containers reach, 8081 the admin API that only the UI
# container should reach.
EXPOSE 8080 8081
ENTRYPOINT ["oas-server"]


FROM gcr.io/distroless/static-debian12:nonroot AS fakeoak
COPY --from=build-fakeoak /out/oas-fakeoak /usr/local/bin/oas-fakeoak
EXPOSE 10000
ENTRYPOINT ["oas-fakeoak"]


# The fake Oakestra for the compose demo: in exec mode it starts each job's cmd (oas-runner) as a
# subprocess, so it needs everything the runner image has (git, oas-runner). It runs as the
# unprivileged oas user on purpose: as root, oas-runner would try to drop privileges inside the
# fake's scratch directories, which the dropped user cannot enter. Unprivileged, the runner
# reports that separation is off and works read-only, as cmd/oas-fakeoak/doc.go describes.
FROM runner AS fakeoak-exec
COPY --from=build-fakeoak /out/oas-fakeoak /usr/local/bin/oas-fakeoak
USER oas
ENV OAS_FAKEOAK_EXEC=true
EXPOSE 10000
ENTRYPOINT ["oas-fakeoak"]


# The fake GitHub and model server for the compose demo and deploy/smoke.sh. It needs git: it
# commits to its repositories and serves them through git http-backend, which Alpine ships in
# git-daemon. Its state lives in memory and a scratch directory under /tmp, so a restart starts
# over with new keys.
FROM alpine:3.25 AS fakeforge
RUN apk add --no-cache git git-daemon \
 && adduser -D -H -u 10001 oas
COPY --from=build-fakeforge /out/oas-fakeforge /usr/local/bin/oas-fakeforge
USER oas
EXPOSE 10040
ENTRYPOINT ["oas-fakeforge"]
