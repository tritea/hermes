// 签名（票 24，security-design §5 B 层）：方向 1 的指令与批准用已配对设备
// 的不可导出私钥签名；方向 2 用配对时保存的代理公钥验证 permission.request
// 的挑战。签名串与代理侧 agent/signing.go 逐字节一致（100% 互通契约）。
import { canonicalJSON, sha256Hex, base64ToBytes, bytesToBase64, bytesToHex } from '@/security/canonical'
import { getPairedProxy, getPairingKeyPair } from '@/security/pairing'
import type { PairingRecord } from '@/security/pairing'

// CommandAuth 是发给服务器的指令签名信封（形状与 Go 的 CommandAuth 一致）。
export interface CommandAuth {
  device_id: string
  ts: number
  nonce: string
  sig: string
}

// ApprovalProof 是 allow 决策的批准证明（形状与 Go 的 ApprovalProof 一致）。
export interface ApprovalProof {
  device_id: string
  nonce: string
  expires_at: number
  sig: string
}

// AgentChallenge 是代理随 permission.request 发来的挑战（票 24 方向 2）。
export interface AgentChallenge {
  proxy_fp: string
  risk: string
  risk_reasons?: string[]
  tool_use_id: string
  nonce: string
  expires_at: number
  proxy_sig: string
}

// 签名串前缀与动作（与 Go 常量同表，只增不改）。
export const SIGN_PREFIX_COMMAND = 'hermes-cmd-v1'
export const SIGN_PREFIX_APPROVE = 'hermes-approve-v1'
export const SIGN_PREFIX_PERMREQ = 'hermes-permreq-v1'
export const SIGN_ACTION_START = 'session.start'
export const SIGN_ACTION_RESUME = 'session.resume'
export const SIGN_ACTION_SEND = 'message.send'
// 票 58：切换模型（服务器→代理的 session.set_model）——载荷由
// security/commandPayload.ts 的 setModelPayload 构造。
export const SIGN_ACTION_SET_MODEL = 'session.set_model'
// 票 67（ADR-0018）：插话（服务器→代理的 instruction.interject）——载荷由
// security/commandPayload.ts 的 interjectPayload 构造。
export const SIGN_ACTION_INTERJECT = 'instruction.interject'

// randomNonceHex 生成 128-bit 随机 nonce 的小写 hex。
function randomNonceHex(): string {
  const raw = new Uint8Array(16)
  crypto.getRandomValues(raw)
  return bytesToHex(raw)
}

// inputHash 计算 sha256(canonical_json(tool_input)) 的小写 hex。
export function inputHash(toolInput: unknown): Promise<string> {
  return sha256Hex(canonicalJSON(toolInput))
}

// signMessage 用不可导出私钥签一段文本，返回 P1363 裸 r||s 的标准 base64
// （WebCrypto 原生格式，与 Go 的 64 字节大端 r||s 一致）。
async function signMessage(privateKey: CryptoKey, msg: string): Promise<string> {
  const sig = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, privateKey, new TextEncoder().encode(msg))
  return bytesToBase64(new Uint8Array(sig))
}

// commandSigningString 构造指令签名串（与 Go commandSigningString 同格式）。
export function commandSigningString(
  proxyFP: string,
  action: string,
  payloadHash: string,
  ts: number,
  nonce: string,
): string {
  return `${SIGN_PREFIX_COMMAND}\n${proxyFP}\n${action}\n${payloadHash}\n${ts}\n${nonce}`
}

// signCommand 对一帧指令签名（零额外点击：调用方检测到已配对就直接调）。
// payload 必须与服务器将下发的帧载荷完全一致（session.start 的
// {cwd,text}、session.resume 的 {cwd,fork,session_id}、message.send 的
// {cwd,session_row_id,text}——message.send 也绑 cwd：代理按服务器给的
// Cwd 自动续开，不绑 cwd 时可被指到另一个目录而不破坏签名）。
export async function signCommand(proxyFP: string, action: string, payload: unknown): Promise<CommandAuth> {
  const record = await getPairedProxy(proxyFP)
  const pair = await getPairingKeyPair(proxyFP)
  if (record === undefined || pair === undefined) throw new Error('not_paired')
  const ts = Math.floor(Date.now() / 1000)
  const nonce = randomNonceHex()
  const payloadHash = await sha256Hex(canonicalJSON(payload))
  const msg = commandSigningString(record.proxy_fp, action, payloadHash, ts, nonce)
  const sig = await signMessage(pair.privateKey, msg)
  return { device_id: record.device_id, ts, nonce, sig }
}

// signApproval 对一次 allow 决策签名（非ce/expires 必须来自代理挑战）。
export async function signApproval(
  proxyFP: string,
  challenge: AgentChallenge,
  toolName: string,
  toolInput: unknown,
): Promise<ApprovalProof> {
  const record = await getPairedProxy(proxyFP)
  const pair = await getPairingKeyPair(proxyFP)
  if (record === undefined || pair === undefined) throw new Error('not_paired')
  const hash = await inputHash(toolInput)
  const msg =
    `${SIGN_PREFIX_APPROVE}\n${record.proxy_fp}\n${challenge.tool_use_id}\n${toolName}\n` +
    `${hash}\n${challenge.nonce}\n${challenge.expires_at}`
  const sig = await signMessage(pair.privateKey, msg)
  return { device_id: record.device_id, nonce: challenge.nonce, expires_at: challenge.expires_at, sig }
}

// verifyPermissionRequest 用本地保存的代理公钥验证 permission.request 的
// challenge（方向 2，防伪造审批卡）。未配对/格式不对/签名不匹配一律 false
// ——调用方据此标红并禁用批准按钮。
export async function verifyPermissionRequest(
  proxyFP: string,
  challenge: AgentChallenge,
  sessionRowID: string,
  toolName: string,
  toolInput: unknown,
): Promise<boolean> {
  const record = await getPairedProxy(proxyFP)
  if (record === undefined) return false
  try {
    const publicKey = await crypto.subtle.importKey(
      'spki',
      base64ToBytes(record.proxy_pubkey),
      { name: 'ECDSA', namedCurve: 'P-256' },
      false,
      ['verify'],
    )
    const hash = await inputHash(toolInput)
    const msg =
      `${SIGN_PREFIX_PERMREQ}\n${challenge.tool_use_id}\n${sessionRowID}\n${toolName}\n` +
      `${hash}\n${challenge.risk}\n${challenge.nonce}\n${challenge.expires_at}`
    return await crypto.subtle.verify(
      { name: 'ECDSA', hash: 'SHA-256' },
      publicKey,
      base64ToBytes(challenge.proxy_sig),
      new TextEncoder().encode(msg),
    )
  } catch {
    return false
  }
}

// localRecord 是内部导出（测试与页面判定“是否已配对”共用）；不导出记录
// 内容以外的能力。
export async function localRecord(proxyFP: string): Promise<PairingRecord | undefined> {
  return getPairedProxy(proxyFP)
}
