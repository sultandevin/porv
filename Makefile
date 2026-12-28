.PHONY: build fmt test check

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/porv ./cmd/porv
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/checkout-demo ./cmd/checkout-demo
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/evaluate ./cmd/evaluate

fmt:
	go run github.com/segmentio/golines@v0.13.0 --max-len=120 --base-formatter=gofmt -w .
	go run mvdan.cc/gofumpt@v0.12.0 -w .
	uvx ruff@0.17.4 format experiments

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...
