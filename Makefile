.PHONY: build test

build:
	go build -o bin/hospital ./cmd/hospital

test:
	go test -race ./...
