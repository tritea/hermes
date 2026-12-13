// 会话侧的签名判定与自动签名（票 24）：从代理面板快照解析“这台助手是否
// 要求签名、浏览器是否已配对”，页面据此禁用/放行并在发送时静默附 auth。
// 判定纯读本地状态 + 面板快照，不发额外请求。
import type { AgentProxy } from '@/api/schema'
import { getPairedProxy, isSecureCryptoAvailable } from '@/security/pairing'
import { signCommand } from '@/security/signing'
import type { CommandAuth } from '@/security/signing'

// ProxySigningState 是一次“能不能发”的判定结果。
export interface ProxySigningState {
  proxyFP: string
  requireSigned: string
  paired: boolean
  // blocked = 助手要求 all 档签名但本机未配对：发起动作禁用（查看历史、
  // 拒绝、停止不受限）。
  blocked: boolean
  // needsHTTPS = blocked 的根因是当前页面没有 WebCrypto（非 HTTPS）。
  needsHTTPS: boolean
}

// unsignedState 是“不做判定”的缺省（旧服务端/无助手信息时保持原行为）。
export const UNSIGNED_STATE: ProxySigningState = {
  proxyFP: '',
  requireSigned: '',
  paired: false,
  blocked: false,
  needsHTTPS: false,
}

// proxySigningStateOf 解析一台助手的签名要求与本地配对状态。
export async function proxySigningStateOf(proxy: AgentProxy | undefined): Promise<ProxySigningState> {
  if (proxy === undefined) return UNSIGNED_STATE
  const proxyFP = proxy.proxy_fp ?? ''
  const requireSigned = proxy.require_signed ?? ''
  if (proxyFP === '') return UNSIGNED_STATE
  const paired = (await getPairedProxy(proxyFP)) !== undefined
  const blocked = requireSigned === 'all' && !paired
  return {
    proxyFP,
    requireSigned,
    paired,
    blocked,
    needsHTTPS: blocked && !isSecureCryptoAvailable(),
  }
}

// findProxyByTokenName 按会话的 token_name 找助手（会话列表没有 agent_id，
// token 名是两边唯一稳定的对照键）。
export function findProxyByTokenName(proxies: AgentProxy[], tokenName: string | undefined): AgentProxy | undefined {
  if (tokenName === undefined || tokenName === '') return undefined
  return proxies.find((proxy) => (proxy.name ?? '') === tokenName)
}

// commandAuth 在已配对时签一帧指令；未配对返回 undefined（服务器照旧
// 透传——代理会按自己的门禁拒绝）。签名失败返回 undefined 由调用方提示。
// payload 由调用方按帧型构造（message.send 必须带真实 cwd——代理按它自动
// 续开，cwd 对不上会被本机验签拒绝）。
export async function commandAuth(
  state: ProxySigningState,
  action: string,
  payload: unknown,
): Promise<CommandAuth | undefined> {
  if (!state.paired || state.proxyFP === '') return undefined
  try {
    return await signCommand(state.proxyFP, action, payload)
  } catch {
    return undefined
  }
}
