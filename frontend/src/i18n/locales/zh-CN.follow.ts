// 票 64：跟随状态行的文案（对话区顶部的“电脑上的窗口有更新”一行字，
// GLOSSARY 的跟随）。单独成文件是因为 zh-CN.ts 已到 800 行上限；由
// i18n/index.ts 深合并进 chatFollow 命名空间。用词按 GLOSSARY.md：
// 跟随、本机窗口写入。
export default {
  chatFollow: {
    justNow: '电脑上的窗口：刚刚有更新',
    minutesAgo: '电脑上的窗口：{n} 分钟前有更新',
    hoursAgo: '电脑上的窗口：{n} 小时前有更新',
  },
}
