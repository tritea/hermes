// 票 68：统一对话的文案（规划 §2.6，命名空间 chatConversation）——状态词
// 四种、离线说明、在电脑上继续、复制一份继续、没有可用助手、只在电脑上；
// 票 73 加统一发话 route 的消息级标注（网页路径）。单独成文件（旧词条文件
// 已到 800 行上限）；由 i18n/index.ts 深合并。用词按票末“用户确认”：远程
// 助手、允许范围、留话；不出现“代理/白名单/分叉/Token”等术语（白话守卫同样扫描）。
export default {
  chatConversation: {
    state: {
      localRunning: '电脑上在跑',
      localWaiting: '电脑上在等你回话',
      webRunning: '网页上在跑',
      none: '没在跑',
    },
    stateOfflineNote: '电脑上的远程助手不在线，恢复后才能在网页上继续或留话',
    // 票 73：统一发话回应 route 的消息级标注（网页路径；指令路径复用 chatInterject 文案）。
    route: {
      webDirect: '网页这边正在跑，已发过去',
      webResume: '网页这边接着跑了',
    },
    continueOnComputer: '在电脑上继续',
    continueOnComputerWarn: '会先结束网页这边的进程，之后在电脑上重新打开这条对话即可继续。',
    continueOnComputerDone: '网页这边已结束；在电脑上重新打开这条对话即可继续',
    fork: '复制一份继续',
    noAgent: '这个目录不在任何远程助手的允许范围内，不能在网页上继续',
    onlyComputer: '只在电脑上',
    staleScanNote: '电脑上的远程助手不在线，显示的是上次扫描的结果',
  },
}