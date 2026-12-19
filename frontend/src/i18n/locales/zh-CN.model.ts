// 票 58：可选模型与推理强度的文案。单独成文件是因为 zh-CN.ts 已到 800
// 行上限；由 i18n/index.ts 深合并进 chatModel 命名空间，sessions 段只覆盖
// 新增的拒绝原因。用词按 GLOSSARY.md：模型、推理强度、远程助手。
export default {
  chatModel: {
    model: '模型',
    effort: '推理强度',
    defaultModel: '默认',
    defaultEffort: '默认（不指定）',
    effort_low: '低',
    effort_medium: '中',
    effort_high: '高',
    effort_max: '最高',
    nextTurn: '下一轮生效',
    switchTitle: '切换模型',
    switching: '正在切换…',
    switchFailed: '切换没成功，请重试',
    offline: '远程助手不在线，暂时不能切换',
    paused: '远程助手已暂停',
    // 老远程助手不认识切换指令（unknown_frame）：提示升级，不当作错误弹窗。
    outdated: '请先更新这台电脑上的远程助手，再切换模型',
  },
  sessions: {
    // 代理侧拒绝词汇新增的唯一一键（票 58）：行的取值在电脑改配置后失效。
    chatReject_model_not_allowed: '这台电脑现在不能用这个模型，请在对话头部换一个',
  },
} as const