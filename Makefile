BIN := pvdoctor
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test vet fixtures demo install clean release

build:
	go build -ldflags '$(LDFLAGS)' -o bin/$(BIN) ./cmd/$(BIN)

test: fixtures
	go test ./...

vet:
	go vet ./...

fixtures:
	./hack/gen-fixtures.sh testdata/basic

demo: build fixtures
	./bin/$(BIN) scan --from testdata/basic

install:
	go install -ldflags '$(LDFLAGS)' ./cmd/$(BIN)

clean:
	rm -rf bin

# Cross-compile the release matrix. No cgo, no dependencies: one static binary
# per platform.
release:
	@mkdir -p dist
	@for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
		os=$${p%/*}; arch=$${p#*/}; ext=''; [ $$os = windows ] && ext='.exe'; \
		echo "-> $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' \
			-o dist/$(BIN)-$$os-$$arch$$ext ./cmd/$(BIN) || exit 1; \
	done
