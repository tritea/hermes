// 规范化 JSON 的跨平台向量（票 24）：与 agent/canonical_test.go 的
// canonicalVectorInput/Golden 逐字节一致——Go 与 TS 必须产出同一串，签名
// 才能互通。键乱序、嵌套对象、数组、HTML 敏感字符、unicode 全覆盖。
import { describe, expect, it } from 'vitest'
import { canonicalJSON, hexToBytes, bytesToBase64, base64ToBytes } from '@/security/canonical'

describe('canonicalJSON（与 Go 共享向量）', () => {
  it('键排序、无空白、HTML 不转义、unicode 原样', () => {
    const input = {
      b: 2,
      a: 1,
      num: 1.5,
      html: '<a>&"b"</a>',
      unicode: '中文🚀',
      nested: { y: true, x: null, z: [3, { k: 'v' }] },
    }
    expect(canonicalJSON(input)).toBe(
      '{"a":1,"b":2,"html":"<a>&\\"b\\"</a>","nested":{"x":null,"y":true,"z":[3,{"k":"v"}]},"num":1.5,"unicode":"中文🚀"}',
    )
  })

  it('不改输入（不可变）', () => {
    const input = { b: 1, a: { d: 2, c: 3 } }
    canonicalJSON(input)
    expect(Object.keys(input)).toEqual(['b', 'a'])
    expect(Object.keys(input.a)).toEqual(['d', 'c'])
  })

  it('数组保序、空对象/空数组原样', () => {
    expect(canonicalJSON({ arr: [3, 1, 2], o: {}, e: [] })).toBe('{"arr":[3,1,2],"e":[],"o":{}}')
  })

  it('base64/hex 往返', () => {
    const bytes = new Uint8Array([0, 1, 2, 250, 255])
    expect(base64ToBytes(bytesToBase64(bytes))).toEqual(bytes)
    expect(hexToBytes('00ff10')).toEqual(new Uint8Array([0, 255, 16]))
  })
})
