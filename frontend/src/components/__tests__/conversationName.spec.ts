// 票 72：对话名字的统一规则（纯函数）——显式标题 → last_prompt（最近
// 一条用户提问）→ 各处的原有回退。表驱动钉住每个分支与空值/缺省取值；
// 输入对象不被改动。
import { describe, expect, it } from 'vitest'
import { conversationDisplayName } from '@/components/conversationName'
import type { ConversationNameParts } from '@/components/conversationName'

describe('conversationDisplayName（票 72 对话名字优先级）', () => {
  const table: Array<{ name: string; parts: ConversationNameParts; want: string }> = [
    {
      name: '显式标题优先于 last_prompt 与回退',
      parts: { title: '显式标题', lastPrompt: '最后一条提问', fallback: '回退名' },
      want: '显式标题',
    },
    {
      name: '标题为空串时用 last_prompt',
      parts: { title: '', lastPrompt: '最后一条提问', fallback: '回退名' },
      want: '最后一条提问',
    },
    {
      name: '标题缺省时用 last_prompt',
      parts: { lastPrompt: '最后一条提问', fallback: '回退名' },
      want: '最后一条提问',
    },
    {
      name: '标题与 last_prompt 都为空串时回退',
      parts: { title: '', lastPrompt: '', fallback: '回退名' },
      want: '回退名',
    },
    {
      name: '标题与 last_prompt 都缺省时回退',
      parts: { fallback: '回退名' },
      want: '回退名',
    },
    {
      name: '回退为空串时如实返回空串',
      parts: { title: '', lastPrompt: '', fallback: '' },
      want: '',
    },
  ]

  it.each(table)('$name', ({ parts, want }) => {
    expect(conversationDisplayName(parts)).toBe(want)
  })

  it('不就地改动传入对象（不可变约定）', () => {
    const parts: ConversationNameParts = { title: '', lastPrompt: '最后一条提问', fallback: '回退名' }
    const snapshot = { ...parts }
    expect(conversationDisplayName(parts)).toBe('最后一条提问')
    expect(parts).toEqual(snapshot)
  })
})
