// 会话签名判定用例（remote-agent 票 37，spec 决策 45）：服务端重启后的
// 轮询空档里快照 proxy_fp 为空（内存快照表随重启清空、代理按退避重连），
// 网页按 agent_id 回查本机最新配对记录兜底签名态；快照指纹非空时仍是唯一
// 依据（不合并、不覆盖）。配对记录沿用 pairing.spec 的种法——完整配对流程
// 落库（真 WebCrypto），与生产同一写入路径。
import './webcryptoPolyfill'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  clearLocalPairing,
  exportPublicKeySpki,
  generateKeyPair,
  getLatestPairedProxy,
  pairFingerprint,
  pairProxyProof,
  pairWithProxy,
} from '@/security/pairing'
import type { PairingRecord } from '@/security/pairing'
import { proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { AgentProxy } from '@/api/schema'

// 回查失败的注入口（票 37 评审）：只把“按 agent_id 回查”换成可拨弄的替身
// （缺省委托真实现），配对落库与按指纹读取保持原样——被测对象是
// proxySigningStateOf 的容错，不是 IndexedDB 的故障行为。
vi.mock('@/security/pairing', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/security/pairing')>()
  return { ...actual, getLatestPairedProxy: vi.fn((agentID: string) => actual.getLatestPairedProxy(agentID)) }
})

async function makeProxy(): Promise<{ pub: string; fp: string }> {
  const pair = await generateKeyPair()
  const pub = await exportPublicKeySpki(pair.publicKey as unknown as CryptoKey)
  return { pub, fp: await pairFingerprint(pub) }
}

// b64url 编一段 16 字节配对码（与代理的 RawURLEncoding 一致，pairing.spec 同款）。
function codeOf(): string {
  const raw = new Uint8Array(16)
  crypto.getRandomValues(raw)
  let binary = ''
  for (const b of raw) binary += String.fromCharCode(b)
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

// 走完整配对流程落一条记录（与生产同一落库路径：指纹核对 + 代理证明通过
// 才保存），返回记录供用例断言指纹。
async function seedPairing(agentID: string): Promise<PairingRecord> {
  const proxy = await makeProxy()
  seededFPs = [...seededFPs, proxy.fp]
  const code = codeOf()
  return pairWithProxy({
    agentID,
    pairingString: `hermes-pair:v1:${proxy.fp}:${code}`,
    deviceName: '测试机',
    pairVia: async (_agentID, body) => ({
      device_id: 'dev-1',
      proxy_pubkey: proxy.pub,
      proxy_proof: await pairProxyProof(code, proxy.pub, body.client_pubkey),
    }),
  })
}

// seededFPs 记下本文件落库的指纹：内存记录是模块级共享状态，用例开始前
// 清掉；每次落库不可变追加（新数组整体替换，beforeEach 重新赋空）。
let seededFPs: string[] = []

beforeEach(async () => {
  for (const fp of seededFPs) {
    await clearLocalPairing(fp)
  }
  seededFPs = []
})

// snapshotOf 造一条 /agent/proxies 快照行（缺省 agent_id 已知、指纹为空——
// 即票 37 的“重启空档”形态）。
function snapshotOf(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'agent-1',
    name: '工作机',
    online: true,
    folders: [],
    running_sessions: 0,
    ...overrides,
  }
}

describe('proxySigningStateOf 快照指纹为空时按本地配对兜底（票 37）', () => {
  it('① 空指纹 + 有本地配对：paired 且 proxyFP 取记录指纹；档位未知不阻塞', async () => {
    const record = await seedPairing('agent-1')
    const state = await proxySigningStateOf(snapshotOf({ proxy_fp: '' }))
    expect(state.paired).toBe(true)
    expect(state.proxyFP).toBe(record.proxy_fp)
    // require_signed 留快照原样（空）：blocked 保持 false，能签就签是安全方向。
    expect(state.requireSigned).toBe('')
    expect(state.blocked).toBe(false)
  })

  it('② 空指纹 + 无本地配对 → UNSIGNED_STATE（现状不变）；无 agent_id 同样', async () => {
    expect(await proxySigningStateOf(snapshotOf({ proxy_fp: '' }))).toEqual(UNSIGNED_STATE)
    expect(await proxySigningStateOf(snapshotOf({ agent_id: '', proxy_fp: '' }))).toEqual(UNSIGNED_STATE)
  })

  it('③ 快照指纹非空时是唯一依据：不回查本地记录、不合并', async () => {
    await seedPairing('agent-1')
    const state = await proxySigningStateOf(snapshotOf({ proxy_fp: 'f'.repeat(64), require_signed: 'all' }))
    expect(state.proxyFP).toBe('f'.repeat(64))
    // 本地记录的指纹与快照不同：快照说了算 → 未配对，all 档阻塞发送（现状不变）。
    expect(state.paired).toBe(false)
    expect(state.blocked).toBe(true)
  })

  it('④ 同一 agent_id 多条配对记录：paired_at 最新的一条胜出', async () => {
    // paired_at 取落库那一刻的 Date（毫秒精度）：挂假钟把两次配对钉在确定
    // 的时间点上，“最新”的判定与墙钟快慢无关（票 37 评审）。WebCrypto 的
    // 异步不走定时器，假钟不影响配对流程本身。
    vi.useFakeTimers()
    try {
      vi.setSystemTime(new Date('2026-01-01T00:00:00.000Z'))
      const older = await seedPairing('agent-1')
      vi.setSystemTime(new Date('2026-01-01T00:00:01.000Z'))
      const newer = await seedPairing('agent-1')
      expect(newer.proxy_fp).not.toBe(older.proxy_fp)
      expect(newer.paired_at > older.paired_at).toBe(true)
      const state = await proxySigningStateOf(snapshotOf({ proxy_fp: '' }))
      expect(state.proxyFP).toBe(newer.proxy_fp)
      expect(state.paired).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('⑤ 回查失败不 reject：按“查无记录”降级为未判定态（票 37 评审）', async () => {
    vi.mocked(getLatestPairedProxy).mockRejectedValueOnce(new Error('idb read failed'))
    await expect(proxySigningStateOf(snapshotOf({ proxy_fp: '' }))).resolves.toEqual(UNSIGNED_STATE)
  })
})
