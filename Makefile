.PHONY: all fmt vet test cover build run validate server clean

GO ?= go
DATA ?= data
OUT ?= out
DATE ?= 2026-12-07
AUDIT_RATE ?= 0.5
AUDIT_SEED ?= 20261207
FORCE_AUDIT ?= T-20261207-008,T-20261207-009
ADDR ?= :8080

all: fmt vet test build

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./... -count=1

cover:
	$(GO) test ./... -count=1 -coverprofile=/tmp/tollclear.cover.out
	$(GO) tool cover -func=/tmp/tollclear.cover.out | tail -20

build:
	$(GO) build -o bin/clearctl ./cmd/clearctl
	$(GO) build -o bin/clearserver ./cmd/clearserver

validate:
	$(GO) run ./cmd/clearctl validate --data $(DATA)

# 演示批处理：固定清算日与抽查种子，并强制抽查两辆有回填结论的绿通车，
# 可在输出中看到合格放行与伪报追缴两条完整链路。
run:
	$(GO) run ./cmd/clearctl run \
		--data $(DATA) --out $(OUT) --date $(DATE) --mode hybrid \
		--audit-rate $(AUDIT_RATE) --audit-seed $(AUDIT_SEED) \
		--force-audit $(FORCE_AUDIT)

# 启动 HTTP 清分服务（默认载入 data/ 下的 14 笔演示车次）。
server:
	$(GO) run ./cmd/clearserver --data $(DATA) --addr $(ADDR) \
		--audit-rate $(AUDIT_RATE) --audit-seed $(AUDIT_SEED)

clean:
	rm -rf bin $(OUT)
