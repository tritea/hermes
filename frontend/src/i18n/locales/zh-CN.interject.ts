// 票 67：插话——留给电脑上的对话，一轮结束时送达（规划 §1.6）。单独成
// 文件是因为 zh-CN.ts 已到 800 行上限；由 i18n/index.ts 深合并进
// chatInterject 命名空间。用词按 GLOSSARY.md：插话、指令、跟随、远程助手、
// 允许的文件夹；不出现“代理/白名单/分叉/Token”等术语（白话守卫）。
export default {
  chatInterject: {
    placeholder: '留一句话给电脑上的对话',
    send: '留话',
    noteRunning: '电脑上这一轮正在跑，结束时带给它；进行中的一轮插不进',
    noteIdle: '电脑上的对话现在是空闲的，这句话要等它下次跑完一轮才会带到',
    noteEnded: '电脑上的这个会话已经关了，再打开它跑完一轮才会带到',
    noteOffline: '电脑上的远程助手不在线，恢复后才能留话',
    noteNoFollow: '还没看进展：点“看进展”后，电脑上的最新内容会显示在这里',
    queued: '留给电脑上的对话，一轮结束时送达',
    deliveredTurnEnd: '已送达：电脑上的对话接着做了',
    deliveredFollowup: '已送达：电脑上的对话按这句话继续了',
    cancelled: '已撤销',
    expired: '没等到电脑上的对话，已过期',
    revoke: '撤销',
    noHook: '这台电脑还没装 Hermes 的 hook，留的话送不到电脑上的对话；装好以后这里会有输入框',
    holdWaiting: '电脑上的对话在等你回话，还剩 {seconds} 秒',
    endHold: '结束等待',
    holdEnded: '这次的等待已经结束',
    failed: '没留上，请稍后再试',
  },
}
