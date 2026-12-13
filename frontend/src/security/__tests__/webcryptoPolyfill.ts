// Vitest/jsdom 的 crypto 没有 subtle：把 Node 的 webcrypto 挂成全局（票 24
// 的签名/配对用例需要真 ECDSA）。生产代码不 import 本文件。
import { webcrypto } from 'node:crypto'

if (globalThis.crypto === undefined || globalThis.crypto.subtle === undefined) {
  Object.defineProperty(globalThis, 'crypto', { value: webcrypto, configurable: true })
}

export {}
