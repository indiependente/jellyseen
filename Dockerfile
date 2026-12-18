# The build stage runs on the builder's own platform and cross-compiles for
# the target, so a multi-arch build needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27 AS builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Generated code (sqlc, templ) and the compiled CSS are committed, so the image
# needs no code generators and no Node. The SQLite driver is pure Go.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /jellyseen ./cmd/jellyseen

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /jellyseen /jellyseen
ENV ADDR=:8080 DB_PATH=/data/jellyseen.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/jellyseen"]
