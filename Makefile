.PHONY: build test check

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/porv ./cmd/porv
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/checkout-demo ./cmd/checkout-demo
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/evaluate ./cmd/evaluate

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...
