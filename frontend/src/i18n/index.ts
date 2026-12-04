// vue-i18n 装配：zh-CN 默认（api.md/GLOSSARY 的文案基准），en-US 备选；
// 语言选择持久化在 localStorage。legacy:false 用组合式 API。
import { createI18n } from 'vue-i18n'
import zhCN from '@/i18n/locales/zh-CN'
import enUS from '@/i18n/locales/en-US'

export type Locale = 'zh-CN' | 'en-US'
export const locales: Locale[] = ['zh-CN', 'en-US']
const localeKey = 'hermes.locale'

function storedLocale(): Locale {
  const raw = window.localStorage.getItem(localeKey)
  return raw === 'en-US' ? 'en-US' : 'zh-CN'
}

export function createAppI18n(): ReturnType<typeof createI18n> {
  return createI18n({
    legacy: false,
    locale: storedLocale(),
    fallbackLocale: 'zh-CN',
    messages: { 'zh-CN': zhCN, 'en-US': enUS },
  })
}

// persistLocale 把语言选择写入 localStorage；设置 locale ref 后调用，
// 返回实际生效的语言。
export function persistLocale(locale: Locale): Locale {
  window.localStorage.setItem(localeKey, locale)
  return locale
}
