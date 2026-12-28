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

# 发布 Java Starter 到 Maven Central。先把 sdk/java/pom.xml 里的版本号和 scm 地址改成新的，
# 打 sdk/java/vX.Y.Z 标签并推送，再跑这个（版本号在 Central 上用过就不能再用）。
# settings.xml 里要有 id 为 central 的凭据；签名用本机的 GPG 密钥，口令缓存过期时会弹窗要口令。
# gpg 不在 PATH 上时指定路径：make java-release GPG="C:/Program Files/Git/usr/bin/gpg.exe"
java-release:
	$(MAVEN) clean deploy -Prelease $(if $(GPG),-Dgpg.executable=$(GPG),)

dev:
	go run .

clean:
	rm -rf bin sdk/java/target

# 镜像：页面的构建在 Dockerfile 里完成，本机只需要 Docker。
# 国内网络加下载源参数：--build-arg GOPROXY=https://goproxy.cn,direct --build-arg NPM_CONFIG_REGISTRY=https://registry.npmmirror.com
VCS_REF ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg VCS_REF=$(VCS_REF) -t job-center:$(VERSION) .

# 用仓库根目录的 docker-compose.yml 起一套：拉的是发布出来的镜像。执行器接入令牌写在那个文件里，启动前要改（见 README 的「部署」）。
up:
	docker compose up -d

down:
	docker compose down

# 本地测试当前源码：用 deploy/local-test 里的文件从源码构建镜像再启动（见 deploy/local-test/README.md）。
local-up:
	docker compose -f deploy/local-test/docker-compose.yml up -d --build

local-down:
	docker compose -f deploy/local-test/docker-compose.yml down
