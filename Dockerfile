# ---------- 第一段：构建控制台页面 ----------
# --platform=$BUILDPLATFORM：这一段始终在构建机的平台上跑。产物是不分平台的静态文件，
# 一次构建多个平台（docker buildx --platform …）时不用靠模拟，快得多。
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
# 国内网络可以换成镜像源：--build-arg NPM_CONFIG_REGISTRY=https://registry.npmmirror.com
ARG NPM_CONFIG_REGISTRY=https://registry.npmjs.org/
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# 构建脚本把页面写到 /src/internal/console/dist，下一段取用
RUN npm run build

# ---------- 第二段：编译出一个静态二进制 ----------
# SQLite 驱动是纯 Go 实现，不需要 CGO，运行镜像里可以什么都不带。
# 这一段也固定在构建机的平台上跑，要编哪个平台由下面的 TARGETOS / TARGETARCH 决定（交叉编译）。
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
# 证书：用 TLS 连 MySQL、PostgreSQL 时要用来验证服务端
RUN apk add --no-cache ca-certificates
# 国内网络可以换成镜像源：--build-arg GOPROXY=https://goproxy.cn,direct
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY} GOFLAGS=-mod=readonly CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/console/dist ./internal/console/dist
# 目标平台由 docker build / buildx 自动给出；不用 buildx 直接构建时是本机的平台，两个值留空也一样。
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.4.0
ARG VCS_REF=unknown
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" -o /out/job-center . \
    && mkdir /out/data /out/tmp

# ---------- 第三段：运行镜像，里面只有 job-center ----------
# 没有 shell、没有包管理器：除了 job-center 自己，没有任何能被执行的东西。
FROM scratch
# 镜像信息，docker inspect 和镜像仓库都会显示
ARG VERSION=0.4.0
ARG VCS_REF=unknown
LABEL org.opencontainers.image.title="job-center" \
      org.opencontainers.image.description="定时任务调度中心：按时间表把任务派给执行器，记下每次执行的结果和日志" \
      org.opencontainers.image.source="https://github.com/Lookfukc/job-center" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${VCS_REF}"
COPY --from=build /out/job-center /job-center
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# 数据目录预先建好并交给运行账号；挂载卷进来时沿用这个属主
COPY --from=build --chown=1000:1000 /out/data /data
# 查询量大时 SQLite 会往临时目录写文件。镜像里没有 /tmp，这里建一个给运行账号
COPY --from=build --chown=1000:1000 /out/tmp /tmp
USER 1000:1000
# 告诉 SQLite 临时文件放这儿
ENV SQLITE_TMPDIR=/tmp
VOLUME /data

# 控制台页面、管理接口、执行器接入接口都在 8080 这一个端口上。要换端口改宿主机上的端口映射。
EXPOSE 8080
# 配置用环境变量给（JOB_CENTER_ADMIN_USER、JOB_CENTER_ADMIN_PASSWORD、JOB_CENTER_EXECUTOR_TOKEN 这些），
# 或者从宿主机把配置文件挂到 /etc/job-center/config.yaml：不带参数启动时会找到它。两样都给时环境变量优先。
# 不写数据库时用 SQLite，库文件是相对于工作目录的 data/job-center.db。这个镜像没有设 WORKDIR，工作目录是根目录，
# 所以它正好落在卷里的 /data/job-center.db。要加 WORKDIR 的话，同时给 ENV JOB_CENTER_DATABASE=sqlite:///data/job-center.db，
# 不然库文件会被挪到卷外面。镜像里不带配置：密码、令牌不能打进镜像。
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/job-center", "healthcheck"]
ENTRYPOINT ["/job-center"]
