VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: all web build test vet dev clean docker sdk-test sdk-e2e sdk-vet

all: web build

web:
	cd web && npm install && npm run build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/job-center .

test:
	go test ./...

vet:
	go vet ./...

# Go SDK 是独立的模块（sdk/go/go.mod），要进那个目录跑。e2e 会先把中心编译出来再起一个。
sdk-test:
	cd sdk/go && go test ./...

sdk-e2e:
	cd sdk/go && go test -tags e2e -count=1 ./...

sdk-vet:
	cd sdk/go && go vet -tags e2e ./...

dev:
	go run .

clean:
	rm -rf bin

docker:
	docker build -t job-center:$(VERSION) .
