ARG BASE_IMAGE
FROM ${BASE_IMAGE}
RUN apk add --no-cache "libxslt>=1.1.43-r4" "brotli-libs>=1.2.1-r0"
