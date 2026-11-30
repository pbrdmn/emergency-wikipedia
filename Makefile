BINARY ?= wiki
VERSION ?= $(shell cat VERSION 2>/dev/null || echo 0.0.0-dev)
PREFIX ?= $(HOME)/.local
LDFLAGS := -s -w -X github.com/pbrdmn/emergency-wikipedia/internal/version.Version=$(VERSION)

.PHONY: build test vet fmt clean install verify-version bump-patch bump-minor bump-major

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/wiki

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

install: build
	mkdir -p $(DESTDIR)$(PREFIX)/bin
	install -m 0755 $(BINARY) $(DESTDIR)$(PREFIX)/bin/$(BINARY)

verify-version: build
	@test "$$(./$(BINARY) --version)" = "$(BINARY) $(VERSION)" || \
		(echo "version mismatch: expected '$(BINARY) $(VERSION)', got '$$(./$(BINARY) --version)'" >&2; exit 1)
	@echo "version ok: $(VERSION)"

bump-patch bump-minor bump-major:
	@./scripts/bump-version.sh $(@:bump-%=%)

clean:
	rm -f $(BINARY)
