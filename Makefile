.PHONY: agent-image-check bench build demo dev fe-build test tidy up

tidy:
	cd backend && go mod tidy

test:
	cd backend && go test ./...

# E.g. BENCH_FLAGS='-benchtime 1x'.
BENCH_FLAGS ?=
bench:
	cd backend && go test -run '^$$' -bench . -benchmem $(BENCH_FLAGS) ./internal/...

# vite builds into backend/web/dist and does not empty it (emptyOutDir: false):
# the old hashed bundles would be embedded too.
fe-build:
	find backend/web/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
	cd ui && npm ci && npm run build

# The hub with the UI embedded.
build: fe-build
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/trick77/ship/kit/version.Version=$$(git rev-parse --short HEAD 2>/dev/null || echo dev)" -o ../bin/smaug ./cmd/smaug

# Hub and UI with hot reload on http://localhost:5173, VictoriaLogs in a container.
dev:
	./scripts/dev.sh

# The hub with a month of invented logs on http://127.0.0.1:8143, for the README's screenshots.
demo: build
	./scripts/demo.sh

# The whole stack from this checkout in containers, on http://localhost:8140.
up:
	docker compose -f compose.dev.yaml up --build

# Whether the agent's image can read a journal. Not in the gate: an image build costs minutes on every push. Run it after
# touching the agent's stages in backend/Containerfile.
agent-image-check:
	./scripts/agent-image-check.sh

# ship:begin (owned by ship init)
# The gate: everything CI checks, configured in ship.yaml. ship's branch stable (the newest master its CI passed), as
# the pre-push hook and the workflows run it: its sha asked of GitHub (a proxy lags on @stable). A local ship:
# SHIP_CMD=<go-installed binary>, one name for here and the hook, so make check and the push gate never run different
# ships.
# Exactly refs/heads/stable (ls-remote matches by suffix), a 40-hex sha or nothing runs, as in the workflows.
SHIP_CMD ?= sha=$$(git ls-remote https://github.com/trick77/ship refs/heads/stable | \
		awk '$$2 == "refs/heads/stable" { print $$1 }'); \
	echo "$$sha" | grep -Eqx '[0-9a-f]{40}' || \
		{ echo "cannot resolve ship's stable on GitHub: '$$sha' (git ls-remote, error above)"; exit 1; }; \
	go run github.com/trick77/ship@$$sha

.PHONY: check hooks lint

check:
	$(SHIP_CMD) check

hooks:
	$(SHIP_CMD) hooks

# Quick lint while editing, at the version check runs.
lint:
	$(SHIP_CMD) lint
# ship:end
