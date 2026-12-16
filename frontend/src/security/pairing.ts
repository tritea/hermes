// 设备配对（票 24，security-design §5 B 层）：浏览器在本地生成不可导出的
// ECDSA P-256 密钥对（存 IndexedDB，绝不经服务器同步），用电脑上打印的
// 配对串里的配对码算 client_proof；服务器只转发，配对码不上传。客户端再
// 用配对码验证代理回执的 proxy_proof，并核对 sha256(proxy_pubkey) 与配对
// 串里的 proxy_fp 一致，两项都通过才保存配对。
import { base64ToBytes, bytesToBase64, bytesToHex, sha256Hex } from '@/security/canonical'
import type { Bytes } from '@/security/canonical'

// PairingRecord 是本机保存的一条配对：设备 ID + 代理公钥 + 指纹。
export interface PairingRecord {
  proxy_fp: string
  proxy_pubkey: string
  device_id: string
  agent_id: string
  paired_at: string
}

// PairingInput 是一次配对的全部入参：agentID 是代理 public_id；pairVia 是
// 注入的服务器调用（默认由页面传 endpoints.pairAgentProxy，测试可替换）。
export interface PairingInput {
  agentID: string
  pairingString: string
  deviceName: string
  pairVia: (agentID: string, body: PairRequestBody) => Promise<PairResponse>
}

// PairRequestBody 是发给服务器的配对请求体（不含配对码！）。
export interface PairRequestBody {
  device_name: string
  client_pubkey: string
  client_proof: string
}

// PairResponse 是服务器回执（代理的 pair.result 透传）。
export interface PairResponse {
  device_id: string
  proxy_pubkey: string
  proxy_proof: string
}

// ParsedPairing 是从配对串拆出的两段。
export interface ParsedPairing {
  proxyFP: string
  code: string
}

// isSecureCryptoAvailable 报告当前上下文能否用 WebCrypto 签名（HTTPS 或
// localhost 才有 crypto.subtle）。
export function isSecureCryptoAvailable(): boolean {
  return typeof globalThis.crypto !== 'undefined' && globalThis.crypto.subtle !== undefined
}

// parsePairingString 解析 hermes-pair:v1:<proxy_fp>:<code>；格式不对抛错。
export function parsePairingString(raw: string): ParsedPairing {
  const text = raw.trim()
  const prefix = 'hermes-pair:v1:'
  if (!text.startsWith(prefix)) throw new Error('invalid pairing string')
  const rest = text.slice(prefix.length)
  const sep = rest.indexOf(':')
  if (sep <= 0) throw new Error('invalid pairing string')
  const proxyFP = rest.slice(0, sep)
  const code = rest.slice(sep + 1)
  if (!/^[0-9a-f]{64}$/i.test(proxyFP) || code === '') throw new Error('invalid pairing string')
  return { proxyFP: proxyFP.toLowerCase(), code }
}

// —— 本机存储：IndexedDB（不可导出私钥 + 配对记录）；测试环境回退内存 ——

const DB_NAME = 'hermes-pairing'
const DB_VERSION = 1
const KEY_STORE = 'keys'
const RECORD_STORE = 'records'

// PairingKeyPair 是配对设备的本机密钥对：私钥不可导出（浏览器内签名），
// 公钥可导出（配对时提交 spki）。
export interface PairingKeyPair {
  privateKey: CryptoKey
  publicKey: CryptoKey
}

// memoryKeys/memoryRecords 是 IndexedDB 不可用时的回退（Vitest/jsdom/旧内核）。
const memoryKeys = new Map<string, PairingKeyPair>()
const memoryRecords = new Map<string, PairingRecord>()

let dbPromise: Promise<IDBDatabase> | null = null

function canUseIndexedDB(): boolean {
  return typeof indexedDB !== 'undefined' && indexedDB !== null
}

function openDB(): Promise<IDBDatabase> {
  if (dbPromise !== null) return dbPromise
  dbPromise = new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION)
    req.onupgradeneeded = () => {
      const db = req.result
      if (!db.objectStoreNames.contains(KEY_STORE)) db.createObjectStore(KEY_STORE)
      if (!db.objectStoreNames.contains(RECORD_STORE)) db.createObjectStore(RECORD_STORE)
    }
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error ?? new Error('indexedDB open failed'))
  })
  return dbPromise
}

async function idbPut(store: string, key: string, value: unknown): Promise<void> {
  const db = await openDB()
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite')
    tx.objectStore(store).put(value, key)
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB write failed'))
  })
}

async function idbGet<T>(store: string, key: string): Promise<T | undefined> {
  const db = await openDB()
  return new Promise<T | undefined>((resolve, reject) => {
    const tx = db.transaction(store, 'readonly')
    const req = tx.objectStore(store).get(key)
    req.onsuccess = () => resolve(req.result as T | undefined)
    req.onerror = () => reject(req.error ?? new Error('indexedDB read failed'))
  })
}

async function idbAll<T>(store: string): Promise<T[]> {
  const db = await openDB()
  return new Promise<T[]>((resolve, reject) => {
    const tx = db.transaction(store, 'readonly')
    const req = tx.objectStore(store).getAll()
    req.onsuccess = () => resolve((req.result ?? []) as T[])
    req.onerror = () => reject(req.error ?? new Error('indexedDB read failed'))
  })
}

async function idbDelete(store: string, key: string): Promise<void> {
  const db = await openDB()
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite')
    tx.objectStore(store).delete(key)
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB delete failed'))
  })
}

// saveKeyPair / loadKeyPair / saveRecord / loadRecord / listRecords 是存储
// 收口：IndexedDB 可用走库，否则走内存（同一函数签名）。
async function saveKeyPair(proxyFP: string, pair: PairingKeyPair): Promise<void> {
  if (canUseIndexedDB()) return idbPut(KEY_STORE, proxyFP, pair)
  memoryKeys.set(proxyFP, pair)
}

async function loadKeyPair(proxyFP: string): Promise<PairingKeyPair | undefined> {
  if (canUseIndexedDB()) return idbGet<PairingKeyPair>(KEY_STORE, proxyFP)
  return memoryKeys.get(proxyFP)
}

async function saveRecord(record: PairingRecord): Promise<void> {
  if (canUseIndexedDB()) return idbPut(RECORD_STORE, record.proxy_fp, record)
  memoryRecords.set(record.proxy_fp, record)
}

async function loadRecord(proxyFP: string): Promise<PairingRecord | undefined> {
  if (canUseIndexedDB()) return idbGet<PairingRecord>(RECORD_STORE, proxyFP)
  return memoryRecords.get(proxyFP)
}

async function listRecords(): Promise<PairingRecord[]> {
  if (canUseIndexedDB()) return idbAll<PairingRecord>(RECORD_STORE)
  return [...memoryRecords.values()]
}

// —— HMAC 证明（票 24 规范逐字；key=配对码） ——

// hmacHex 计算 HMAC-SHA256(key, msg) 的小写 hex。
async function hmacHex(keyBytes: Bytes, msg: string): Promise<string> {
  const key = await crypto.subtle.importKey('raw', keyBytes, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign'])
  const sig = await crypto.subtle.sign('HMAC', key, new TextEncoder().encode(msg))
  return bytesToHex(new Uint8Array(sig))
}

// pairingCodeBytes 解配对码的 base64url 字节（与代理的 RawURLEncoding 对齐）。
function pairingCodeBytes(code: string): Bytes {
  const b64 = code.replaceAll('-', '+').replaceAll('_', '/')
  const padded = b64.length % 4 === 0 ? b64 : b64 + '='.repeat(4 - (b64.length % 4))
  return base64ToBytes(padded)
}

// pairClientProof 是提交给服务器的证明（pair-client:pub:fp）。
export async function pairClientProof(code: string, clientPubKey: string, proxyFP: string): Promise<string> {
  return hmacHex(pairingCodeBytes(code), `pair-client:${clientPubKey}:${proxyFP}`)
}

// pairProxyProof 是代理证明的本地期望值（pair-proxy:proxyPub:clientPub）。
export async function pairProxyProof(code: string, proxyPubKey: string, clientPubKey: string): Promise<string> {
  return hmacHex(pairingCodeBytes(code), `pair-proxy:${proxyPubKey}:${clientPubKey}`)
}

// —— 配对主流程 ——

// generateKeyPair 生成不可导出的 ECDSA P-256 密钥对（私钥永远不出浏览器）。
export async function generateKeyPair(): Promise<PairingKeyPair> {
  const pair = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
  return pair as PairingKeyPair
}

// exportPublicKeySpki 导出公钥为 SPKI DER 的标准 base64（与 Go 同格式）。
export async function exportPublicKeySpki(publicKey: CryptoKey): Promise<string> {
  const spki = await crypto.subtle.exportKey('spki', publicKey)
  return bytesToBase64(new Uint8Array(spki))
}

// pairFingerprint 计算 SPKI DER 的 sha256 hex（=proxy_fp）。
export function pairFingerprint(spkiB64: string): Promise<string> {
  return sha256HexBytes(base64ToBytes(spkiB64))
}

async function sha256HexBytes(bytes: Bytes): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', bytes)
  return bytesToHex(new Uint8Array(digest))
}

// pairWithProxy 执行一次完整配对（票 24）：本地生成密钥对 → 算 client_proof
// → 提交（不含配对码）→ 核对代理指纹与 proxy_proof → 保存密钥对与记录。
// 任一校验失败抛错，不落任何本地状态。
export async function pairWithProxy(input: PairingInput): Promise<PairingRecord> {
  if (!isSecureCryptoAvailable()) throw new Error('secure_context_required')
  const { proxyFP, code } = parsePairingString(input.pairingString)
  const pair = await generateKeyPair()
  const clientPubKey = await exportPublicKeySpki(pair.publicKey)
  const clientProof = await pairClientProof(code, clientPubKey, proxyFP)
  const res = await input.pairVia(input.agentID, {
    device_name: input.deviceName,
    client_pubkey: clientPubKey,
    client_proof: clientProof,
  })
  // 防中间人（票 24 核心）：代理公钥的指纹必须与配对串里的 proxy_fp 一致。
  if ((await pairFingerprint(res.proxy_pubkey)) !== proxyFP) {
    throw new Error('proxy_fingerprint_mismatch')
  }
  // 代理证明：证明它真持有配对码（服务器掉包公钥时对不上）。
  const expected = await pairProxyProof(code, res.proxy_pubkey, clientPubKey)
  if (expected !== res.proxy_proof) throw new Error('proxy_proof_mismatch')

  const record: PairingRecord = {
    proxy_fp: proxyFP,
    proxy_pubkey: res.proxy_pubkey,
    device_id: res.device_id,
    agent_id: input.agentID,
    paired_at: new Date().toISOString(),
  }
  await saveKeyPair(proxyFP, pair)
  await saveRecord(record)
  return record
}

// getPairedProxy 读一条本地配对记录（未配对返回 undefined）。
export function getPairedProxy(proxyFP: string): Promise<PairingRecord | undefined> {
  return loadRecord(proxyFP.toLowerCase())
}

// getLatestPairedProxy 取某助手（agent_id）下 paired_at 最新的一条本机配对
// 记录（票 37，spec 决策 45）：服务端重启后内存快照表清空、代理按退避重连，
// 这段空档里页面轮询拿到 proxy_fp=''——签名态按本地记录兜底。记录是配对
// 成功那一刻落下的（指纹对过配对串、代理证明验过），过期记录只会被代理侧
// 验签拒绝，没有绕过面。ISO 时间戳字典序即时序；该助手从未配对返回
// undefined。走 listRecords 收口，IndexedDB 与内存回退同一条路径。
export async function getLatestPairedProxy(agentID: string): Promise<PairingRecord | undefined> {
  const records = await listRecords()
  const matched = records.filter((record) => record.agent_id === agentID)
  if (matched.length === 0) return undefined
  return matched.reduce((newest, record) => (record.paired_at > newest.paired_at ? record : newest))
}

// getPairingKeyPair 读配对设备的本机密钥对（签名用）。
export function getPairingKeyPair(proxyFP: string): Promise<PairingKeyPair | undefined> {
  return loadKeyPair(proxyFP.toLowerCase())
}

// listLocalPairings 列出本机保存的全部配对（设置页展示）。
export function listLocalPairings(): Promise<PairingRecord[]> {
  return listRecords()
}

// clearLocalPairing 删除一条本机配对（密钥对与记录一起删）。
export async function clearLocalPairing(proxyFP: string): Promise<void> {
  const fp = proxyFP.toLowerCase()
  if (canUseIndexedDB()) {
    await idbDelete(KEY_STORE, fp)
    await idbDelete(RECORD_STORE, fp)
    return
  }
  memoryKeys.delete(fp)
  memoryRecords.delete(fp)
}
