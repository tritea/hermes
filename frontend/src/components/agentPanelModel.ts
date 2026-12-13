// 代理面板的纯逻辑（remote-agent 票 05，spec 3.11 / ADR-0014）：在线代
// 理过滤、目录下拉选项、默认选择与分叉续开判定。组件只渲染与调用这里
// 的结果，不掺判定分支；输入数组全程不被改动（不可变约定）。
import type { AgentProxy, ResumableSession } from '@/api/schema'
import type { Translate } from '@/components/chatWorkspaceModel'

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

// resumableShortKey 可续开行的短标识（票 16，spec 决策 24）：会话 ID 是
// Claude 的 UUID，取去连字符后的前 8 位 hex（与分组列表行的短标识同族——
// 短到能对上，又不把整段 UUID 摆到用户眼前）。缺 ID 空串。
export function resumableShortKey(sessionId: string): string {
  return sessionId.replaceAll('-', '').slice(0, 8)
}

// unreadableRatio 判定文本不可读的替换符/控制字符占比阈值：编码损坏的
// 摘要（mojibake）的共同特征是 U+FFFD 替换符或控制字符扎堆（实测 60%
// 起），而正常文本里两者应近乎为零；取 10% 既能稳稳拦住乱码，又不误伤
// 长文本里偶发的单个坏字符。
const unreadableRatio = 0.1

// isReadableText 文本可读性判定（票 17，spec 决策 26）：空串不可读；按
// code point 统计 U+FFFD 替换符与控制字符（C0、DEL、C1）的占比，达到
// unreadableRatio 即不可读——摘要不可读就当缺失，交给兜底标题，乱码不上
// 标题。输入字符串按约定不被改动。
export function isReadableText(text: string): boolean {
  let total = 0
  let bad = 0
  for (const ch of text) {
    total += 1
    const code = ch.codePointAt(0) ?? 0
    if (code === 0xfffd || code < 0x20 || (code >= 0x7f && code < 0xa0)) bad += 1
  }
  return total > 0 && bad / total < unreadableRatio
}

// resumableTitle 可续开行的标题（票 16，spec 决策 24；兜底票 17，spec 决
// 策 26）：首条消息摘要（summary）是人话，上标题；summary 缺省或不可读
// （乱码）回退 display_name（claude 索引里的摘要，同样是人话，同样过可读
// 性判定）；都拿不出人话时给“未命名会话 · 短标识”——缺失与乱码一视同仁，
// 整段 UUID 与乱码字节都不再作为标题出现。t 由调用方传入（双语由 i18n 层
// 负责，与 chatWorkspaceModel.relativeLabel 同一分工）。
export function resumableTitle(item: ResumableSession, t: Translate): string {
  if (item.summary !== undefined && item.summary !== '' && isReadableText(item.summary)) return item.summary
  if (item.display_name !== undefined && item.display_name !== '' && isReadableText(item.display_name)) {
    return item.display_name
  }
  return t('agentPanel.untitledSession', { key: resumableShortKey(item.session_id) })
}
