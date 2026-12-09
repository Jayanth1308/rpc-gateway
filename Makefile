.PHONY: test lint build run docker

test:
	go test -race ./...

lint:
	test -z "$$(gofmt -l .)" && go vet ./...

build:
	CGO_ENABLED=0 go build -trimpath -o rpc-gateway ./cmd/rpc-gateway

run: build
	./rpc-gateway -config examples/config.yaml

docker:
	docker build -t rpc-gateway:dev .
