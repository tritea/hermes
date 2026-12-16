// 时间线纯函数用例（remote-agent 票 34 收敛 + 票 39 停止轮次，spec 决策
// 42/47）：turnEndOf 对成功/停止/带错误附言的系统行的判定；旧数据英文打断
// 标记的识别。组件层集成在 SessionChatPanel.spec。
import { describe, expect, it } from 'vitest'
import { isStoppedMarker, turnEndOf } from '@/components/chatTimeline'

describe('turnEndOf（票 34 收敛，票 39 停止轮次）', () => {
  it('成功行：收敛出耗时，stopped 为 false', () => {
    expect(turnEndOf('本轮结束（success，2 轮，耗时 12.7s）')).toEqual({
      duration: '12.7s',
      stopped: false,
    })
  })

  it('停止行：subtype 已停止 → stopped 为 true，耗时照常解析', () => {
    expect(turnEndOf('本轮结束（已停止，2 轮，耗时 12.7s）')).toEqual({
      duration: '12.7s',
      stopped: true,
    })
  })

  it('带错误附言的行不命中：错误信息保持完整可读（票 34 规则不变）', () => {
    expect(
      turnEndOf('本轮结束（error_during_execution，2 轮，耗时 12.7s）：[ ede_diagnostic] result_type=user'),
    ).toBeNull()
    expect(turnEndOf('本轮结束（error_max_turns，3 轮，耗时 12.0s）：跑到一半被截断')).toBeNull()
  })

  it('非轮末系统行返回 null', () => {
    expect(turnEndOf('本机安全策略已拒绝：Bash（deny 规则）')).toBeNull()
    expect(turnEndOf('会话已开始')).toBeNull()
    expect(turnEndOf('')).toBeNull()
  })
})

describe('isStoppedMarker（票 39 旧数据兼容）', () => {
  it('user 行正文恰为 CLI 英文标记 → 是', () => {
    expect(isStoppedMarker({ role: 'user', text: '[Request interrupted by user]' })).toBe(true)
  })

  it('其余一律不是：system 行、正文不同、真实用户输入', () => {
    expect(isStoppedMarker({ role: 'system', text: '[Request interrupted by user]' })).toBe(false)
    expect(isStoppedMarker({ role: 'user', text: '[Request interrupted by user] ' })).toBe(false)
    expect(isStoppedMarker({ role: 'user', text: '帮我看看这个报错' })).toBe(false)
  })
})
