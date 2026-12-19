// 票 62：过程折叠的文案（过程组条、展开后的提示）。单独成文件是因为
// zh-CN.ts 已到 800 行上限；由 i18n/index.ts 深合并进 chatProcess 命名空间。
// 用词按 GLOSSARY.md：过程叙述、工具步骤。
export default {
  chatProcess: {
    // 过程组的条（组里带过程叙述时，票 62）：N 只数工具调用；只有步骤的
    // 组保持 sessions.chatStepsSummary 的“已执行 N 步”旧形态。
    bar: '过程 · 执行了 {n} 步 · {tools}',
    // 展开后的提示：组里按原顺序是这轮的经过（每句叙述与每一步）。
    expandedHint: '这轮工作的经过：',
  },
}
