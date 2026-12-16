// 会话侧的签名判定与自动签名（票 24）：从代理面板快照解析“这台助手是否
// 要求签名、浏览器是否已配对”，页面据此禁用/放行并在发送时静默附 auth。
// 判定纯读本地状态 + 面板快照，不发额外请求。
import type { AgentProxy } from '@/api/schema'
import { getLatestPairedProxy, getPairedProxy, isSecureCryptoAvailable } from '@/security/pairing'
import type { PairingRecord } from '@/security/pairing'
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
  const requireSigned = proxy.require_signed ?? ''
  // 快照指纹是唯一权威：非空时不回查、不合并不覆盖（服务端有信息就听服务端
  // 的）。为空的空档（票 37，spec 决策 45）：服务端重启后内存快照表清空、
  // 代理按退避重连，几秒内轮询拿到 proxy_fp=''——按 agent_id 回查本机最新
  // 配对记录兜底；记录是配对成功那一刻落下的（指纹对过配对串、代理证明验
  // 过），过期记录只会被代理侧验签拒绝，没有绕过面。取不到才回未判定态。
  let proxyFP = proxy.proxy_fp ?? ''
  if (proxyFP === '') {
    let fallback: PairingRecord | undefined
    try {
      fallback = proxy.agent_id === '' ? undefined : await getLatestPairedProxy(proxy.agent_id)
    } catch {
      // 本地读失败（IndexedDB 打不开等）按“查无记录”处理（票 37 评审）：
      // 这条空档路径的既有语义就是“没有本地凭据 → 未判定态”——不伪造
      // 配对（paired=false，commandAuth 不附签名），代理侧验签仍是权威
      // 门，最坏结果是那条消息被代理拒绝、下一次轮询自愈；不值得为一次
      // 瞬时读故障把整个发送区锁死。非空指纹路径（getPairedProxy）维持
      // 原样，不在这次改动里兜。
      return UNSIGNED_STATE
    }
    if (fallback === undefined) return UNSIGNED_STATE
    proxyFP = fallback.proxy_fp
  }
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
