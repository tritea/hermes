// 提醒的类型映射（票 P2-02）：turn_failed 红、permission_prompt_seen
// 琥珀；turn_finished 与未知 kind 保持服务端标题与正文原样。收件箱行
// （NoticeRow）与提醒详情页共用同一份映射，避免两处文案漂移（票 04
// 从 InboxView 抽出）。
export type NoticeTone = 'failed' | 'prompt' | 'plain'

export interface NoticeKindView {
  icon: string
  tone: NoticeTone
  title: string
  body: string
}

// Translate 是这里用到的 vue-i18n 最小接口：按 key 取文案。
type Translate = (key: string) => string

// noticeViewOf 按条目类型给出图标、色调与标题文案。
export function noticeViewOf(item: { kind: string; title: string; body: string }, t: Translate): NoticeKindView {
  if (item.kind === 'turn_failed') {
    return {
      icon: 'close',
      tone: 'failed',
      title: t('inbox.noticeTurnFailedTitle'),
      body: item.body !== '' ? item.body : t('inbox.noticeTurnFailedBody'),
    }
  }
  if (item.kind === 'permission_prompt_seen') {
    return {
      icon: 'bell',
      tone: 'prompt',
      title: t('inbox.noticePermissionTitle'),
      body: t('inbox.noticePermissionBody'),
    }
  }
  return { icon: '', tone: 'plain', title: item.title !== '' ? item.title : t('inbox.notices'), body: item.body }
}
