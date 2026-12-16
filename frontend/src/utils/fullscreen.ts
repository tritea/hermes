// 竖屏全屏（remote-agent 票 45，spec 决策 51）：标题栏的全屏按钮在支持
// Fullscreen API 的环境切换全屏；iOS Safari 不支持（document.fullscreen-
// Enabled 缺省为假）时按钮整个隐藏，不摆一个点了没反应的控件。
// 判定在调用时读 document，不在模块加载期缓存——测试替换能力后立即生效。

// isFullscreenSupported 报告当前环境能否用 Fullscreen API 让页面全屏。
export function isFullscreenSupported(): boolean {
  if (typeof document === 'undefined') return false
  return document.fullscreenEnabled === true && typeof document.documentElement.requestFullscreen === 'function'
}

// toggleFullscreen 在全屏与窗口间切换：已全屏则退出，否则请求整页全屏。
// 浏览器拒绝（权限/用户手势缺失）时静默——按钮是增强，抛错没有可做的
// 事；调用方不需要区分“拒绝”与“切换成功”。
export async function toggleFullscreen(): Promise<void> {
  if (typeof document === 'undefined') return
  try {
    if (document.fullscreenElement !== null && document.fullscreenElement !== undefined) {
      await document.exitFullscreen()
      return
    }
    if (typeof document.documentElement.requestFullscreen !== 'function') return
    await document.documentElement.requestFullscreen()
  } catch {
    // 增强动作：浏览器拒绝全屏不是错误状态，不需要提示。
  }
}