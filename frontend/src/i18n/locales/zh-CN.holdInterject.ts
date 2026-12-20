// 票 70：收件箱挂起卡片、提醒详情与会话详情的留话入口改走插话后的文案。
// 单独成文件（旧词条文件已到 800 行上限）；由 i18n/index.ts 深合并进
// holdInterject 命名空间。用词按 GLOSSARY.md：远程助手、对话页；不出现
// “代理”等术语（plainLanguage.spec.ts 的白话守卫同样扫描）。
export default {
  holdInterject: {
    noAgent: '没有找到这台电脑对应的远程助手，暂时不能在这里留话',
    remoteRow: '这条对话由网页这边在跑，去对话页直接发消息即可',
    loading: '正在获取这条对话的最新情况…',
    loadFailed: '还没拿到这条对话的最新情况，请稍后再试',
  },
}