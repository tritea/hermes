// 票 76：CLI 注入标签收敛行的文案（IDE 打开/选中、命令与命令输出、系统
// 提示计数）。单独成文件是因为 zh-CN.ts 已到 800 行上限；由 i18n/index.ts
// 深合并进 chatHarnessMarks 命名空间。单行文案是收敛视图，原文都在展开区。
export default {
  chatHarnessMarks: {
    // IDE 打开文件：file 是从注入标签里提取的路径；提不出时组件层回退
    // 截断原文一行，不走这里。
    ideOpened: '在 IDE 打开了 {file}',
    // IDE 选中：brief 是“文件名:起-止行”；提不出时用下一句省略简报的。
    ideSelected: '在 IDE 选中了 {brief}',
    ideSelectedPlain: '在 IDE 选中了一段内容',
    // 兜底（审查轻5）：标注段拼不出任何原料（如空标签）时的小字行。
    ideGeneric: 'IDE 上下文',
    // 命令与命令输出：command 是“/cmd args”或旧版裸命令；带相邻输出段时
    // 用带“· 输出”的那句，只有输出段没有命令时退“命令输出”。
    commandRun: '运行 {command}',
    commandRunOutput: '运行 {command} · 输出',
    commandOutput: '命令输出',
    // 系统提示注记（system-reminder / task-notification / Caveat 行 /
    // local-command-caveat 标签）合并计数：n 是段数，展开区逐段看原文；
    // 复数两份同形（zh 无单复数变化，审查轻4）。
    reminders: '系统提示 {n} 段 | 系统提示 {n} 段',
  },
}
