// 组件测试的挂载辅助：装配真实的 vue-i18n（双语包）与 Vant 全量组件，
// 使断言可以用真实文案与 DOM 结构。
import { mount } from '@vue/test-utils'
import type { Component } from 'vue'
import { createI18n } from 'vue-i18n'
import vant from 'vant'
import zhCN from '@/i18n/locales/zh-CN'
import enUS from '@/i18n/locales/en-US'

export function mountWithApp(component: Component, options: Parameters<typeof mount>[1] = {}): ReturnType<typeof mount> {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh-CN',
    fallbackLocale: 'zh-CN',
    messages: { 'zh-CN': zhCN, 'en-US': enUS },
  })
  // global 按 key 合并：调用方追加的 components/stubs 不会挤掉内置的
  // i18n 与 Vant 插件（整个替换会让两者之一缺失）。
  const { global, ...rest } = options
  return mount(component, {
    ...rest,
    global: { plugins: [i18n, vant], ...(global ?? {}) },
  })
}
