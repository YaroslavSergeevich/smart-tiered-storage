FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cleanup-worker/ cleanup-worker/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /out/cleanup-worker ./cleanup-worker/cmd/worker

FROM debian:bookworm-slim
COPY --from=build /out/cleanup-worker /usr/local/bin/cleanup-worker
USER 65534:65534
ENTRYPOINT ["cleanup-worker"]
