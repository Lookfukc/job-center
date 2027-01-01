# ---------- 第一段：构建控制台 ----------
# --platform=$BUILDPLATFORM：该阶段始终在构建机平台上运行。产物为与平台无关的静态文件，
# 一次构建多个平台（docker buildx --platform …）时无需依赖模拟，速度更快。
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
# 国内网络可更换为镜像源：--build-arg NPM_CONFIG_REGISTRY=https://registry.npmmirror.com
ARG NPM_CONFIG_REGISTRY=https://registry.npmjs.org/
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# 构建脚本将控制台产物写入 /src/internal/console/dist，供下一阶段使用
RUN npm run build

# ---------- 第二段：编译静态二进制 ----------
# SQLite 驱动为纯 Go 实现，无需 CGO，运行镜像中无需额外依赖。
# 该阶段同样固定在构建机平台上运行，目标平台由下方的 TARGETOS / TARGETARCH 决定（交叉编译）。
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
# 证书：通过 TLS 连接 MySQL、PostgreSQL 时用于验证服务端
RUN apk add --no-cache ca-certificates
# 国内网络可更换为镜像源：--build-arg GOPROXY=https://goproxy.cn,direct
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY} GOFLAGS=-mod=readonly CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/console/dist ./internal/console/dist
# 目标平台由 docker build / buildx 自动提供；不使用 buildx 直接构建时为构建机平台，两个值留空效果相同。
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.7.1
ARG VCS_REF=unknown
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" -o /out/job-center . \
    && mkdir /out/data /out/tmp

# ---------- 第三段：运行镜像，仅包含 job-center ----------
# 不含 shell 和包管理器：除 job-center 本身外，不包含任何可执行程序。
FROM scratch
# 镜像信息，docker inspect 与镜像仓库均会显示
ARG VERSION=0.7.1
ARG VCS_REF=unknown
LABEL org.opencontainers.image.title="job-center" \
      org.opencontainers.image.description="定时任务调度中心：按时间表向执行器下发任务，记录每次执行的结果和日志" \
      org.opencontainers.image.source="https://github.com/Lookfukc/job-center" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${VCS_REF}"
COPY --from=build /out/job-center /job-center
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# 预先创建数据目录并归属运行用户；挂载卷时沿用该属主
COPY --from=build --chown=1000:1000 /out/data /data
# 查询量大时 SQLite 会向临时目录写入文件。镜像中不含 /tmp，在此为运行用户创建
COPY --from=build --chown=1000:1000 /out/tmp /tmp
USER 1000:1000
# 指定 SQLite 临时文件目录
ENV SQLITE_TMPDIR=/tmp
VOLUME /data

# 控制台、管理接口、执行器接口共用 8080 端口。更换端口须修改宿主机上的端口映射。
EXPOSE 8080
# 配置通过环境变量提供（JOB_CENTER_ADMIN_USER、JOB_CENTER_ADMIN_PASSWORD、JOB_CENTER_EXECUTOR_TOKEN 等），
# 或从宿主机将配置文件挂载到 /etc/job-center/config.yaml：不带参数启动时自动读取。两者同时提供时环境变量优先。
# 未配置数据库时使用 SQLite，库文件为相对于工作目录的 data/job-center.db。该镜像未设置 WORKDIR，工作目录为根目录，
# 因此库文件位于卷内的 /data/job-center.db。如需增加 WORKDIR，须同时设置 ENV JOB_CENTER_DATABASE=sqlite:///data/job-center.db，
# 否则库文件会被移到卷外。镜像中不包含配置：密码、令牌不得写入镜像。
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/job-center", "healthcheck"]
ENTRYPOINT ["/job-center"]
