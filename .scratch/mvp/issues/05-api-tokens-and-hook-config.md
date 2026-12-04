# 05: API Token 与 hook 配置

**What to build:** 用户登录后创建命名的 API Token，明文只显示一次；页面同时给出可拷贝的 hook 配置和存放位置说明（用户级或仅当前项目，默认用户级）。列表能看到名称、最近使用时间，能撤销。Token 只能访问 hook 接收接口，用 API Token 调其它接口一律 403。每个用户最多 20 个有效 Token。

**Blocked by:** 03.

**Status:** ready-for-agent

- [ ] 创建返回明文 `hermes_<public_id>_<secret>`；再次查询列表和详情都没有明文；服务端只存散列
- [ ] 用 Token 调 hook 接收接口 200；调请求、决策、设置等接口 403 `forbidden`；用 Access Token 调 hook 接口 401
- [ ] `GET /tokens/hook-config` 返回四组事件（PermissionRequest、Stop、UserPromptSubmit、SessionEnd）的模板与超时值，与 `api.md` 第 4 节一致
- [ ] 撤销后该 Token 的 hook 上报立即 401
- [ ] 名称 1 到 64 个字符；第 21 个有效 Token 创建被拒
- [ ] 记录级加密的加解密类型就位（本票只实现并测试类型本身，落地在 15）
- [ ] hook-config 接口的说明文字含“项目级配置不要放进可提交的文件”
