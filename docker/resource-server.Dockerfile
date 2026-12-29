# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.25.9-alpine AS build
RUN apk add --no-cache make
WORKDIR /src
ENV CGO_ENABLED=0 GOCACHE=/gocache
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY pkg pkg
COPY Makefile ./
ARG ZADIG_AGENT_VERSION
ARG BUILD_COMMIT=unknown
RUN --mount=type=cache,target=/gocache \
    test -n "$ZADIG_AGENT_VERSION" && \
    make zadig-agent-linux-amd64 zadig-agent-linux-arm64 \
      zadig-agent-darwin-amd64 zadig-agent-darwin-arm64 zadig-agent-windows-amd64 \
      ZADIG_AGENT_VERSION="$ZADIG_AGENT_VERSION" \
      BUILD_COMMIT="$BUILD_COMMIT" && \
    go run ./cmd/zadig-agent-release \
      --version "$ZADIG_AGENT_VERSION" --dir cmd/zadig-agent/out && \
    cd cmd/zadig-agent/out && \
    for binary in zadig-agent-*-*-v*; do \
      gzip -c "$binary" > ".$binary.gz" || exit 1; \
    done

ARG TARGETOS=linux
ARG TARGETARCH
RUN --mount=type=cache,target=/gocache \
    GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-amd64}" \
      go build -trimpath -ldflags="-s -w" -o /out/resource-server ./cmd/resource-server

FROM scratch
COPY --from=build /out/resource-server /resource-server
COPY --from=build /src/cmd/zadig-agent/out/ /agent-resources/
USER 101:101
EXPOSE 8080
ENTRYPOINT ["/resource-server"]
