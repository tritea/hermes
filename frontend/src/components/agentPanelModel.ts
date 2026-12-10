// 代理面板的纯逻辑（remote-agent 票 05，spec 3.11 / ADR-0014）：在线代
// 理过滤、目录下拉选项、默认选择与分叉续开判定。组件只渲染与调用这里
// 的结果，不掺判定分支；输入数组全程不被改动（不可变约定）。
import type { AgentProxy, ResumableSession } from '@/api/schema'

// onlineAgents 过滤出在线代理：新建远程会话只能发给在线代理（契约），
// 缺 online 键（旧服务端缺省）一律按离线处理。
export function onlineAgents(proxies: readonly AgentProxy[]): AgentProxy[] {
  return proxies.filter((proxy) => proxy.online === true)
}

// folderOptions 目录下拉选项：代理白名单目录的去重副本（whitelist
// announce 理论上不重，这里对脏数据防御），顺序保持首次出现；代理不存在
// 或缺 folders 键时空列表。
export function folderOptions(proxy: AgentProxy | undefined): string[] {
  return [...new Set(proxy?.folders ?? [])]
}

// pickDefaultAgent 默认选中的代理：第一个在线代理；没有在线代理时空串
// （新建表单禁用，可续开列表不拉）。
export function pickDefaultAgent(proxies: readonly AgentProxy[]): string {
  return onlineAgents(proxies)[0]?.agent_id ?? ''
}

// pickFolder 目录保留：切换代理（或刷新后白名单变化）时，当前目录仍在
// 新白名单里就保留（同仓库多机常共享目录），否则落第一个目录；没有目录
// 空串。
export function pickFolder(proxy: AgentProxy | undefined, current: string): string {
  const options = folderOptions(proxy)
  return options.includes(current) ? current : (options[0] ?? '')
}

// isForkResume 分叉续开判定（ADR-0014）：本地终端交互会话（interactive=
// true）一律 --fork-session 分叉——原地续开就是两个进程写同一 transcript；
// 代理托管的会话原地 --resume。interactive 缺键按代理会话处理。
export function isForkResume(item: Pick<ResumableSession, 'interactive'>): boolean {
  return item.interactive === true
}

// resumeTargetId 跳转目标兜底：服务端回 claude_session_id（分叉后是新
// ID）；异常情况下空串时回退调用方给的 ID，不让用户跳进无效路由。
export function resumeTargetId(createdSessionId: string, fallback: string): string {
  return createdSessionId !== '' ? createdSessionId : fallback
}

// proxyDisplayName 代理行与下拉选项的展示名：name 缺键或空串（旧服务端
// 缺省）回退 agent_id——public_id 本身就够认。
export function proxyDisplayName(proxy: AgentProxy): string {
  return proxy.name !== undefined && proxy.name !== '' ? proxy.name : proxy.agent_id
}
