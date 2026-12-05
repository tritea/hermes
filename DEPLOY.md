# Hermes 部署速查（k3s）

> 详细原理与踩坑说明见 `docs/plan/deploy.md`；本文只列动作。镜像多阶段构建：运行层是纯 Go 静态二进制 + alpine，无 Node、无 CGO。

## 1. 构建并推送镜像

```bash
docker build -t tritea/hermes:latest .
docker push tritea/hermes:latest
```

## 2. 准备配置（全部在一个文件里）

复制样例 `etc/config.production.yaml.example` 改名 `config.yaml`，按实际改域名、SMTP、密钥（`jwt_secret` 用 `head -c 32 /dev/urandom | base64` 生成；`master_keys.k1` 同样），然后：

```bash
kubectl create configmap hermes-config --from-file=config.yaml=<你的 config.yaml>
```

**可选加固**：把密钥从文件里挪进 Secret（密钥不进 ConfigMap）。hermes.yaml 里有现成的注释段，取消 `env:` 注入的注释、创建 Secret，环境变量会覆盖文件里的同名键：

```bash
kubectl create secret generic hermes-secret \
  --from-literal=jwt-secret="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=master-key-k1="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=active-key="k1" \
  --from-literal=smtp-password="..."
```

轮换加密主密钥：文件（或 Secret）里加 `k2`、`active_key` 改为 `k2`，重启后跑一次
`kubectl exec deploy/hermes-deploy -c hermes -- hermes reencrypt --config /config/config.yaml`（只重写 keyID ≠ 激活密钥的行，可重复执行）。

## 3. 首次上线

```bash
kubectl apply -f hermes.yaml
```

- initContainer 会先执行 `hermes migrate`，迁移完成前 Pod 不进入 Ready。
- 数据落在节点 `/home/atomic/k8s-data/hermes`（hostPath，与 drone-log-analyzer 同一习惯）。
- 域名按需改 `hermes.podcode.net` 与 cert-manager issuer。
- **数据目录权限（必做一次）**：容器以非 root 用户（uid 10001）运行，先在节点上授权数据目录：
  `mkdir -p /home/atomic/k8s-data/hermes && chown 10001:10001 /home/atomic/k8s-data/hermes`
  否则启动报 `mkdir data: permission denied`。

## 4. 创建首个管理员（登录靠它，必做）

Pod Ready 之后执行（程序会自动找到 /config/config.yaml，无需额外参数）。

**Windows 终端用管道方式**（交互式输入在 PowerShell/CMD 下会挂住）：

```powershell
echo "你的口令" | kubectl exec -i deploy/hermes-deploy -c hermes -- hermes admin user add --email you@example.com --role admin --password-stdin
```

**Linux/macOS 交互方式**（口令不回显，输完回车）：

```bash
kubectl exec -it deploy/hermes-deploy -c hermes -- \
  hermes admin user add --email you@example.com --role admin --password-stdin
```

成功输出 `已创建用户 …（角色 admin，状态 active）`。**首个管理员存在之前网页注册一律关闭**（防陌生人抢注），所以登录用的就是这个命令行建的账号；之后在网页里改口令。命令行创建的用户直接是"已验证 + 已启用"，不需要验证码。

## 5. 升级

1. 备份 `/home/atomic/k8s-data/hermes/hermes.db`。
2. 推新镜像 → `kubectl apply -f hermes.yaml`（initContainer 先迁移）。
3. `kubectl rollout status deploy/hermes-deploy`，`/readyz` 200 再接流量。
4. 重启会把挂起中的请求标为 `abandoned`（对端回空回应），挑无挂起的窗口。

## 6. 必查项（deploy.md 第 1 节）

- Traefik 的 `transport.respondingTimeouts.readTimeout` 必须 ≥ `hooks.wait_seconds` + 30s（默认 ≥330s；设 0 表示不限亦可），否则挂起中的确认被代理掐断。
- 域名前不要放 CDN（限流按地址计、审计 IP、挂起长连接都会受影响）。
- `/swagger/*` 默认关闭，公开部署保持关闭。

> 部署后建议先在浏览器确认登录页正常，再注销本地测试服务。

首个管理员存在之前网页注册一律关闭（防抢注），创建后即开放。
