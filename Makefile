.PHONY: build test up down check stop-b start-b

# The three hospitals. Paths in the second file start from the first's folder.
COMPOSE = podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml

build:
	go build -o bin/hospital ./cmd/hospital

test:
	go test -race ./...

up:
	./demo/network/setup.sh
	$(COMPOSE) up -d
	./demo/network/check.sh

down:
	$(COMPOSE) down

check:
	./demo/network/check.sh lighthouses

stop-b:
	$(COMPOSE) stop b-nebula b-gateway

# The gateway first: Nebula joins its network.
start-b:
	$(COMPOSE) start b-gateway
	$(COMPOSE) start b-nebula
