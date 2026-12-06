// PWA 图标未读角标（票 P2-04）：把未读提醒数写进 app badge。
// 浏览器不支持（或调用失败）时静默——角标只是锦上添花，不影响页面。

export interface BadgeNavigator {
  setAppBadge?: (contents?: number) => Promise<void>
  clearAppBadge?: () => Promise<void>
}

// applyAppBadge 按未读数更新角标：大于 0 用 setAppBadge，0 用
// clearAppBadge。特性检测在函数内部完成，测试可传入替身。
export function applyAppBadge(count: number, nav: BadgeNavigator | undefined = globalThis.navigator as BadgeNavigator | undefined): void {
  if (!nav) return
  try {
    if (count > 0) {
      if (typeof nav.setAppBadge !== 'function') return
      void nav.setAppBadge(count).catch(() => undefined)
      return
    }
    if (typeof nav.clearAppBadge === 'function') {
      void nav.clearAppBadge().catch(() => undefined)
    }
  } catch {
    // 不支持或调用同步抛错：静默降级。
  }
}