# Hermes 生产镜像：多阶段构建。前端构建产物嵌进同一个静态二进制，
# 运行阶段没有 Node、没有 gcc（SQLite 走 glebarez 纯 Go 驱动）。
# 用法见 docker-compose.yml 或 deploy.md。
# 不用 # syntax= 外部前端：那会让 BuildKit 先去 Docker Hub 拉解析器镜像，
# 在直连 docker.io 受限的网络里构建直接卡死（2026-12-14 实测）；全部指令
# 保持在内置前端支持的范围内，构建除基础镜像与依赖外不依赖任何外网。

# ---------- 阶段 1：前端 ----------
FROM node:26-alpine AS frontend
WORKDIR /src/frontend
# npm 源随仓库的 .npmrc 走（国内腾讯镜像，tech-doc 记录过 npm 12 的
# allow-remote 坑：必须 https:// 写法，见 tech-doc 关键发现 3）。
COPY frontend/.npmrc frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
# 产物写到 /src/web/dist（vite.config 里 outDir 指向 ../web/dist）。
RUN npm run build

# ---------- 阶段 2：后端 ----------
FROM golang:1.24-alpine AS backend
WORKDIR /src
# GOTOOLCHAIN=local：依赖版本都钉在 Go 1.24 可用的范围（tech-doc 第 0 节），
# 不允许构建期悄悄下载新工具链改写 go.mod。
# GOPROXY 默认走国内七牛镜像（proxy.golang.org 国内直连不稳定）；
# 不在国内或想用官方源时，构建时覆盖：--build-arg GOPROXY=direct
ARG GOPROXY=https://goproxy.cn,direct
ENV GOTOOLCHAIN=local CGO_ENABLED=0 GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# 前端产物从阶段 1 拷进来（覆盖仓库里的占位 dist）。
COPY --from=frontend /src/web/dist ./web/dist
RUN go build -trimpath -ldflags="-s -w" -o /out/hermes .

# ---------- 阶段 3：运行 ----------
FROM alpine:3.21
# IP 归属地库（票 30）：异地登录地区守卫开箱即用，运行时不做任何下载。
# 文件随仓库提交（etc/ip2region_v4.xdb，约 11MB）：构建不依赖任何外网——
# 最初用 ADD+--checksum 远程下载，但 # syntax= 前端镜像在直连 docker.io
# 受限的网络里拉不下来（2026-12-14 实测 DeadlineExceeded），改为仓库内直达。
# 来源：https://github.com/lionsoul2014/ip2region 提交 90ffc814a235c539d554a55
# fa01593769cbecf1f 的 data/ip2region_v4.xdb。
# SHA-256 见 etc/ip2region_v4.xdb.sha256：
#   a29fb3e8b204dfdf45b9bc082e12845b5eaac18cd467849d2888baa9fde383c8
# 升级：下载新版 → sha256sum 得新值 → 覆盖 etc/ 下两个文件 → 重新构建。
COPY etc/ip2region_v4.xdb /app/ip2region_v4.xdb
# 确保非 root 运行用户（hermes）可读；地区库本身不是机密，0644 即可。
RUN chmod 0644 /app/ip2region_v4.xdb && \
    apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 hermes
COPY --from=backend /out/hermes /usr/local/bin/hermes
# 数据目录：SQLite 文件默认落在 /data（配置里 database.dsn 指到这里），
# 挂卷持久化。属主给非 root 运行用户。
RUN mkdir -p /data && chown hermes /data
USER hermes
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8080
# 健康探针：容器内自检，不经过反代。
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
# 配置三种方式（启动校验缺必填项会退出并指明缺哪项，system-design 第 5 节）：
#   1. 裸 docker run：-e HERMES_SERVER_PUBLIC_URL=... -e HERMES_AUTH_JWT_SECRET=... 等（默认 CMD 即可）；
#   2. compose / k8s：同上，全部走环境变量（见 docker-compose.yml / hermes.yaml）；
#   3. 配置文件：挂 /data/config.yaml 后把 CMD 改为 ["serve","--config","/data/config.yaml"]。
# 默认 CMD 不带 --config：环境变量是容器部署的通用习惯，不强迫用户先了解配置文件格式。
ENTRYPOINT ["/usr/local/bin/hermes"]
CMD ["serve"]
