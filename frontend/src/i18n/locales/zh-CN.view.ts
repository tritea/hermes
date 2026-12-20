// 票 65：跟随页的失败提示；票 68 去掉“看进展”入口与其说明，只保留失败
// 兜底（跟随行自动建立/续开仍可能失败）。单独成文件是因为 zh-CN.ts 已到
// 800 行上限；由 i18n/index.ts 深合并进 chatView 命名空间。
export default {
  chatView: {
    failed: '看不到进展，请稍后再试',
  },
}
