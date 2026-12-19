// 票 61：全屏按钮的文案（全局入口、环境不支持时的说明）。单独成文件是
// 因为 zh-CN.ts 已到 800 行上限；由 i18n/index.ts 深合并进 chatFullscreen
// 命名空间。既有的 chatSidebar.fullscreen / exitFullscreen 两个键照用。
export default {
  chatFullscreen: {
    // 环境不支持时的点击说明（票 61：按钮不再隐藏，点了要有下文）。
    unsupported: '这个浏览器不支持全屏：换 Chrome 打开，或添加到主屏幕使用。',
  },
}
