BINARY ?= wiki
VERSION ?= 0.1.0

.PHONY: build test vet fmt clean

build:
	go build -trimpath -ldflags "-s -w -X github.com/pbrdmn/emergency-wikipedia/internal/cli.Version=$(VERSION)" -o $(BINARY) ./cmd/wiki

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

clean:
	rm -f $(BINARY)
