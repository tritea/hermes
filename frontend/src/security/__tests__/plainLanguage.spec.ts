// 主流程用户可见文案不含术语词（remote-agent 票 18，spec 决策 27）：
// 界面对普通用户说话，不出现“代理/白名单/分叉/Token/fork/session id/
// UUID/短标识/MCP/seq/resume”等术语（对照表见 spec 决策 27）。
//
// 检查对象是 i18n 词条的“值”：直接 import 词条对象递归遍历，键名与代码
// 标识符（stateRunning、forkMark、max_tokens…）天然豁免；不做源码文本
// 扫描——注释里的术语讨论是实现者笔记，不是用户可见文案。中英两份词条
// 同一套禁止词（英文同步白话：assistant / allowed folders / access code）。
import { describe, expect, it } from 'vitest'
import enUS from '@/i18n/locales/en-US'
import enUSModel from '@/i18n/locales/en-US.model'
import zhCN from '@/i18n/locales/zh-CN'
import zhCNModel from '@/i18n/locales/zh-CN.model'
import enUSEnd from '@/i18n/locales/en-US.end'
import enUSFollow from '@/i18n/locales/en-US.follow'
import enUSFullscreen from '@/i18n/locales/en-US.fullscreen'
import enUSImage from '@/i18n/locales/en-US.image'
import enUSProcess from '@/i18n/locales/en-US.process'
import zhCNEnd from '@/i18n/locales/zh-CN.end'
import zhCNFollow from '@/i18n/locales/zh-CN.follow'
import zhCNFullscreen from '@/i18n/locales/zh-CN.fullscreen'
import zhCNImage from '@/i18n/locales/zh-CN.image'
import zhCNProcess from '@/i18n/locales/zh-CN.process'
import enUSView from '@/i18n/locales/en-US.view'
import zhCNView from '@/i18n/locales/zh-CN.view'
import enUSInterject from '@/i18n/locales/en-US.interject'
import zhCNInterject from '@/i18n/locales/zh-CN.interject'
import enUSHoldInterject from '@/i18n/locales/en-US.holdInterject'
import zhCNHoldInterject from '@/i18n/locales/zh-CN.holdInterject'
import enUSConversation from '@/i18n/locales/en-US.conversation'
import zhCNConversation from '@/i18n/locales/zh-CN.conversation'
import enUSHarnessMarks from '@/i18n/locales/en-US.harnessMarks'
import zhCNHarnessMarks from '@/i18n/locales/zh-CN.harnessMarks'

// CJK 术语按子串匹配；拉丁词按整词边界匹配（避免误伤 consequence、
// seconds 之类无关词）。pattern 命中即违规，why 说明白话替代词。
const FORBIDDEN: Array<{ pattern: RegExp; why: string }> = [
  { pattern: /代理/, why: '代理 → 远程助手' },
  { pattern: /白名单/, why: '白名单 → 允许的文件夹' },
  { pattern: /分叉/, why: '分叉续开 → 在远程继续这个对话' },
  { pattern: /短标识/, why: '短标识 → 编号（只作次要标识）' },
  { pattern: /\bforks?\b/i, why: 'fork → Continue this conversation remotely' },
  { pattern: /\btokens?\b/i, why: 'Token → 接入码 / access code' },
  { pattern: /\bagents?\b/i, why: 'agent → assistant' },
  { pattern: /\bUUID\b/i, why: 'UUID 不上界面' },
  { pattern: /\bMCP\b/i, why: 'MCP 不上界面' },
  { pattern: /\bseq\b/i, why: 'seq 不上界面' },
  { pattern: /\bresum(e|es|ed|ing)\b/i, why: 'resume → continue' },
  { pattern: /\bsession[ _-]?ids?\b/i, why: 'session id → 编号' },
]

// CollectValue 是一条词条值：path 记键路径（违规时报给实现者定位）。
interface CollectedValue {
  path: string
  text: string
}

// collectValues 递归收集对象/数组里的全部字符串值；输入不被改动（只读
// 遍历），输出全部新对象（不可变约定）。
function collectValues(node: unknown, path: string, out: CollectedValue[]): void {
  if (typeof node === 'string') {
    out.push({ path, text: node })
    return
  }
  if (Array.isArray(node)) {
    node.forEach((item, index) => collectValues(item, `${path}[${index}]`, out))
    return
  }
  if (node !== null && typeof node === 'object') {
    for (const [key, value] of Object.entries(node)) {
      collectValues(value, path === '' ? key : `${path}.${key}`, out)
    }
  }
}

function violationsOf(locale: unknown): string[] {
  const values: CollectedValue[] = []
  collectValues(locale, '', values)
  const offenders: string[] = []
  for (const entry of values) {
    for (const rule of FORBIDDEN) {
      if (rule.pattern.test(entry.text)) offenders.push(`${entry.path}: “${entry.text}” 违规（${rule.why}）`)
    }
  }
  return offenders
}

describe('主流程文案术语清零（票 18，spec 决策 27）', () => {
  it('防呆：两份词条都收集到足够多的值（结构变化时不能空跑）', () => {
    for (const locale of [zhCN, enUS]) {
      const values: CollectedValue[] = []
      collectValues(locale, '', values)
      expect(values.length).toBeGreaterThan(300)
    }
  })

  it('zh-CN 词条值不含术语词（对照表逐项）', () => {
    expect(violationsOf(zhCN)).toEqual([])
  })

  it('en-US 词条值不含术语词（access code / assistant 等白话）', () => {
    expect(violationsOf(enUS)).toEqual([])
  })

  // 票 58：模型/推理强度的文案在新文件（旧词条文件已到 800 行上限），
  // 守卫同样要扫——新词条不能成为术语漏网处。
  it('模型与推理强度文案（票 58 新文件）同样不含术语词', () => {
    const values: CollectedValue[] = []
    collectValues(zhCNModel, 'zh-CN.model', values)
    collectValues(enUSModel, 'en-US.model', values)
    expect(values.length).toBeGreaterThan(10)
    expect(violationsOf(zhCNModel)).toEqual([])
    expect(violationsOf(enUSModel)).toEqual([])
  })

  // 票 56/60/61/62：新文案各在独立文件里，守卫逐个模块扫——不让新文件成为
  // 术语漏网处。文件名随断言一起报出，方便定位到是哪张票的文案。
  const extraModules: ReadonlyArray<readonly [string, unknown]> = [
    ['zh-CN.end', zhCNEnd],
    ['en-US.end', enUSEnd],
    ['zh-CN.fullscreen', zhCNFullscreen],
    ['en-US.fullscreen', enUSFullscreen],
    ['zh-CN.process', zhCNProcess],
    ['en-US.process', enUSProcess],
    ['zh-CN.image', zhCNImage],
    ['en-US.image', enUSImage],
    ['zh-CN.follow', zhCNFollow],
    ['en-US.follow', enUSFollow],
    ['zh-CN.view', zhCNView],
    ['en-US.view', enUSView],
    ['zh-CN.interject', zhCNInterject],
    ['en-US.interject', enUSInterject],
    ['zh-CN.holdInterject', zhCNHoldInterject],
    ['en-US.holdInterject', enUSHoldInterject],
    ['zh-CN.conversation', zhCNConversation],
    ['en-US.conversation', enUSConversation],
    ['zh-CN.harnessMarks', zhCNHarnessMarks],
    ['en-US.harnessMarks', enUSHarnessMarks],
  ]

  it('分票文案模块（票 56/60/61/62/64 的新文件）同样不含术语词', () => {
    for (const [name, messages] of extraModules) {
      expect(violationsOf(messages), name).toEqual([])
    }
  })

  // 票 67 审查修复 5：英文撤销是祈使式、按钮名与实际一致、无未引用的词条。
  // 票 68：“看进展”入口与 noteNoFollow 已删。
  it('插话文案（票 67/68/73）：英文用词与按钮一致，已删的统一输入词条不存在', () => {
    const zh = (zhCNInterject as { chatInterject: Record<string, string> }).chatInterject
    const en = (enUSInterject as { chatInterject: Record<string, string> }).chatInterject
    expect(en.revoke).toBe('Revoke')
    expect('noteNoFollow' in zh).toBe(false)
    expect('noteNoFollow' in en).toBe(false)
    expect('takenOver' in zh).toBe(false)
    expect('takenOver' in en).toBe(false)
    for (const removed of ['placeholder', 'send', 'noteRunning', 'noteIdle', 'noteEnded', 'noteNoApproval']) {
      expect(removed in zh, `zh: 已删插话输入词条 ${removed}`).toBe(false)
      expect(removed in en, `en: 已删插话输入词条 ${removed}`).toBe(false)
    }
  })

  it('票 73：统一输入的路线文案在白话命名空间；已删的输入形态文案不存在', () => {
    const zhConv = (zhCNConversation as { chatConversation: Record<string, unknown> & { route: Record<string, string> } }).chatConversation
    const enConv = (enUSConversation as { chatConversation: Record<string, unknown> & { route: Record<string, string> } }).chatConversation
    expect('continueOnWeb' in zhConv).toBe(false)
    expect('continueOnWebPlaceholder' in zhConv).toBe(false)
    expect('continueOnWeb' in enConv).toBe(false)
    expect('continueOnWebPlaceholder' in enConv).toBe(false)
    expect(zhConv.route.webDirect).toBe('网页这边正在跑，已发过去')
    expect(zhConv.route.webResume).toBe('网页这边接着跑了')
    expect(enConv.route.webDirect).toBe('Sent to the running web conversation')
    expect(enConv.route.webResume).toBe('Continued on the web')
  })
})
