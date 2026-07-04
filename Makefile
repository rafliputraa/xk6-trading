# ============================================================================
#  xk6-trading  ·  Makefile
# ----------------------------------------------------------------------------
#  Common developer workflow:
#     make proto        # generate *.pb.go from the .proto contracts
#     make build-k6     # compile a custom k6 binary with the trading extension
#     make mock         # build the standalone mock gRPC trading backend
#     make up           # docker-compose up the full observability stack
#     make smoke|load|stress|spike|soak   # run a scenario against the stack
# ============================================================================

SHELL          := /bin/bash
MODULE         := github.com/rafliputraa/xk6-trading
K6_VERSION     := v0.51.0
K6_BIN         := ./k6
MOCK_BIN       := ./mockserver/mockserver

# Target endpoint for the order service (overridable: `make load ORDER_ADDR=host:9090`)
ORDER_ADDR     ?= localhost:9090
MARKET_ADDR    ?= localhost:9091
INFLUX_URL     ?= http://localhost:8086
INFLUX_ORG     ?= trading
INFLUX_BUCKET  ?= k6
INFLUX_TOKEN   ?= supersecrettoken-change-me
# xk6 writes k6 metrics to InfluxDB via the xk6-output-influxdb extension.
K6_OUT         ?= xk6-influxdb

PROTO_DIR      := proto
PROTO_OUT      := proto/generated
SCRIPTS_DIR    := scripts
REPORT_DIR     := reports

.DEFAULT_GOAL  := help

# ----------------------------------------------------------------------------
.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

# ----------------------------------------------------------------------------
.PHONY: tools
tools: ## Install build tooling (xk6, protoc-gen-go, protoc-gen-go-grpc)
	go install go.k6.io/xk6/cmd/xk6@latest
	go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

# ----------------------------------------------------------------------------
.PHONY: proto
proto: ## Generate Go code from Protocol Buffers definitions
	@mkdir -p $(PROTO_OUT)
	protoc \
		--proto_path=$(PROTO_DIR) \
		--go_out=$(PROTO_OUT) --go_opt=paths=source_relative \
		--go-grpc_out=$(PROTO_OUT) --go-grpc_opt=paths=source_relative \
		$(PROTO_DIR)/order_types.proto $(PROTO_DIR)/order_service.proto
	@echo "✓ protobuf generated into $(PROTO_OUT)"

# ----------------------------------------------------------------------------
.PHONY: build-k6
build-k6: proto ## Build a custom k6 binary embedding the trading extension
	xk6 build $(K6_VERSION) \
		--with $(MODULE)=. \
		--with github.com/grafana/xk6-output-influxdb@latest \
		--output $(K6_BIN)
	@echo "✓ custom k6 built at $(K6_BIN)"

# ----------------------------------------------------------------------------
.PHONY: mock
mock: proto ## Build the standalone mock gRPC trading backend
	cd mockserver && go build -o mockserver .
	@echo "✓ mock server built at $(MOCK_BIN)"

.PHONY: run-mock
run-mock: mock ## Run the mock backend locally (order :9090, market :9091)
	$(MOCK_BIN) --order-addr :9090 --market-addr :9091

# ----------------------------------------------------------------------------
.PHONY: vet fmt test bench
vet: ## go vet the extension + mock
	go vet ./...
fmt: ## gofmt everything
	gofmt -s -w $$(git ls-files '*.go')
test: ## Unit tests
	go test ./... -count=1
bench: ## Run benchmarks (regression detection)
	go test -run=^$$ -bench=. -benchmem ./...

# ----------------------------------------------------------------------------
# Scenario runners. Each sets K6_SCENARIO which scripts/main.js reads to
# activate exactly one scenario block from options.scenarios.
# ----------------------------------------------------------------------------
define run_scenario
	@mkdir -p $(REPORT_DIR)
	K6_SCENARIO=$(1) \
	ORDER_ADDR=$(ORDER_ADDR) MARKET_ADDR=$(MARKET_ADDR) \
	REPORT_DIR=$(REPORT_DIR) \
	K6_INFLUXDB_ORGANIZATION=$(INFLUX_ORG) \
	K6_INFLUXDB_BUCKET=$(INFLUX_BUCKET) \
	K6_INFLUXDB_TOKEN=$(INFLUX_TOKEN) \
	K6_INFLUXDB_PUSH_INTERVAL=1s \
	$(K6_BIN) run \
		--out $(K6_OUT)=$(INFLUX_URL) \
		--tag test_scenario=$(1) \
		$(SCRIPTS_DIR)/main.js
endef

.PHONY: smoke load stress spike soak
smoke:  ## Run the smoke scenario (5 VUs, 30s)
	$(call run_scenario,smoke)
load:   ## Run the load scenario (0->100 VUs, ~17m)
	$(call run_scenario,load)
stress: ## Run the stress scenario (0->500 VUs, breaking point)
	$(call run_scenario,stress)
spike:  ## Run the spike scenario (50->300->50 VUs)
	$(call run_scenario,spike)
soak:   ## Run the soak scenario (75 VUs, 120m)
	$(call run_scenario,soak)

# ----------------------------------------------------------------------------
.PHONY: up down logs
up: ## Start the full stack (mock API + InfluxDB + Grafana)
	docker compose up -d --build
	@echo "Grafana → http://localhost:3000  (admin/admin)"
	@echo "InfluxDB → http://localhost:8086"
down: ## Stop the stack and remove volumes
	docker compose down -v
logs: ## Tail stack logs
	docker compose logs -f

.PHONY: clean
clean: ## Remove build artefacts
	rm -f $(K6_BIN) $(MOCK_BIN)
	rm -rf $(PROTO_OUT)/*.pb.go $(REPORT_DIR)/*
