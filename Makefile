.PHONY: build test web up down check stop-b start-b backup restore reset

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
	./demo/network/setup.sh
	$(COMPOSE) up -d --force-recreate # so changed Nebula rules are loaded
	./demo/network/check.sh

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

backup:
	@echo "Backing up hospital databases..."
	@mkdir -p backups
	@echo "Stopping hospitals to freeze databases..."
	$(COMPOSE) down
	@echo "Copying database files from volumes..."
	@podman run --rm -v hospital-a-admission:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a.tar.gz -C /source .
	@podman run --rm -v hospital-a-maternity:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a-maternity.tar.gz -C /source .
	@podman run --rm -v hospital-a-laboratory:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a-laboratory.tar.gz -C /source .
	@podman run --rm -v hospital-a-pharmacy:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a-pharmacy.tar.gz -C /source .
	@podman run --rm -v hospital-a-radiology:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a-radiology.tar.gz -C /source .
	@podman run --rm -v hospital-a-surgery:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-a-surgery.tar.gz -C /source .
	@podman run --rm -v hospital-b-gateway:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-b-gateway.tar.gz -C /source .
	@podman run --rm -v hospital-c-gateway:/source -v "$(shell pwd)/backups:/dest" alpine tar czf /dest/hospital-c-gateway.tar.gz -C /source .
	@echo "Backups saved to backups/ directory."
	@echo "To restore: make restore"

restore:
	@echo "Restoring hospital databases from backup..."
	@if [ -z "$(wildcard backups/hospital-a.tar.gz)" ]; then \
		echo "ERROR: No backup found. Run 'make backup' first."; \
		exit 1; \
	fi
	@echo "Restoring database files to volumes..."
	@podman run --rm -v hospital-a-admission:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a.tar.gz -C /target"
	@podman run --rm -v hospital-a-maternity:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a-maternity.tar.gz -C /target"
	@podman run --rm -v hospital-a-laboratory:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a-laboratory.tar.gz -C /target"
	@podman run --rm -v hospital-a-pharmacy:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a-pharmacy.tar.gz -C /target"
	@podman run --rm -v hospital-a-radiology:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a-radiology.tar.gz -C /target"
	@podman run --rm -v hospital-a-surgery:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-a-surgery.tar.gz -C /target"
	@podman run --rm -v hospital-b-gateway:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-b-gateway.tar.gz -C /target"
	@podman run --rm -v hospital-c-gateway:/target -v "$(shell pwd)/backups:/source" alpine sh -c "rm -f /target/db.sqlite3 && tar xzf /source/hospital-c-gateway.tar.gz -C /target"
	@echo "Databases restored. Starting hospitals..."
	$(COMPOSE) up -d --force-recreate
	@./demo/network/check.sh
	@echo "Backup/restore complete. Hospitals running with restored data."

reset:
	@echo "Resetting hospitals to invented data..."
	$(COMPOSE) down
	@rm -rf generated
	@rm -rf backups
	@./demo/network/setup.sh
	$(COMPOSE) up -d --force-recreate
	@./demo/network/check.sh
	@echo "Hospitals reset with fresh invented data."

.DELETE_ON_ERROR:
