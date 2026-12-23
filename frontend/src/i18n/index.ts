// vue-i18n 装配：zh-CN 默认（api.md/GLOSSARY 的文案基准），en-US 备选；
// 语言选择持久化在 localStorage。legacy:false 用组合式 API。
import { createI18n } from 'vue-i18n'
import zhCN from '@/i18n/locales/zh-CN'
import enUS from '@/i18n/locales/en-US'
import zhCNModel from '@/i18n/locales/zh-CN.model'
import enUSModel from '@/i18n/locales/en-US.model'
import zhCNEnd from '@/i18n/locales/zh-CN.end'
import enUSEnd from '@/i18n/locales/en-US.end'
import zhCNFullscreen from '@/i18n/locales/zh-CN.fullscreen'
import enUSFullscreen from '@/i18n/locales/en-US.fullscreen'
import zhCNProcess from '@/i18n/locales/zh-CN.process'
import enUSProcess from '@/i18n/locales/en-US.process'
import zhCNImage from '@/i18n/locales/zh-CN.image'
import enUSImage from '@/i18n/locales/en-US.image'
import zhCNFollow from '@/i18n/locales/zh-CN.follow'
import enUSFollow from '@/i18n/locales/en-US.follow'
import zhCNView from '@/i18n/locales/zh-CN.view'
import enUSView from '@/i18n/locales/en-US.view'
import zhCNInterject from '@/i18n/locales/zh-CN.interject'
import enUSInterject from '@/i18n/locales/en-US.interject'
import zhCNHoldInterject from '@/i18n/locales/zh-CN.holdInterject'
import enUSHoldInterject from '@/i18n/locales/en-US.holdInterject'
import zhCNConversation from '@/i18n/locales/zh-CN.conversation'
import enUSConversation from '@/i18n/locales/en-US.conversation'
import zhCNHarnessMarks from '@/i18n/locales/zh-CN.harnessMarks'
import enUSHarnessMarks from '@/i18n/locales/en-US.harnessMarks'

export type Locale = 'zh-CN' | 'en-US'
export const locales: Locale[] = ['zh-CN', 'en-US']
const localeKey = 'hermes.locale'

// mergeLocale 深合并一层命名空间：分票的文案模块（票 58 起）在新文件里，
// 只覆盖新增的键，旧词条文件的键保持不变（不可变：两份输入都不被改动）。
function mergeLocale(base: Record<string, unknown>, extra: Record<string, unknown>): Record<string, unknown> {
  const merged: Record<string, unknown> = { ...base }
  for (const [namespace, value] of Object.entries(extra)) {
    const previous = merged[namespace]
    const bothObjects =
      value !== null &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      previous !== null &&
      typeof previous === 'object' &&
      !Array.isArray(previous)
    merged[namespace] = bothObjects
      ? { ...(previous as Record<string, unknown>), ...(value as Record<string, unknown>) }
      : value
  }
  return merged
}

// localeMessages 是装配后的双语包：i18n/index 与测试挂载辅助共用同一份，
// 避免测试里漏掉新命名空间。
// 类型收窄到 vue-i18n 认识的“命名空间 → 键 → 文案”形态（合并结果的形状
// 是运行时构造的，无法用精确字面量类型表达）。
// extraModules 是分票的文案模块：旧词条文件（zh-CN.ts / en-US.ts）已到
// 800 行上限，此后的新文案各归各的文件，按数组顺序依次深合并，每张票只
// 写自己新增的键。两个语言列表的顺序必须一致。
const zhCNExtras: readonly Record<string, unknown>[] = [
  zhCNModel,
  zhCNEnd,
  zhCNFullscreen,
  zhCNProcess,
  zhCNImage,
  zhCNFollow,
  zhCNView,
  zhCNInterject,
  zhCNHoldInterject,
  zhCNConversation,
  zhCNHarnessMarks,
] as unknown as Record<string, unknown>[]
const enUSExtras: readonly Record<string, unknown>[] = [
  enUSModel,
  enUSEnd,
  enUSFullscreen,
  enUSProcess,
  enUSImage,
  enUSFollow,
  enUSView,
  enUSInterject,
  enUSHoldInterject,
  enUSConversation,
  enUSHarnessMarks,
] as unknown as Record<string, unknown>[]

export const localeMessages = {
  'zh-CN': zhCNExtras.reduce(mergeLocale, zhCN as unknown as Record<string, unknown>),
  'en-US': enUSExtras.reduce(mergeLocale, enUS as unknown as Record<string, unknown>),
} as unknown as Record<Locale, Record<string, Record<string, string>>>

function storedLocale(): Locale {
  const raw = window.localStorage.getItem(localeKey)
  return raw === 'en-US' ? 'en-US' : 'zh-CN'
}

export function createAppI18n(): ReturnType<typeof createI18n> {
  return createI18n({
    legacy: false,
    locale: storedLocale(),
    fallbackLocale: 'zh-CN',
    messages: localeMessages,
  })
}

// persistLocale 把语言选择写入 localStorage；设置 locale ref 后调用，
// 返回实际生效的语言。
export function persistLocale(locale: Locale): Locale {
  window.localStorage.setItem(localeKey, locale)
  return locale
}
