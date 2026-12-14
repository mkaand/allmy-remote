FROM node:24.22.3-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/tsconfig.json ./
COPY web/src ./src
COPY web/build ./build
RUN npm run typecheck && npm run build

FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web /src/internal/core/static/app.js ./internal/core/static/app.js
COPY --from=web /src/internal/core/static/terminal.css ./internal/core/static/terminal.css
ARG RELEASE_VERSION=development
ARG RELEASE_REVISION=unknown
ARG RELEASE_SEQUENCE=0
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w -X github.com/mkaand/allmy-remote/internal/core.releaseVersion=${RELEASE_VERSION} -X github.com/mkaand/allmy-remote/internal/core.releaseRevision=${RELEASE_REVISION} -X github.com/mkaand/allmy-remote/internal/core.releaseSequence=${RELEASE_SEQUENCE}" -o /out/allmy-remote ./cmd/server

# The volume root may be created with Docker's default permissions.
# Seed a private child directory: COPY preserves child metadata, not the
# destination directory's metadata.
RUN mkdir -m 0755 /out/data && mkdir -m 0700 /out/data/state && \
    touch /out/data/state/.volume-init && chmod 0600 /out/data/state/.volume-init

FROM scratch
ARG RELEASE_VERSION=development
ARG RELEASE_REVISION=unknown
ARG RELEASE_SEQUENCE=0
LABEL org.opencontainers.image.source="https://github.com/mkaand/allmy-remote" \
      org.opencontainers.image.version="${RELEASE_VERSION}" \
      org.opencontainers.image.revision="${RELEASE_REVISION}" \
      io.allmy.remote.release.sequence="${RELEASE_SEQUENCE}" \
      io.allmy.remote.schema="6"
COPY --from=build /out/allmy-remote /allmy-remote
COPY --from=build --chown=65532:65532 /out/data/ /data/
USER 65532:65532
ENV ALLMY_LISTEN=0.0.0.0:8080 ALLMY_ALLOW_NON_LOOPBACK=true ALLMY_DATA_DIR=/data/state
EXPOSE 8080
ENTRYPOINT ["/allmy-remote"]
