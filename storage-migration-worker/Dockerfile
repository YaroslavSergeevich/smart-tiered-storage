FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY storage-migration-worker/ storage-migration-worker/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /out/storage-migration-worker ./storage-migration-worker/cmd/worker

FROM debian:bookworm-slim
COPY --from=build /out/storage-migration-worker /usr/local/bin/storage-migration-worker
USER 65534:65534
ENTRYPOINT ["storage-migration-worker"]
