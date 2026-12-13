// 签名用例（票 24）：指令签名可被同一公钥验证、批准签名绑定挑战、代理
// 挑战在篡改后验签失败。真 WebCrypto ECDSA P-256。
import './webcryptoPolyfill'
import { beforeAll, describe, expect, it } from 'vitest'
import { canonicalJSON, sha256Hex, bytesToBase64, base64ToBytes } from '@/security/canonical'
import { pairProxyProof, pairWithProxy } from '@/security/pairing'
import type { AgentChallenge } from '@/security/signing'
import {
  commandSigningString,
  signApproval,
  signCommand,
  verifyPermissionRequest,
  SIGN_ACTION_START,
} from '@/security/signing'

const PROXY_FP = 'b'.repeat(64)

// codeOf 编一段 base64url 配对码。
function codeOf(): string {
  const raw = new Uint8Array(16)
  crypto.getRandomValues(raw)
  let binary = ''
  for (const b of raw) binary += String.fromCharCode(b)
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

// Fixture：代理密钥对、浏览器配对（记录里保存的是真代理公钥）、客户端公钥。
interface Fixture {
  proxyPrivate: CryptoKey
  clientPub: string
  proxyFP: string
}

let fixture: Fixture

async function verifyWith(pubB64: string, msg: string, sigB64: string): Promise<boolean> {
  const key = await crypto.subtle.importKey('spki', base64ToBytes(pubB64), { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify'])
  return crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, key, base64ToBytes(sigB64), new TextEncoder().encode(msg))
}

beforeAll(async () => {
  const proxy = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
  const proxyPubBytes = await crypto.subtle.exportKey('spki', proxy.publicKey)
  const proxyPub = bytesToBase64(new Uint8Array(proxyPubBytes))
  const digest = await crypto.subtle.digest('SHA-256', proxyPubBytes)
  let fp = ''
  for (const b of new Uint8Array(digest)) fp += b.toString(16).padStart(2, '0')
  const code = codeOf()
  let clientPub = ''
  await pairWithProxy({
    agentID: 'agent-1',
    pairingString: `hermes-pair:v1:${fp}:${code}`,
    deviceName: '测试手机',
    pairVia: async (_id, body) => {
      clientPub = body.client_pubkey
      return { device_id: 'dev-1', proxy_pubkey: proxyPub, proxy_proof: await pairProxyProof(code, proxyPub, body.client_pubkey) }
    },
  })
  fixture = { proxyPrivate: proxy.privateKey, clientPub, proxyFP: fp }
})

describe('signCommand', () => {
  it('签名可被同一公钥验证；载荷哈希进签名串', async () => {
    const payload = { cwd: 'C:/work', text: '第一条 <消息>' }
    const auth = await signCommand(fixture.proxyFP, SIGN_ACTION_START, payload)
    const hash = await sha256Hex(canonicalJSON(payload))
    const msg = commandSigningString(fixture.proxyFP, SIGN_ACTION_START, hash, auth.ts, auth.nonce)
    expect(await verifyWith(fixture.clientPub, msg, auth.sig)).toBe(true)
    // 换一个载荷即失败。
    const otherMsg = commandSigningString(fixture.proxyFP, SIGN_ACTION_START, await sha256Hex('{}'), auth.ts, auth.nonce)
    expect(await verifyWith(fixture.clientPub, otherMsg, auth.sig)).toBe(false)
  })

  it('未配对指纹 → not_paired', async () => {
    await expect(signCommand('c'.repeat(64), SIGN_ACTION_START, {})).rejects.toThrow('not_paired')
  })
})

describe('signApproval', () => {
  it('绑定 challenge 的 nonce/expires_at 与工具输入哈希', async () => {
    const challenge: AgentChallenge = {
      proxy_fp: fixture.proxyFP, risk: 'yellow', tool_use_id: 'tu-1', nonce: 'n-1', expires_at: 1731500000, proxy_sig: '',
    }
    const input = { command: 'echo hi' }
    const proof = await signApproval(fixture.proxyFP, challenge, 'Bash', input)
    const hash = await sha256Hex(canonicalJSON(input))
    const msg = `hermes-approve-v1\n${fixture.proxyFP}\ntu-1\nBash\n${hash}\nn-1\n1731500000`
    expect(await verifyWith(fixture.clientPub, msg, proof.sig)).toBe(true)
    expect(proof.nonce).toBe('n-1')
    expect(proof.expires_at).toBe(1731500000)
  })
})

describe('verifyPermissionRequest', () => {
  async function signedChallenge(risk: string, toolInput: unknown, sessionRowID: string): Promise<AgentChallenge> {
    const hash = await sha256Hex(canonicalJSON(toolInput))
    const nonce = 'nc-1'
    const expiresAt = 1731500000
    const msg = `hermes-permreq-v1\ntu-9\n${sessionRowID}\nBash\n${hash}\n${risk}\n${nonce}\n${expiresAt}`
    const sig = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, fixture.proxyPrivate, new TextEncoder().encode(msg))
    return { proxy_fp: fixture.proxyFP, risk, tool_use_id: 'tu-9', nonce, expires_at: expiresAt, proxy_sig: bytesToBase64(new Uint8Array(sig)) }
  }

  it('合法挑战通过', async () => {
    const input = { command: 'ls' }
    const ch = await signedChallenge('green', input, 'row-1')
    expect(await verifyPermissionRequest(fixture.proxyFP, ch, 'row-1', 'Bash', input)).toBe(true)
  })

  it('篡改 tool_input 或 risk → 验签失败', async () => {
    const input = { command: 'ls' }
    const ch = await signedChallenge('green', input, 'row-1')
    expect(await verifyPermissionRequest(fixture.proxyFP, ch, 'row-1', 'Bash', { command: 'rm -rf /' })).toBe(false)
    const tampered = { ...ch, risk: 'red' }
    expect(await verifyPermissionRequest(fixture.proxyFP, tampered, 'row-1', 'Bash', input)).toBe(false)
  })

  it('未配对 → false', async () => {
    const input = {}
    const ch = await signedChallenge('green', input, 'row-1')
    expect(await verifyPermissionRequest('d'.repeat(64), ch, 'row-1', 'Bash', input)).toBe(false)
  })
})
