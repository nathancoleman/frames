# frame-agent builds. `make` builds both binaries; `make test` runs the checks.
VERSION ?= $(shell git -C .. describe --always --dirty 2>/dev/null || echo dev)
BUILD ?= $(shell git -C .. rev-list --count HEAD 2>/dev/null || echo 0)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.build=$(BUILD)

.PHONY: all arm dev test vet clean

all: arm dev

# Static armv7 binary for the frames (RK3126, Allwinner A33).
arm:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '$(LDFLAGS)' -o build/frame-agent-linux-armv7 ./cmd/frame-agent

# Development binary for this machine; run with --dev.
dev:
	go build -ldflags '-X main.version=$(VERSION)' -o build/frame-agent-dev ./cmd/frame-agent

test: vet
	go test ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build ./...

vet:
	go vet ./...
	GOOS=linux GOARCH=arm GOARM=7 go vet ./...

clean:
	rm -rf build
