BINARY  := go-di-compile
VERSION ?= $(shell git describe --tags --always --dirty=-modified 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.Version=$(VERSION)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
export CGO_ENABLED=0

.PHONY: build build-release test check vet fmt fmt-check clean ci cross release-artifacts

build:
	go build -o bin/$(BINARY) ./cmd/$(BINARY)

build-release:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

cross:
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "building $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY)-$$os-$$arch ./cmd/$(BINARY) || exit 1; \
	done

release-artifacts: cross
	rm -rf dist && mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		stage=dist/$(BINARY)_$(VERSION)_$${os}_$${arch}; \
		mkdir -p $$stage && cp bin/$(BINARY)-$$os-$$arch $$stage/$(BINARY) && cp LICENSE README.md $$stage/; \
		tar -C dist -czf $$stage.tar.gz $$(basename $$stage) && rm -rf $$stage; \
	done
	cd dist && sha256sum *.tar.gz > SHA256SUMS

test:
	go test ./...

check:
	go build ./...

vet:
	go vet ./...

fmt:
	gofmt -w ./cmd ./internal

fmt-check:
	@test -z "$$(gofmt -l ./cmd ./internal)" || (gofmt -l ./cmd ./internal; exit 1)

clean:
	rm -rf bin dist

ci: fmt-check vet test
