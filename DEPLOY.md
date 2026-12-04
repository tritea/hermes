# Hermes 部署速查（k3s）

> 详细原理与踩坑说明见 `docs/plan/deploy.md`；本文只列动作。镜像多阶段构建：运行层是纯 Go 静态二进制 + alpine，无 Node、无 CGO。

## 1. 构建并推送镜像

```bash
docker build -t tritea/hermes:latest .
docker push tritea/hermes:latest
```

## 2. 准备配置与密钥（deploy.md 第 2 节的清单）

**配置**：非敏感项放 ConfigMap 挂载的 config.yaml（样例见 `etc/config.production.yaml.example`，复制改名后按实际改域名、SMTP 主机、网段）：

```bash
kubectl create configmap hermes-config --from-file=config.yaml=<你的 config.yaml>
```

**密钥**：走 Secret 环境变量注入，覆盖文件里的同名键——密钥不进 ConfigMap、不进镜像：

```bash
kubectl create secret generic hermes-secret \
  --from-literal=jwt-secret="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=master-key-k1="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=active-key="k1" \
  --from-literal=smtp-password="..."
```

轮换加密主密钥：Secret 里加 `master-key-k2`，`active-key` 改为 `k2`，重启后跑一次
`kubectl exec deploy/hermes-deploy -c hermes -- hermes reencrypt --config /config/config.yaml`（只重写 keyID ≠ 激活密钥的行，可重复执行）。

## 3. 首次上线

```bash
kubectl apply -f hermes.yaml
```

- initContainer 会先执行 `hermes migrate`，迁移完成前 Pod 不进入 Ready。
- 数据落在节点 `/home/atomic/k8s-data/hermes`（hostPath，与 drone-log-analyzer 同一习惯）。
- 域名按需改 `hermes.podcode.net` 与 cert-manager issuer。

## 4. 升级

1. 备份 `/home/atomic/k8s-data/hermes/hermes.db`。
2. 推新镜像 → `kubectl apply -f hermes.yaml`（initContainer 先迁移）。
3. `kubectl rollout status deploy/hermes-deploy`，`/readyz` 200 再接流量。
4. 重启会把挂起中的请求标为 `abandoned`（对端回空回应），挑无挂起的窗口。

## 5. 必查项（deploy.md 第 1 节）

- Traefik 的 `transport.respondingTimeouts.readTimeout` 必须 ≥ `hooks.wait_seconds` + 30s（默认 ≥330s；设 0 表示不限亦可），否则挂起中的确认被代理掐断。
- 域名前不要放 CDN（限流按地址计、审计 IP、挂起长连接都会受影响）。
- `/swagger/*` 默认关闭，公开部署保持关闭。

## 6. 首个管理员

```bash
kubectl exec -it deploy/hermes-deploy -c hermes -- \
  hermes admin user add --email you@example.com --role admin --password-stdin
```

首个管理员存在之前网页注册一律关闭（防抢注），创建后即开放。
