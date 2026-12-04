# Hook 用的 Token 只能上报，不能做决策

放进 Claude Code 配置里的 API Token，所在的 settings.json 可能被 Claude 自己读到。我们规定这种 Token 只能上报事件，并取回对它自己那次调用的回应；做决策、下指令必须用登录后拿到的 Access Token。否则 Claude 可以拿这个 Token 调 API 同意自己的危险请求，权限确认就形同虚设。

## 后果

- 以后的安卓等客户端不另发长期 Token，用登录换 Access Token 调同一套 API。
- 如果将来增加可以决策的长期 Token，页面上必须提示它不能放进 hook 配置。
