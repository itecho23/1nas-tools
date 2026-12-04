GO ?= go
GOFMT ?= gofmt
BINARY ?= bin/1nas-tools
VERSION ?= 0.1.0-dev
IMAGE ?= app-panel:dev
COMPOSE ?= docker compose -f deploy/test/compose.yaml
COVERAGE ?= coverage.out
PNPM ?= pnpm
WEB_DIR ?= web

.PHONY: all build release test test-race vet fmt fmt-check coverage run tidy docker-build \
	web-install web-build web-embed \
	compose-up compose-test compose-config compose-smoke compose-integration compose-down clean ci

all: build test

# 本机开发用：只编译当前架构，复用已有 web/dist（先运行 make web-build）。
build:
	./build.sh --arch $$(go env GOARCH) --skip-web

# 与 Release 相同的构建：可通过 BUILD_FLAGS 传入 build.sh 参数。
release:
	./build.sh $(BUILD_FLAGS)

test:
	$(GO) test ./... -count=1

test-race:
	$(GO) test -race ./... -count=1

vet:
	$(GO) vet ./...

fmt:
	$(GOFMT) -w ./cmd ./internal

fmt-check:
	@files="$$($(GOFMT) -l ./cmd ./internal)"; \
	if [ -n "$$files" ]; then \
		echo "以下 Go 文件需要 gofmt："; echo "$$files"; exit 1; \
	fi

coverage:
	$(GO) test ./... -count=1 -covermode=atomic -coverprofile=$(COVERAGE)
	$(GO) tool cover -func=$(COVERAGE) | tail -n 1

run:
	PANEL_DATA_DIR=./data $(GO) run ./cmd/panel

tidy:
	$(GO) mod tidy

docker-build:
	docker build -t $(IMAGE) .

# Build the production web frontend (web/dist). Embedding it into the Go binary
# is handled separately separately (make web-embed).
web-install:
	cd $(WEB_DIR) && $(PNPM) install --frozen-lockfile

web-build: web-install
	cd $(WEB_DIR) && $(PNPM) build

# Copy the built frontend into the embedded asset directory. The glob does not
# match dot files, so dist/.gitkeep is preserved. Run make web-build first.
web-embed:
	@test -f $(WEB_DIR)/dist/index.html || { echo "缺少 $(WEB_DIR)/dist/index.html，请先运行 make web-build"; exit 1; }
	rm -rf internal/webassets/dist/*
	cp -R $(WEB_DIR)/dist/. internal/webassets/dist/

compose-config:
	$(COMPOSE) config --quiet

compose-up:
	$(COMPOSE) up -d dind panel-test

compose-test: compose-config
	$(COMPOSE) run --rm test-runner

compose-smoke: compose-config
	$(COMPOSE) up -d --build --wait dind panel-test
	$(COMPOSE) exec -T panel-test wget -qO- http://127.0.0.1:9080/healthz
	@echo
	$(COMPOSE) exec -T panel-test wget -qO- http://127.0.0.1:9080/readyz
	@echo
	$(COMPOSE) exec -T panel-test wget -qO- http://127.0.0.1:9080/api/v1/setup/status
	@echo

compose-integration: compose-config
	$(COMPOSE) up -d --build --wait dind panel-test
	@set -e; trap '$(COMPOSE) down -v' EXIT; $(COMPOSE) run --rm test-runner

compose-down:
	$(COMPOSE) down -v

clean:
	rm -rf bin $(COVERAGE)

ci: fmt-check vet test-race build compose-config
