// 票 65：不接管就能看——“看进展”入口与只读跟随页的文案（规划 §1.7）。
// 单独成文件是因为 zh-CN.ts 已到 800 行上限；由 i18n/index.ts 深合并进
// chatView 命名空间。用词按 GLOSSARY.md：看进展、远程助手、允许的文件夹。
export default {
  chatView: {
    action: '看进展',
    actionHint: '只读：看电脑上的最新内容，不起进程',
    offlineHint: '电脑上的远程助手不在线，暂时看不到完整内容；恢复在线后会自动补齐',
    viewNote: '这里显示的是电脑上这条对话的最新内容；要接着聊，请在电脑上继续',
    approvalNote: '审批卡照旧显示，可以在这里同意或拒绝',
    ambiguous: '有几台远程助手都能看到这个文件夹，无法确定该由哪一台来读',
    noAgent: '还没有远程助手',
    failed: '看不到进展，请稍后再试',
  },
}