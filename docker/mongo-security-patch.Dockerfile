FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm AS gosu
WORKDIR /src
# Rebuild gosu 1.17 without changing its user-switching logic.
ADD --checksum=sha256:09b5a49c2e00ef33b1ab57e1ad7a7f3a03bd3cf54b30ac24640bd544a7bde790 https://codeload.github.com/tianon/gosu/tar.gz/0d1847490b448a17eb347e5e357f2c0478df87ad /gosu.tar.gz
ARG TARGETARCH
RUN tar -xzf /gosu.tar.gz --strip-components=1 && \
    CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /gosu .

FROM scratch AS patch-amd64
ADD --checksum=sha256:908295e77a65219a62114c3c79690a3c99712274d1317c3ba47ffa2f8ea52ca5 https://security.ubuntu.com/ubuntu/pool/main/b/brotli/libbrotli1_1.0.9-2ubuntu0.1_amd64.deb /libbrotli1.deb

FROM scratch AS patch-arm64
ADD --checksum=sha256:0075f476b18224d11d4643ffc353905343b74768995b4ad311b3e2bec5cf0455 https://ports.ubuntu.com/ubuntu-ports/pool/main/b/brotli/libbrotli1_1.0.9-2ubuntu0.1_arm64.deb /libbrotli1.deb

FROM patch-${TARGETARCH} AS patch

FROM koderover.tencentcloudcr.com/koderover-public/mongo:4.4.29@sha256:285fce259bde4b80966406a9b64cc303147b6d96810eacb3fa35cb9f403b3c62
RUN --mount=from=patch,target=/patch dpkg -i /patch/libbrotli1.deb && apt-get check
COPY --from=gosu /gosu /usr/local/bin/gosu
