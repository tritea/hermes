// 指令签名载荷的规范形态（票 58，计划 §2.4）：四个帧型各自的键只在非空时
// 出现——老客户端签出的字节与今天完全一致，带 model/effort 的是新向量。
// 与 Go 侧 agent/signing.go 的 commandPayloadOf 对拍（canonical.spec.ts 里
// 另有逐字节向量与 sha256）。
import { describe, expect, it } from 'vitest'
import { canonicalJSON } from '@/security/canonical'
import {
  interjectPayload,
  resumePayload,
  sendPayload,
  setModelPayload,
  startPayload,
} from '@/security/commandPayload'

describe('commandPayload（票 58）', () => {
  it('start：不带取值时字节与旧载荷一致', () => {
    const payload = startPayload({ cwd: '/x/hermes', text: 'hi' })
    expect(payload).toEqual({ cwd: '/x/hermes', text: 'hi' })
    expect(canonicalJSON(payload)).toBe('{"cwd":"/x/hermes","text":"hi"}')
  })

  it('start：带 model/effort 才出现对应键', () => {
    expect(canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'sonnet' }))).toBe(
      '{"cwd":"/x/hermes","model":"sonnet","text":"hi"}',
    )
    expect(canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', effort: 'high' }))).toBe(
      '{"cwd":"/x/hermes","effort":"high","text":"hi"}',
    )
    expect(
      canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'sonnet', effort: 'high' })),
    ).toBe('{"cwd":"/x/hermes","effort":"high","model":"sonnet","text":"hi"}')
  })

  it('resume：fork 恒在；model/effort 非空才带', () => {
    const base = { cwd: '/x/hermes', fork: true, session_id: 'sid-1' }
    expect(canonicalJSON(resumePayload(base))).toBe(
      '{"cwd":"/x/hermes","fork":true,"session_id":"sid-1"}',
    )
    expect(canonicalJSON(resumePayload({ ...base, model: 'opus', effort: 'low' }))).toBe(
      '{"cwd":"/x/hermes","effort":"low","fork":true,"model":"opus","session_id":"sid-1"}',
    )
  })

  it('send：cwd/session_row_id/text 恒在；取值为空不带键', () => {
    const base = { cwd: '/x/hermes', session_row_id: 'row-1', text: 'go' }
    expect(canonicalJSON(sendPayload(base))).toBe(
      '{"cwd":"/x/hermes","session_row_id":"row-1","text":"go"}',
    )
    expect(canonicalJSON(sendPayload({ ...base, model: 'haiku', effort: 'max' }))).toBe(
      '{"cwd":"/x/hermes","effort":"max","model":"haiku","session_row_id":"row-1","text":"go"}',
    )
  })

  it('set_model：只有 session_row_id 恒在；选“默认”时不带 model', () => {
    expect(canonicalJSON(setModelPayload({ session_row_id: 'row-1' }))).toBe(
      '{"session_row_id":"row-1"}',
    )
    expect(
      canonicalJSON(setModelPayload({ session_row_id: 'row-1', model: 'default', effort: 'medium' })),
    ).toBe('{"effort":"medium","session_row_id":"row-1"}')
  })

  it('“默认”归一成空：网页不再产生保留值 default 的键', () => {
    expect(canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'default' }))).toBe(
      '{"cwd":"/x/hermes","text":"hi"}',
    )
    expect(
      canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: 'default', effort: 'high' })),
    ).toBe('{"cwd":"/x/hermes","effort":"high","text":"hi"}')
    expect(canonicalJSON(setModelPayload({ session_row_id: 'row-1', model: 'default' }))).toBe(
      '{"session_row_id":"row-1"}',
    )
  })

  it('空串 model/effort 同样不带键', () => {
    expect(canonicalJSON(startPayload({ cwd: '/x/hermes', text: 'hi', model: '', effort: '' }))).toBe(
      '{"cwd":"/x/hermes","text":"hi"}',
    )
    expect(canonicalJSON(setModelPayload({ session_row_id: 'row-1', model: '', effort: '' }))).toBe(
      '{"session_row_id":"row-1"}',
    )
  })

  // 票 67：插话载荷键固定两枚、恒在（session_row_id 是本机行 ID；text 是
  // 服务器收到的原文）。与 Go 侧 agent/signing.go 的 instruction.interject
  // 取键对拍（共享向量在 canonical.spec.ts）。
  it('interject：键固定 session_row_id、text', () => {
    const payload = interjectPayload({ session_row_id: 'row-1', text: 'go' })
    expect(payload).toEqual({ session_row_id: 'row-1', text: 'go' })
    expect(canonicalJSON(payload)).toBe('{"session_row_id":"row-1","text":"go"}')
  })
})