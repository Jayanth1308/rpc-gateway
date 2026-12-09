# syntax=docker/dockerfile:1
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/rpc-gateway ./cmd/rpc-gateway

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/rpc-gateway /rpc-gateway
COPY examples/config.yaml /etc/rpc-gateway/config.yaml
EXPOSE 8545 9090
USER nonroot:nonroot
ENTRYPOINT ["/rpc-gateway", "-config", "/etc/rpc-gateway/config.yaml"]
