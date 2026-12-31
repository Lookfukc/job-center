VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: all web build test vet dev clean docker up down local-up local-down sdk-test sdk-e2e sdk-vet \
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

# Go SDK 为独立模块（sdk/go/go.mod），须进入该目录运行。e2e 先编译中心并启动一个实例。
sdk-test:
	cd sdk/go && go test ./...

sdk-e2e:
	cd sdk/go && go test -tags e2e -count=1 ./...

sdk-vet:
	cd sdk/go && go vet -tags e2e ./...

# Java Starter 为 Maven 工程（sdk/java/pom.xml）。通过 BOOT_VERSION 指定其他 Spring Boot 版本，
# 例如 make java-test BOOT_VERSION=3.5.8；未指定时使用 pom 中的默认版本。
MAVEN = mvn -B -f sdk/java/pom.xml
BOOT_FLAG = $(if $(BOOT_VERSION),-Dspring-boot.version=$(BOOT_VERSION),)

java-package:
	$(MAVEN) -DskipTests package

java-test:
	$(MAVEN) verify $(BOOT_FLAG)

# e2e 先编译并启动中心，再由一个实际的 Spring Boot 应用连接并运行一轮（连同单元测试一起）。
java-e2e: build
	$(MAVEN) -Pe2e verify $(BOOT_FLAG)

# 发布 Java Starter 到 Maven Central。先修改 sdk/java/pom.xml 中的版本号和 scm 地址，
# 创建 sdk/java/vX.Y.Z 标签并推送，再执行该目标（版本号在 Central 上使用后不可重复使用）。
# settings.xml 中须有 id 为 central 的凭据；签名使用本机 GPG 密钥，口令缓存过期时会弹窗要求输入口令。
# gpg 不在 PATH 中时指定路径：make java-release GPG="C:/Program Files/Git/usr/bin/gpg.exe"
java-release:
	$(MAVEN) clean deploy -Prelease $(if $(GPG),-Dgpg.executable=$(GPG),)

dev:
	go run .

clean:
	rm -rf bin sdk/java/target

# 镜像：控制台的构建在 Dockerfile 中完成，本机仅需 Docker。
# 国内网络加下载源参数：--build-arg GOPROXY=https://goproxy.cn,direct --build-arg NPM_CONFIG_REGISTRY=https://registry.npmmirror.com
VCS_REF ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg VCS_REF=$(VCS_REF) -t job-center:$(VERSION) .

# 使用仓库根目录的 docker-compose.yml 启动一套：拉取已发布的镜像。执行器令牌写在该文件中，启动前须修改（见 README 的「部署」）。
up:
	docker compose up -d

down:
	docker compose down

# 本地测试当前源码：使用 deploy/local-test 中的文件从源码构建镜像并启动（见 deploy/local-test/README.md）。
local-up:
	docker compose -f deploy/local-test/docker-compose.yml up -d --build

local-down:
	docker compose -f deploy/local-test/docker-compose.yml down
