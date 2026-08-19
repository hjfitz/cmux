BIN     := bin/cmux
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GOBIN   := $(shell pwd)/bin

.PHONY: build run test vet lint tidy tools clean install install-extension install-units

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN) ./cmd/cmux

run: build
	./$(BIN) $(ARGS)

test:
	go test ./...

test-dbus:
	dbus-run-session -- go test -tags dbus ./internal/bridge/...

vet:
	go vet ./...

lint:
	$(GOBIN)/golangci-lint run ./...

tidy:
	go mod tidy

tools:
	GOBIN=$(GOBIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest

clean:
	rm -rf bin

install: build
	install -D $(BIN) $(HOME)/.local/bin/cmux

install-extension:
	ln -sfn $(PWD)/gnome-extension/cmux@hjfitz.github.io $(HOME)/.local/share/gnome-shell/extensions/cmux@hjfitz.github.io
	gnome-extensions enable cmux@hjfitz.github.io

install-units:
	install -D -m 0644 packaging/systemd/cmux-gnome-bridge.service $(HOME)/.config/systemd/user/cmux-gnome-bridge.service
	systemctl --user daemon-reload
	systemctl --user enable --now cmux-gnome-bridge
