// 票 56：实时图片的文案（占位状态、全屏看图）。单独成文件是因为 zh-CN.ts
// 已到 800 行上限；由 i18n/index.ts 深合并进 chatImage 命名空间。用词按
// GLOSSARY.md：实时图片、远程助手。
export default {
  chatImage: {
    // 图片气泡（占位框与预览图）。
    alt: '图片',
    loading: '图片加载中…',
    // 占位状态（ADR-0015：离线看不到是刻意的取舍，说明如实写）。
    offline: '远程助手不在线，图片暂不可看',
    gone: '这张图已不在电脑上',
    failed: '图片暂时取不过来',
    retry: '重新加载',
    // 全屏看图。
    expand: '看大图',
    close: '关闭',
    originalLoading: '正在取原图…',
    originalFailed: '原图暂时取不过来',
  },
}
