// 规范化 JSON（票 24，security-design §5 B 层）：与 Go 端 agent/canonical.go
// 逐字节一致——对象键递归排序、无多余空白、HTML 敏感字符（<>&）不转义。
// 签名串的一致性全靠它：改动必须同步 agent/canonical_test.go 与
// __tests__/canonical.spec.ts 的共享向量。
//
// 已知平台差异（对照表）：JS 对 \b \f 用短转义、Go 用 \u0008/\u000c——工具
// 输入与对话文本不出现这两个控制字符，共享向量锁住其余全部形态。

// canonicalJSON 把值折成规范 JSON 文本：递归按键排序；数组保持原序。
export function canonicalJSON(value: unknown): string {
  return JSON.stringify(canonicalize(value))
}

// canonicalize 递归构造“键已排序”的新值（不可变：不改输入）。
function canonicalize(value: unknown): unknown {
  if (Array.isArray(value)) return value.map((item) => canonicalize(item))
  if (value !== null && typeof value === 'object') {
    const source = value as Record<string, unknown>
    const out: Record<string, unknown> = {}
    for (const key of Object.keys(source).sort()) {
      out[key] = canonicalize(source[key])
    }
    return out
  }
  return value
}

// sha256Hex 计算字符串 UTF-8 字节的 SHA-256 小写 hex（WebCrypto subtle）。
export async function sha256Hex(text: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text))
  return bytesToHex(new Uint8Array(digest))
}

// Bytes 是 ArrayBuffer 背书的字节视图（WebCrypto BufferSource 的类型要求）。
export type Bytes = Uint8Array<ArrayBuffer>

// bytesToHex 把字节数组转小写 hex。
export function bytesToHex(bytes: Uint8Array): string {
  let out = ''
  for (const b of bytes) out += b.toString(16).padStart(2, '0')
  return out
}

// hexToBytes 把小写/大写 hex 转字节数组（奇数长度或非 hex 抛错）。
export function hexToBytes(hex: string): Bytes {
  if (hex.length % 2 !== 0 || !/^[0-9a-fA-F]*$/.test(hex)) {
    throw new Error('invalid hex')
  }
  const out = new Uint8Array(hex.length / 2)
  for (let i = 0; i < out.length; i++) out[i] = Number.parseInt(hex.slice(i * 2, i * 2 + 2), 16)
  return out
}

// bytesToBase64 标准 base64（WebCrypto 的 spki/签名线格式）。
export function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  for (const b of bytes) binary += String.fromCharCode(b)
  return btoa(binary)
}

// base64ToBytes 标准 base64 解字节（非法输入抛错）。
export function base64ToBytes(b64: string): Bytes {
  const binary = atob(b64)
  const out = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i)
  return out
}
