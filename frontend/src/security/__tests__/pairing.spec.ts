// 配对用例（票 24）：配对串解析、完整配对（client_proof 由配对码算出、
// 回执校验通过才落库）、防中间人（指纹/proxy_proof 不符即拒、不落库）、
// 撤销。真 WebCrypto ECDSA/HMAC。
import './webcryptoPolyfill'
import { beforeEach, describe, expect, it } from 'vitest'
import {
  clearLocalPairing,
  exportPublicKeySpki,
  generateKeyPair,
  getPairedProxy,
  pairFingerprint,
  isSecureCryptoAvailable,
  pairClientProof,
  pairProxyProof,
  pairWithProxy,
  parsePairingString,
} from '@/security/pairing'
import { sha256Hex } from '@/security/canonical'

const FP = 'a'.repeat(64)

async function makeProxy(): Promise<{ pub: string; fp: string; privateKey: CryptoKey }> {
  const pair = await generateKeyPair()
  const pub = await exportPublicKeySpki(pair.publicKey as unknown as CryptoKey)
  const fp = await pairFingerprint(pub)
  return { pub, fp, privateKey: pair.privateKey as unknown as CryptoKey }
}

// b64url 编一段 16 字节配对码（与代理的 RawURLEncoding 一致）。
function codeOf(): string {
  const raw = new Uint8Array(16)
  crypto.getRandomValues(raw)
  let binary = ''
  for (const b of raw) binary += String.fromCharCode(b)
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

describe('parsePairingString', () => {
  it('拆出 proxy_fp 与 code', () => {
    expect(parsePairingString(`hermes-pair:v1:${FP}:abc-123`)).toEqual({ proxyFP: FP, code: 'abc-123' })
  })
  it('格式不对抛错', () => {
    expect(() => parsePairingString('nope')).toThrow()
    expect(() => parsePairingString('hermes-pair:v1:short:abc')).toThrow()
    expect(() => parsePairingString(`hermes-pair:v1:${FP}:`)).toThrow()
  })
})

describe('pairWithProxy', () => {
  beforeEach(async () => {
    // 每个用例从干净状态开始（清理已知指纹）。
    await clearLocalPairing(FP)
  })

  it('完整配对：client_proof 正确、回执校验通过、记录落库', async () => {
    const proxy = await makeProxy()
    const code = codeOf()
    let submitted: { client_pubkey: string; client_proof: string; device_name: string } | null = null
    const record = await pairWithProxy({
      agentID: 'agent-1',
      pairingString: `hermes-pair:v1:${proxy.fp}:${code}`,
      deviceName: '我的手机',
      pairVia: async (_agentID, body) => {
        submitted = body
        return {
          device_id: 'dev-1',
          proxy_pubkey: proxy.pub,
          proxy_proof: await pairProxyProof(code, proxy.pub, body.client_pubkey),
        }
      },
    })
    expect(record.proxy_fp).toBe(proxy.fp)
    expect(record.device_id).toBe('dev-1')
    // 提交的 proof 由配对码算出，且配对码本身不在请求体里。
    expect(submitted!.client_proof).toBe(await pairClientProof(code, submitted!.client_pubkey, proxy.fp))
    expect(JSON.stringify(submitted)).not.toContain(code)
    expect(await getPairedProxy(proxy.fp)).toBeDefined()
  })

  it('MITM：代理公钥指纹不符 → 拒绝且不落库', async () => {
    const proxy = await makeProxy()
    const attacker = await makeProxy()
    const code = codeOf()
    await expect(
      pairWithProxy({
        agentID: 'agent-1',
        pairingString: `hermes-pair:v1:${proxy.fp}:${code}`,
        deviceName: '手机',
        pairVia: async (_id, body) => ({
          device_id: 'dev-evil',
          proxy_pubkey: attacker.pub, // 掉包公钥
          proxy_proof: await pairProxyProof(code, attacker.pub, body.client_pubkey),
        }),
      }),
    ).rejects.toThrow('proxy_fingerprint_mismatch')
    expect(await getPairedProxy(proxy.fp)).toBeUndefined()
  })

  it('MITM：proxy_proof 不符（服务器没有配对码）→ 拒绝', async () => {
    const proxy = await makeProxy()
    const code = codeOf()
    await expect(
      pairWithProxy({
        agentID: 'agent-1',
        pairingString: `hermes-pair:v1:${proxy.fp}:${code}`,
        deviceName: '手机',
        pairVia: async () => ({ device_id: 'dev-evil', proxy_pubkey: proxy.pub, proxy_proof: 'deadbeef' }),
      }),
    ).rejects.toThrow('proxy_proof_mismatch')
  })

  it('isSecureCryptoAvailable 在有 subtle 时为真', () => {
    expect(isSecureCryptoAvailable()).toBe(true)
  })

  it('sha256Hex 与常量一致（防呆：Polyfill 生效）', async () => {
    expect(await sha256Hex('abc')).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
  })
})
