.PHONY: amina-normal amina-cut amina-destroyed build test web up down check stop-b start-b reset demo-core attacks scenario scenarios

# The three hospitals. Paths in the second file start from the first's folder.
COMPOSE = podman compose -f demo/hospital-a/compose.yaml -f demo/network/compose.yaml

build:
	go build -o bin/hospital ./cmd/hospital

# Rebuilds the screens into web/dist. Commit the result: the program embeds it.
web:
	cd web && npm ci && npm test && npm run build

test:
	go test -race ./...

up:
	./demo/up.sh

down:
	$(COMPOSE) down

check:
	./demo/network/check.sh lighthouses
	./demo/network/check_firewall.sh
	./demo/network/check_agree.sh

stop-b:
	$(COMPOSE) stop b-nebula b-gateway

# The gateway first: Nebula joins its network.
start-b:
	$(COMPOSE) start b-gateway
	$(COMPOSE) start b-nebula

reset:
	./demo/reset.sh

# Core 1 demo (#10): starts the hospitals, then the whole story, with a report.
# Follow it at http://127.0.0.1:8081/side.html.
demo-core:
	./demo/core1.sh

# The eight attacks of #18, on the running hospitals: each must fail.
# Results in docs/attacks-results.md.
attacks:
	./demo/attacks/run.sh

# Replay a demo failure through the running simulator (#122): make scenario name=hospital-outage
scenario:
	go run ./cmd/scenario -name $(name)

scenarios:
	go run ./cmd/scenario -all

# The three scenarios with Amina (#48). Each resets the demo first.
amina-normal:
	./demo/amina/normal-day.sh

amina-cut:
	./demo/amina/cut-off.sh

amina-destroyed:
	./demo/amina/destroyed.sh
