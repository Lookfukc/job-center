VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: all web build test vet dev clean docker

all: web build

web:
	cd web && npm install && npm run build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/job-center .

test:
	go test ./...

vet:
	go vet ./...

dev:
	go run .

clean:
	rm -rf bin

docker:
	docker build -t job-center:$(VERSION) .
