FROM scratch AS patch
ADD --checksum=sha256:908295e77a65219a62114c3c79690a3c99712274d1317c3ba47ffa2f8ea52ca5 https://security.ubuntu.com/ubuntu/pool/main/b/brotli/libbrotli1_1.0.9-2ubuntu0.1_amd64.deb /libbrotli1.deb

FROM koderover.tencentcloudcr.com/koderover-public/mongo:4.4.29@sha256:285fce259bde4b80966406a9b64cc303147b6d96810eacb3fa35cb9f403b3c62
RUN --mount=from=patch,target=/patch dpkg -i /patch/libbrotli1.deb && apt-get check
