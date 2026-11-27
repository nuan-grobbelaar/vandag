# vandag: web app (npm), terminal client (tui/, Go) and PocketBase hooks.
# `make test` runs everything CI runs, minus the slow full TUI sweeps.

BINARY := vandag-tui
INSTALL_DIR := $(or $(shell cd tui && go env GOBIN),$(shell cd tui && go env GOPATH)/bin)

.PHONY: help install dev build test test-web test-tui test-tui-full test-hooks \
        lint typecheck vet fmt tui tui-install demo deploy-hooks clean

help:
	@echo "make install        npm ci"
	@echo "make dev            web dev server"
	@echo "make build          web production build"
	@echo "make test           web + tui (short) + hook tests"
	@echo "make test-tui-full  tui tests incl. exhaustive layout sweeps"
	@echo "make lint           eslint + gofmt check"
	@echo "make typecheck      tsc --noEmit"
	@echo "make vet            go vet (tui + hook tests)"
	@echo "make fmt            gofmt -w on tui + hook tests"
	@echo "make tui            build ./$(BINARY)"
	@echo "make tui-install    install $(BINARY) to $(INSTALL_DIR)"
	@echo "make demo           run the TUI on built-in sample data"
	@echo "make deploy-hooks HOST=user@host   copy pb_hooks/*.pb.js to PocketBase"
	@echo "make clean          remove build output"

install:
	npm ci

dev:
	npm run dev

build:
	npm run build

test: test-web test-tui test-hooks

test-web:
	npm test

test-tui:
	cd tui && go test -short ./...

test-tui-full:
	cd tui && go test ./...

test-hooks:
	cd pb_hooks/test && go test ./...

lint:
	npm run lint
	@out=$$(cd tui && gofmt -l .; cd ../pb_hooks/test && gofmt -l .); \
	if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

typecheck:
	npm run typecheck

vet:
	cd tui && go vet ./...
	cd pb_hooks/test && go vet ./...

fmt:
	cd tui && gofmt -w .
	cd pb_hooks/test && gofmt -w .

tui:
	cd tui && go build -o ../$(BINARY) ./cmd/vandag-tui

tui-install:
	cd tui && go install ./cmd/vandag-tui
	@echo "installed $(INSTALL_DIR)/$(BINARY)"

demo:
	cd tui && go run ./cmd/vandag-tui --demo

# Copies only the *.pb.js hooks; restart PocketBase afterwards.
deploy-hooks:
	@if [ -z "$(HOST)" ]; then echo "usage: make deploy-hooks HOST=user@host"; exit 2; fi
	scripts/copy-files-to-pi.sh $(HOST)

clean:
	rm -rf dist $(BINARY) tui/$(BINARY) tui/cmd/vandag-tui/$(BINARY)
