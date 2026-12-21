FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY backend/ backend/
COPY internal/ internal/
COPY database/ database/
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./backend/cmd/server

FROM debian:bookworm-slim
COPY --from=build /out/server /usr/local/bin/server
USER 65534:65534
ENTRYPOINT ["server"]
