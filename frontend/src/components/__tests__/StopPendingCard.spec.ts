// 收件箱挂起卡片用例（票 70）：卡片与默认说明；发送调 hold.send；离线时
// 禁用并出 noteOffline；结束等待仍调 endNoticeHold。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import StopPendingCard from '@/components/StopPendingCard.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { NoticesEntry } from '@/stores/notices'

interface HoldStub {
  noteKey: Ref<string>
  disabled: Ref<boolean>
  sending: Ref<boolean>
  available: Ref<boolean>
  send: ReturnType<typeof vi.fn>
}

const holdStub = vi.hoisted(() => ({ current: null as HoldStub | null }))

vi.mock('@/notices/useHoldInterject', () => ({
  useHoldInterject: () => holdStub.current,
}))

const endNoticeHoldMock = vi.hoisted(() => vi.fn())
vi.mock('@/api/endpoints', () => ({ endNoticeHold: endNoticeHoldMock }))

function itemRow(overrides: Partial<NoticesEntry> = {}): NoticesEntry {
  return {
    id: 'n-1',
    kind: 'turn_finished',
    title: 'hermes',
    body: '第一轮的输出',
    readAt: null,
    createdAt: new Date().toISOString(),
    sessionId: 's-1',
    session: null,
    holdEndedAt: null,
    seq: -1,
    ...overrides,
  }
}

async function flush(): Promise<void> {
  await nextTick()
  await new Promise((resolve) => setTimeout(resolve, 0))
  await nextTick()
}

function mountCard(item: NoticesEntry = itemRow()): ReturnType<typeof mountWithApp> {
  return mountWithApp(StopPendingCard, { props: { item } })
}

beforeEach(() => {
  holdStub.current = {
    noteKey: ref(''),
    disabled: ref(false),
    sending: ref(false),
    available: ref(true),
    send: vi.fn(async () => true),
  }
  endNoticeHoldMock.mockReset()
  endNoticeHoldMock.mockResolvedValue(undefined)
})

describe('StopPendingCard（票 70）', () => {
  it('出卡片与默认说明', () => {
    const wrapper = mountCard()
    expect(wrapper.find('[data-testid="stop-pending"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="stop-pending-note"]').text()).toBe(
      '仅在值守等待窗口内有效；窗口结束后指令会在下一次轮次送达。',
    )
  })

  it('点发送调 hold.send（正文已去首尾空白），成功后清空草稿并提示已发送', async () => {
    const wrapper = mountCard()
    await wrapper.find('[data-testid="stop-pending-input"] textarea').setValue('  把剩下的测试跑完  ')
    await wrapper.find('[data-testid="stop-pending-send"]').trigger('click')
    await flush()
    expect(holdStub.current!.send).toHaveBeenCalledWith('把剩下的测试跑完')
    expect((wrapper.find('[data-testid="stop-pending-input"] textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(document.querySelector('.van-toast')?.textContent).toContain('已发送，Claude 会继续')
  })

  it('离线时按钮禁用、说明为 noteOffline', async () => {
    holdStub.current!.noteKey = ref('chatInterject.noteOffline')
    holdStub.current!.disabled = ref(true)
    const wrapper = mountCard()
    await wrapper.find('[data-testid="stop-pending-input"] textarea').setValue('一句话')
    expect(wrapper.find('[data-testid="stop-pending-send"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="stop-pending-note"]').text()).toBe('电脑上的远程助手不在线，恢复后才能留话')
  })

  it('发送失败时保留草稿（hold.send 返回 false）', async () => {
    holdStub.current!.send = vi.fn(async () => false)
    const wrapper = mountCard()
    await wrapper.find('[data-testid="stop-pending-input"] textarea').setValue('把剩下的测试跑完')
    await wrapper.find('[data-testid="stop-pending-send"]').trigger('click')
    await flush()
    expect(holdStub.current!.send).toHaveBeenCalledWith('把剩下的测试跑完')
    expect((wrapper.find('[data-testid="stop-pending-input"] textarea').element as HTMLTextAreaElement).value).toBe(
      '把剩下的测试跑完',
    )
  })

  it('点结束等待仍调 endNoticeHold(item.id)', async () => {
    const wrapper = mountCard(itemRow({ id: 'n-9' }))
    await wrapper.find('[data-testid="stop-pending-end"]').trigger('click')
    await flush()
    expect(endNoticeHoldMock).toHaveBeenCalledWith('n-9')
  })
})