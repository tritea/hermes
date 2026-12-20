// 挂起横幅用例（票 67）：倒计时每秒走一格、到点转“这次的等待已经结束”
// 并收起按钮、点击发出 end、在途（ending）禁用。
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import ChatStopHoldBanner from '@/components/ChatStopHoldBanner.vue'
import { mountWithApp } from '@/test-utils/mount'

function mountBanner(until: string, ending = false): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatStopHoldBanner, { props: { until, ending } })
}

// 边界：挂起还剩 30 秒的时刻。
const NOW = Date.parse('2026-12-20T10:00:00Z')
const UNTIL = '2026-12-20T10:00:30Z'

afterEach(() => {
  vi.useRealTimers()
})

describe('ChatStopHoldBanner（票 67）', () => {
  it('倒计时显示“还剩 N 秒”并每秒走一格（tabular 小字）', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(NOW)
    const wrapper = mountBanner(UNTIL)
    // 票 67 审查修复 5：读屏可播报（状态变化——倒计时结束、等待结束）。
    expect(wrapper.find('[data-testid="stop-hold-banner"]').attributes('role')).toBe('status')
    const countdown = wrapper.find('[data-testid="stop-hold-countdown"]')
    expect(countdown.exists()).toBe(true)
    expect(countdown.text()).toBe('电脑上的对话在等你回话，还剩 30 秒')

    vi.advanceTimersByTime(2500)
    await nextTick() // 走格后 Vue 的重渲染在微任务里排空
    expect(wrapper.find('[data-testid="stop-hold-countdown"]').text()).toBe('电脑上的对话在等你回话，还剩 28 秒')
    expect(wrapper.find('[data-testid="stop-hold-end"]').exists()).toBe(true)
  })

  it('到点转“这次的等待已经结束”，按钮收起，不再发 end', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(Date.parse('2026-12-20T10:00:31Z'))
    const wrapper = mountBanner(UNTIL)
    expect(wrapper.find('[data-testid="stop-hold-countdown"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="stop-hold-ended"]').text()).toBe('这次的等待已经结束')
    expect(wrapper.find('[data-testid="stop-hold-end"]').exists()).toBe(false)
    await wrapper.find('[data-testid="stop-hold-banner"]').trigger('click')
    expect(wrapper.emitted('end')).toBeUndefined()
  })

  it('点击“结束等待”发出 end；在途（ending）禁用不再发', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(NOW)
    const wrapper = mountBanner(UNTIL)
    await wrapper.find('[data-testid="stop-hold-end"]').trigger('click')
    expect(wrapper.emitted('end')).toHaveLength(1)

    const busy = mountBanner(UNTIL, true)
    const button = busy.find('[data-testid="stop-hold-end"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(busy.emitted('end')).toBeUndefined()
  })

  it('until 解析失败按已结束收（不显示猜测的倒计时）', () => {
    vi.useFakeTimers()
    vi.setSystemTime(NOW)
    const wrapper = mountBanner('不是时间')
    expect(wrapper.find('[data-testid="stop-hold-ended"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="stop-hold-end"]').exists()).toBe(false)
  })
})
