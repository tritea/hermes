// 规范化 JSON 的跨平台向量（票 24）：与 agent/canonical_test.go 的
// canonicalVectorInput/Golden 逐字节一致——Go 与 TS 必须产出同一串，签名
// 才能互通。键乱序、嵌套对象、数组、HTML 敏感字符、unicode 全覆盖。
import { describe, expect, it } from 'vitest'
import { canonicalJSON, hexToBytes, bytesToBase64, base64ToBytes, sha256Hex } from '@/security/canonical'
import { commandSigningString, SIGN_ACTION_INTERJECT } from '@/security/signing'
import {
  interjectPayload,
  resumePayload,
  sendPayload,
  setModelPayload,
  startPayload,
} from '@/security/commandPayload'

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

// 票 58：四条指令载荷的共享向量（与 agent/canonical_test.go 对拍）。每组
// 都给出“不带取值（老客户端字节）”与“带 model/effort”两串；sha256 是对
// canonical JSON 的 UTF-8 哈希，Go 侧断言同一串同一个哈希。
describe('commandPayload 共享向量（票 58）', () => {
  const vectors: Array<{ name: string; json: string; sha256: string }> = [
    {
      name: 'session.start 不带取值',
      json: canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi' })),
      sha256: '791452b2cb5747ce9c6bf468950bcf2994fc2d74a18223ce14bfed372aa638b0',
    },
    {
      name: 'session.start 带 model+effort',
      json: canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'sonnet', effort: 'high' })),
      sha256: '6ede38fc2260ba72678bf6fea24903af29297c90980e48a13ea8e7c9370e1eaf',
    },
    {
      name: 'session.resume 不带取值',
      json: canonicalJSON(resumePayload({ cwd: '/x/hermes', fork: true, session_id: 'sid-1' })),
      sha256: 'a5d66e3c8b5e9eefe9e68aaaef6c420ae7b5dd197c96c644457399520eea4133',
    },
    {
      name: 'session.resume 带 model+effort',
      json: canonicalJSON(
        resumePayload({ cwd: '/x/hermes', fork: true, session_id: 'sid-1', model: 'opus', effort: 'low' }),
      ),
      sha256: '44f03d131151961dc11a4f9f3ad5fa7d0c995b41243458f2be516bbc2ce39fbd',
    },
    {
      name: 'message.send 不带取值',
      json: canonicalJSON(sendPayload({ cwd: '/x/hermes', session_row_id: 'row-1', text: 'go' })),
      sha256: '0058b3241e9bc4db9dd28ec1c441a25b92bdfbb1ae82188706e4432ee8da9c44',
    },
    {
      name: 'message.send 带 model+effort',
      json: canonicalJSON(
        sendPayload({ cwd: '/x/hermes', session_row_id: 'row-1', text: 'go', model: 'haiku', effort: 'max' }),
      ),
      sha256: 'b458bb7cbfccedff767701677648eb1c0407c43df190f20e4efd00b64014381f',
    },
    {
      name: 'session.set_model 不带取值',
      json: canonicalJSON(setModelPayload({ session_row_id: 'row-1' })),
      sha256: '4bee53dc9d1ceb8a812b781462ed46f925808ea6e2c9389c51eb0fa026f97e6a',
    },
    {
      name: 'session.set_model 选“默认”+effort（模型键不出现）',
      json: canonicalJSON(setModelPayload({ session_row_id: 'row-1', model: 'default', effort: 'medium' })),
      sha256: 'c78c08efaa277cea3ac6093ba9372383f5dec8fe5d7b6c9e7b80b2ca0a1cf212',
    },
    {
      // 线上旧客户端可能签出显式 default 值（兼容向量）：网页不再产生它，
      // 但 Go 侧仍要能验签这一串。
      name: '兼容：旧客户端显式 default 值',
      json: canonicalJSON({ cwd: '/x/hermes', fork: true, session_id: 'sid-1', model: 'default' }),
      sha256: 'bcb4dfa8f26156abf1db13da55aaeb7a6b4a2bf5fc9fe7fa95250177ea0e79d7',
    },
    {
      // 票 67：插话载荷键固定两枚（与 agent/signing_test.go 的共享向量对拍）。
      name: 'instruction.interject',
      json: canonicalJSON(interjectPayload({ session_row_id: 'row-1', text: 'go' })),
      sha256: '3ba12c9f8c8e038f25e4d25b2400b43f13e27f2533d614bee0893d531ce64182',
    },
  ]

  it('逐字节 JSON 固定（Go 侧同一向量）', () => {
    const expected: Record<string, string> = {
      'session.start 不带取值': '{"cwd":"/x/hermes","text":"hi"}',
      'session.start 带 model+effort': '{"cwd":"/x/hermes","effort":"high","model":"sonnet","text":"hi"}',
      'session.resume 不带取值': '{"cwd":"/x/hermes","fork":true,"session_id":"sid-1"}',
      'session.resume 带 model+effort':
        '{"cwd":"/x/hermes","effort":"low","fork":true,"model":"opus","session_id":"sid-1"}',
      'message.send 不带取值': '{"cwd":"/x/hermes","session_row_id":"row-1","text":"go"}',
      'message.send 带 model+effort':
        '{"cwd":"/x/hermes","effort":"max","model":"haiku","session_row_id":"row-1","text":"go"}',
      'session.set_model 不带取值': '{"session_row_id":"row-1"}',
      'session.set_model 选“默认”+effort（模型键不出现）':
        '{"effort":"medium","session_row_id":"row-1"}',
      '兼容：旧客户端显式 default 值':
        '{"cwd":"/x/hermes","fork":true,"model":"default","session_id":"sid-1"}',
      'instruction.interject': '{"session_row_id":"row-1","text":"go"}',
    }
    for (const vector of vectors) {
      expect(vector.json, vector.name).toBe(expected[vector.name])
    }
  })

  it('sha256 固定（Go 侧断言同一哈希）', async () => {
    for (const vector of vectors) {
      expect(await sha256Hex(vector.json), vector.name).toBe(vector.sha256)
    }
  })

  it('带取值改变哈希；空取值与“默认”都与旧载荷同哈希', async () => {
    const legacy = canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi' }))
    const empty = canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: '', effort: '' }))
    const explicitDefault = canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'default' }))
    expect(empty).toBe(legacy)
    expect(explicitDefault, '网页的“默认”不再产生 model 键').toBe(legacy)
    expect(await sha256Hex(empty)).toBe(await sha256Hex(legacy))
    expect(await sha256Hex(explicitDefault)).toBe(await sha256Hex(legacy))
    expect(await sha256Hex(canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'sonnet' }))))
      .not.toBe(await sha256Hex(legacy))
  })
})

// 票 67（与代理侧 agent/signing_test.go 的共享向量逐字节对拍）：动作
// instruction.interject，输入故意乱序、含 HTML 敏感字符与非 ASCII——
// 规范化后键序固定 session_row_id、text，紧凑编码、不转义、非 ASCII 原样。
// 两端规范化不一致（多转义、多空格、键序不同）时这里首先红。
describe('instruction.interject 共享向量（票 67，与代理侧对拍）', () => {
  const canonical = '{"session_row_id":"row-67","text":"留一句话 <继续> & 🚀"}'

  it('乱序输入规范化成固定键序的字节串（65 字节）', () => {
    // 故意乱序：与 Go 侧测试同输入——canonicalJSON 按键名排序收口。
    const payload = interjectPayload({ session_row_id: 'row-67', text: '留一句话 <继续> & 🚀' })
    expect(canonicalJSON({ text: payload.text, session_row_id: payload.session_row_id })).toBe(canonical)
    expect(Buffer.byteLength(canonical, 'utf8')).toBe(65)
  })

  it('sha256 与代理侧同值；签名串形态固定', async () => {
    const payload = interjectPayload({ session_row_id: 'row-67', text: '留一句话 <继续> & 🚀' })
    const hash = await sha256Hex(canonicalJSON(payload))
    expect(hash).toBe('ef4aa1773cea69c596a0e528b2c4789359878b727c9f01859012e74e2ccd6ce1')
    // 签名串：hermes-cmd-v1\n<设备指纹>\ninstruction.interject\n<哈希>\n<时间戳>\n<nonce>
    expect(commandSigningString('proxy-fp', SIGN_ACTION_INTERJECT, hash, 1766233200, 'nonce-1')).toBe(
      'hermes-cmd-v1\nproxy-fp\ninstruction.interject\nef4aa1773cea69c596a0e528b2c4789359878b727c9f01859012e74e2ccd6ce1\n1766233200\nnonce-1',
    )
  })
})
