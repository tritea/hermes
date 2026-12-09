// 历史页用例（P2-01）：筛选参数按表单编进查询、统计卡片与轮次近似
// 标注、导出按钮调用 CSV 下载、正文过期标注与分页。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import HistoryView from '@/views/HistoryView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import type { RequestSummary, TokenItem } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  listRequestsHistory: vi.fn(),
  getRequestStats: vi.fn(),
  exportRequestsCSV: vi.fn(),
  listTokens: vi.fn(),
  listRequests: vi.fn(),
  listNotices: vi.fn(),
}))

const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestStats = vi.mocked(endpoints.getRequestStats)
const exportRequestsCSV = vi.mocked(endpoints.exportRequestsCSV)
const listTokens = vi.mocked(endpoints.listTokens)

const RouterLinkStub = { template: '<a><slot /></a>' }

function summaryRow(overrides: Partial<RequestSummary> = {}): RequestSummary {
  return {
    id: 'r1',
    kind: 'permission',
    status: 'approved',
    tool_name: 'Bash',
    summary: 'npm test',
    created_at: '2026-01-01T00:00:00Z',
    session: { id: 's1', project_name: 'hermes', cwd: '/x/hermes', state: 'waiting', title: '', short_key: 'c3d4', sub_agent: false },
    token: { id: 't1', name: '工作笔记本' },
    wait_until: null,
    seconds_left: 0,
    ...overrides,
  }
}

function statsPayload() {
  return {
    total: 12,
    pending: 2,
    decided: 10,
    by_status: { approved: 8, denied: 2 },
    by_decision_type: { allow: 8, deny: 2 },
    by_decision_via: { web: 10 },
    avg_wait_seconds: 42.4,
    median_wait_seconds: 30,
    wait_samples: 10,
    timeout_count: 3,
    timeout_rate: 0.25,
    local_handled_count: 2,
    local_handled_rate: 0.1666,
    risk_count: 1,
    risk_rate: 0.0833,
    by_token: [
      { key: '工作笔记本', count: 9 },
      { key: '家里台式机', count: 3 },
    ],
    by_project: [{ key: 'hermes', count: 12 }],
    by_tool: [{ key: 'Bash', count: 11 }],
    turn_count: 34,
    turn_count_approx: true,
  }
}

function tokenRow(id: string, name: string): TokenItem {
  return {
    id,
    name,
    public_id: `pub-${id}`,
    purpose: 'hooks',
    created_at: '2026-01-01T00:00:00Z',
    last_used_at: null,
    revoked_at: null,
    watch_mode: false,
    event_policy: {
      'permission-request': true,
      stop: true,
      'user-prompt-submit': true,
      'session-end': true,
    },
    stop_hold_seconds: 60,
  }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function mountHistory(): VueWrapper {
  return mountWithApp(HistoryView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  listRequestsHistory.mockReset()
  getRequestStats.mockReset()
  exportRequestsCSV.mockReset()
  listTokens.mockReset()
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestStats.mockResolvedValue(statsPayload())
  exportRequestsCSV.mockResolvedValue(undefined)
  listTokens.mockResolvedValue([tokenRow('t1', '工作笔记本'), tokenRow('t2', '家里台式机')])
})

describe('HistoryView 统计区', () => {
  it('统计卡片给出总数、平均等待、超时率、本地先处理率与近似轮次', async () => {
    const wrapper = mountHistory()
    await flush()

    expect(wrapper.find('[data-testid="history-stat-total"]').text()).toContain('12')
    expect(wrapper.find('[data-testid="history-stat-wait"]').text()).toContain('42s')
    expect(wrapper.find('[data-testid="history-stat-timeout"]').text()).toContain('25%')
    expect(wrapper.find('[data-testid="history-stat-local"]').text()).toContain('17%')
    const turn = wrapper.find('[data-testid="history-stat-turn"]')
    expect(turn.text()).toContain('34')
    expect(turn.text()).toContain('按 Stop 事件计数')
    // 分布小表：按接入。
    const dist = wrapper.find('[data-testid="history-distributions"]')
    expect(dist.text()).toContain('工作笔记本')
    expect(dist.text()).toContain('家里台式机')
  })

  it('统计加载失败时区块显示空态，不挡历史列表', async () => {
    getRequestStats.mockRejectedValue(new Error('boom'))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()], total: 1 })
    const wrapper = mountHistory()
    await flush()

    expect(wrapper.find('[data-testid="history-stats"]').text()).toContain('统计还没有加载出来')
    expect(wrapper.findAll('[data-testid="history-row"]')).toHaveLength(1)
  })
})

describe('HistoryView 筛选与列表', () => {
  it('默认查已结束（done），点查询把表单编成查询参数', async () => {
    const wrapper = mountHistory()
    await flush()
    expect(listRequestsHistory).toHaveBeenLastCalledWith(expect.objectContaining({ status: 'done', page: 1, limit: 20 }))

    await wrapper.find('[data-testid="history-filter-status"]').setValue('all')
    await wrapper.find('[data-testid="history-filter-kind"]').setValue('question')
    await wrapper.find('[data-testid="history-filter-token"]').setValue('t2')
    await wrapper.find('[data-testid="history-filter-via"]').setValue('api')
    await wrapper.find('[data-testid="history-filter-tool"]').setValue('Git')
    await wrapper.find('[data-testid="history-filter-q"]').setValue('push')
    await wrapper.find('[data-testid="history-filter-risk"]').setValue(true)
    await wrapper.find('[data-testid="history-filter-submit"]').trigger('click')
    await flush()

    expect(listRequestsHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({
        status: 'all',
        kind: 'question',
        token_id: 't2',
        decision_via: 'api',
        tool_name: 'Git',
        q: 'push',
        risk: true,
        page: 1,
      }),
    )
  })

  it('重置回到默认已结束并清空全部条件', async () => {
    const wrapper = mountHistory()
    await flush()
    await wrapper.find('[data-testid="history-filter-kind"]').setValue('plan')
    await wrapper.find('[data-testid="history-filter-submit"]').trigger('click')
    await flush()
    await wrapper.find('[data-testid="history-filter-reset"]').trigger('click')
    await flush()
    expect(listRequestsHistory).toHaveBeenLastCalledWith(
      expect.objectContaining({ status: 'done', kind: undefined, risk: undefined }),
    )
  })

  it('正文过期的行如实标注“正文已过期清除”', async () => {
    listRequestsHistory.mockResolvedValue({
      items: [summaryRow({ id: 'r1', content_available: true }), summaryRow({ id: 'r2', content_available: false })],
      total: 2,
    })
    const wrapper = mountHistory()
    await flush()

    const rows = wrapper.findAll('[data-testid="history-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.find('[data-testid="history-row-expired"]').exists()).toBe(false)
    expect(rows[1]?.find('[data-testid="history-row-expired"]').text()).toBe('正文已过期清除')
  })
})

describe('HistoryView 导出与分页', () => {
  it('导出按钮按当前筛选下载 CSV', async () => {
    const wrapper = mountHistory()
    await flush()
    await wrapper.find('[data-testid="history-filter-status"]').setValue('all')
    await wrapper.find('[data-testid="history-export"]').trigger('click')
    await flush()
    expect(exportRequestsCSV).toHaveBeenCalledWith(expect.objectContaining({ status: 'all', page: 1 }))
  })

  it('有多页时渲染分页，翻页带新页码查询', async () => {
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()], total: 45 })
    const wrapper = mountHistory()
    await flush()

    const pagination = wrapper.find('[data-testid="history-pagination"]')
    expect(pagination.exists()).toBe(true)
    // 点击页码“2”的页项：45 条 / 每页 20 → 共 3 页。
    // Vant 的页码点击处理器在 li 内部的 button 上。
    const pageTwo = pagination.findAll('.van-pagination__item button').find((n) => n.text() === '2')
    if (pageTwo === undefined) throw new Error('页码 2 必须渲染（45 条 / 每页 20 共 3 页）')
    await pageTwo.trigger('click')
    await flush()
    expect(listRequestsHistory).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2 }))
  })

  it('没有数据时显示空态', async () => {
    listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
    const wrapper = mountHistory()
    await flush()
    expect(wrapper.find('[data-testid="history-empty"]').exists()).toBe(true)
  })
})
