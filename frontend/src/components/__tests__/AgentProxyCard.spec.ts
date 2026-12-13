// L1 代理卡片用例（remote-agent 票 17，spec 决策 26）：/sessions 页钻取式
// 入口的第一级。卡片承载代理名（display 回退 agent_id）、在线/离线徽标、
// 运行中数（票 16 口径，服务端只数 running）、白名单根数与根目录末段预览
// （最多 3 个，超出折叠成 +N，完整路径在 title 提示）；在线卡可点进 L2，
// 离线卡禁用（点了不出发事件）。
//
// 契约（给实现者的 testid 清单）：
//   [data-testid="agent-proxy-row"]          卡片根元素（button；离线禁用）
//   [data-testid="proxy-card-name"]          代理名（name 缺省回退 agent_id）
//   [data-testid="agent-proxy-state"]        在线/离线徽标（agentPanel.online/offline）
//   [data-testid="agent-proxy-sessions"]     运行中数（agentPanel.runningSessions）
//   [data-testid="proxy-card-folder-count"]  白名单根数（agentPanel.folderCount）
//   [data-testid="agent-proxy-folders"]      根目录末段预览容器（title=完整路径）
//   [data-testid="proxy-card-more"]          溢出 +N 徽标（>3 个根才渲染）
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AgentProxyCard from '@/components/AgentProxyCard.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { VueWrapper } from '@vue/test-utils'
import type { AgentProxy } from '@/api/schema'

function card(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'ag-1',
    name: '工作机',
    online: true,
    folders: ['/x/hermes', '/y/blog'],
    running_sessions: 2,
    ...overrides,
  }
}

function mountCard(proxy: AgentProxy): VueWrapper {
  return mountWithApp(AgentProxyCard, {
    props: { proxy },
  }) as VueWrapper
}

beforeEach(() => {
  document.body.innerHTML = ''
})

describe('AgentProxyCard（票 17，spec 决策 26）', () => {
  it('卡片齐全：代理名、在线徽标、运行中数、白名单根数与末段预览（title 全路径）', () => {
    const wrapper = mountCard(card({ folders: ['/x/hermes', '/y/blog'] }))
    expect(wrapper.find('[data-testid="proxy-card-name"]').text()).toBe('工作机')
    expect(wrapper.find('[data-testid="agent-proxy-state"]').text()).toBe('在线')
    expect(wrapper.find('[data-testid="agent-proxy-sessions"]').text()).toBe('2 个工作中')
    expect(wrapper.find('[data-testid="proxy-card-folder-count"]').text()).toBe('2 个允许的文件夹')
    const chips = wrapper.findAll('[data-testid="agent-proxy-folders"] .proxy-card__folder')
    expect(chips.map((chip) => chip.text())).toEqual(['hermes', 'blog'])
    expect(chips[0]!.attributes('title')).toBe('/x/hermes')
  })

  it('name 缺省回退 agent_id（public_id 本身够认）', () => {
    const wrapper = mountCard(card({ name: '', agent_id: 'ag-9' }))
    expect(wrapper.find('[data-testid="proxy-card-name"]').text()).toBe('ag-9')
  })

  it('根目录预览最多 3 个，超出折叠成 +N', () => {
    const wrapper = mountCard(card({ folders: ['/a/one', '/b/two', '/c/three', '/d/four', '/e/five'] }))
    const chips = wrapper.findAll('[data-testid="agent-proxy-folders"] .proxy-card__folder')
    expect(chips.map((chip) => chip.text())).toEqual(['one', 'two', 'three'])
    expect(wrapper.find('[data-testid="proxy-card-more"]').text()).toBe('+2')
  })

  it('缺 folders 键（旧服务端）：根数 0，无预览也无溢出', () => {
    const wrapper = mountCard(card({ folders: undefined }))
    expect(wrapper.find('[data-testid="proxy-card-folder-count"]').text()).toBe('0 个允许的文件夹')
    expect(wrapper.find('[data-testid="agent-proxy-folders"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="proxy-card-more"]').exists()).toBe(false)
  })

  it('在线卡可点：发出 open 事件', async () => {
    const wrapper = mountCard(card())
    await wrapper.find('[data-testid="agent-proxy-row"]').trigger('click')
    expect(wrapper.emitted('open')).toHaveLength(1)
  })

  it('离线卡：离线徽标、disabled 禁用，点击不发 open', async () => {
    const wrapper = mountCard(card({ online: false, name: '备用机' }))
    expect(wrapper.find('[data-testid="agent-proxy-state"]').text()).toBe('离线')
    const root = wrapper.find('[data-testid="agent-proxy-row"]')
    expect(root.attributes('disabled')).toBeDefined()
    await root.trigger('click')
    expect(wrapper.emitted('open')).toBeUndefined()
  })

  it('已暂停（票 27）：在线卡显示“已暂停”徽标', () => {
    const wrapper = mountCard(card({ paused: true }))
    expect(wrapper.find('[data-testid="agent-proxy-paused"]').text()).toBe('已暂停')
    expect(wrapper.find('[data-testid="agent-proxy-row"]').attributes('disabled')).toBeUndefined()
  })

  it('未暂停/缺键：不渲染暂停徽标', () => {
    expect(mountCard(card()).find('[data-testid="agent-proxy-paused"]').exists()).toBe(false)
    expect(mountCard(card({ paused: false })).find('[data-testid="agent-proxy-paused"]').exists()).toBe(false)
  })

  it('缺 online 键（旧服务端缺省）按离线处理', () => {
    const wrapper = mountCard(card({ online: undefined }))
    expect(wrapper.find('[data-testid="agent-proxy-state"]').text()).toBe('离线')
    expect(wrapper.find('[data-testid="agent-proxy-row"]').attributes('disabled')).toBeDefined()
  })
})
