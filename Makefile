.PHONY: all build build-cli run test clean docker-build docker-run deps fmt lint

all: build build-cli

build:
	go build -o llmproxy ./cmd

build-cli:
	go build -o llmctl ./cmd/llmctl

run:
	go run ./cmd/main.go --config config.yaml

test:
	go test -v ./...

clean:
	rm -f llmproxy llmctl

docker-build:
	docker build -t llmproxy:latest .

docker-run:
	docker run -d -p 8000:8000 -v $(PWD)/config.yaml:/home/llmproxy/config.yaml llmproxy:latest

deps:
	go mod download

fmt:
	go fmt ./...

lint:
	golangci-lint run
