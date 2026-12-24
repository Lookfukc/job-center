VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: all web build test vet dev clean docker sdk-test sdk-e2e sdk-vet \
	java-package java-test java-e2e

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

# Java Starter 是 Maven 工程（sdk/java/pom.xml）。BOOT_VERSION 换一个 Spring Boot 版本，
# 例如 make java-test BOOT_VERSION=3.5.8；不写就用 pom 里的默认版本。
MAVEN = mvn -B -f sdk/java/pom.xml
BOOT_FLAG = $(if $(BOOT_VERSION),-Dspring-boot.version=$(BOOT_VERSION),)

java-package:
	$(MAVEN) -DskipTests package

java-test:
	$(MAVEN) verify $(BOOT_FLAG)

# e2e 会先把中心编译出来起一个，再用一个真的 Spring Boot 应用连上去跑一轮（连同单元测试一起）。
java-e2e: build
	$(MAVEN) -Pe2e verify $(BOOT_FLAG)

dev:
	go run .

clean:
	rm -rf bin sdk/java/target

docker:
	docker build -t job-center:$(VERSION) .
