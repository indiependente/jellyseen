FROM golang:1.27 AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Generated code (sqlc, templ) and the compiled CSS are committed, so the image
# needs no code generators and no Node. The SQLite driver is pure Go.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /jellyseen ./cmd/jellyseen

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /jellyseen /jellyseen
ENV ADDR=:8080 DB_PATH=/data/jellyseen.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/jellyseen"]
