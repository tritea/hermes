// 模型/推理强度的纯判定（票 58，计划 §4.1/§4.2）：标签、初值解析（记忆 →
// 助手缺省 → “默认”）、选择校验、芯片可用性与“下一轮生效”。全部无副作用，
// 组件只做接线。
import { describe, expect, it } from 'vitest'
import type { AgentProxy } from '@/api/schema'
import {
  effortLabel,
  effortOptions,
  initialChoice,
  isOfferedEffort,
  isOfferedModel,
  modelLabel,
  modelOptionLabel,
  modelOptions,
  nextTurnPending,
  offersModelCreation,
  offersModels,
  resolveEffortChoice,
  resolveModelChoice,
  switchAvailability,
} from '@/components/chatModelModel'

function proxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'ag-1',
    name: '工作机',
    online: true,
    folders: ['/x/hermes'],
    running_sessions: 0,
    models: [
      { id: 'default', label: '默认（当前：claude-sonnet-4-6）' },
      { id: 'sonnet', label: 'claude-sonnet-4-6' },
      { id: 'opus', label: 'claude-opus-4-5' },
    ],
    efforts: ['low', 'medium', 'high', 'max'],
    default_model: 'sonnet',
    default_effort: 'medium',
    ...overrides,
  }
}

// t 只回键：断言映射关系而不是文案（文案由 i18n 与白话守卫负责）。
const t = (key: string): string => key

describe('chatModelModel 清单与标签', () => {
  it('清单存在才显示下拉/芯片；空清单 = 今天的形态', () => {
    expect(offersModels(proxy())).toBe(true)
    expect(offersModels(proxy({ models: [] }))).toBe(false)
    expect(offersModels(undefined)).toBe(false)
    expect(offersModelCreation(proxy())).toBe(true)
    expect(offersModelCreation(proxy({ efforts: [] }))).toBe(false)
    expect(offersModelCreation(undefined)).toBe(false)
  })

  it('选项保持助手上报的顺序；推理强度另有“默认”（空串）', () => {
    expect(modelOptions(proxy()).map((item) => item.id)).toEqual(['default', 'sonnet', 'opus'])
    expect(effortOptions(proxy())).toEqual(['low', 'medium', 'high', 'max'])
  })

  it('清单没上报 default 项：“默认”仍固定排第一，“默认”选项文案走界面词', () => {
    const noDefault = proxy({
      models: [
        { id: 'sonnet', label: 'claude-sonnet-4-6' },
        { id: 'opus', label: 'claude-opus-4-5' },
      ],
    })
    expect(modelOptions(noDefault).map((item) => item.id)).toEqual(['default', 'sonnet', 'opus'])
    expect(modelOptionLabel(modelOptions(noDefault)[0]!, t)).toBe('chatModel.defaultModel')
    expect(isOfferedModel(noDefault, 'default')).toBe(true)
    // 清单上报了 default 的 label 时展示它（“默认（当前：…）”）。
    expect(modelOptionLabel(modelOptions(proxy())[0]!, t)).toBe('默认（当前：claude-sonnet-4-6）')
  })

  it('模型标签：清单里的 label 优先；空值/“default”回 “默认”', () => {
    expect(modelLabel(proxy(), 'sonnet', t)).toBe('claude-sonnet-4-6')
    expect(modelLabel(proxy(), 'default', t)).toBe('默认（当前：claude-sonnet-4-6）')
    expect(modelLabel(proxy(), '', t)).toBe('默认（当前：claude-sonnet-4-6）')
    // 清单里没有 default 项时用界面词“默认”。
    expect(modelLabel(proxy({ models: [{ id: 'sonnet', label: '' }] }), 'default', t)).toBe(
      'chatModel.defaultModel',
    )
    // 助手改了配置、旧取值已不在清单：原样显示 id，不猜。
    expect(modelLabel(proxy(), 'legacy-model', t)).toBe('legacy-model')
  })

  it('推理强度标签：空 = 不指定，四档依次是中英词条', () => {
    expect(effortLabel('', t)).toBe('chatModel.defaultEffort')
    expect(effortLabel('low', t)).toBe('chatModel.effort_low')
    expect(effortLabel('max', t)).toBe('chatModel.effort_max')
    expect(effortLabel('weird', t)).toBe('weird')
  })
})

describe('chatModelModel 初值与选择校验', () => {
  it('记忆里的值在清单内就用记忆', () => {
    expect(resolveModelChoice(proxy(), { model: 'opus', effort: 'max' })).toBe('opus')
    expect(resolveEffortChoice(proxy(), { model: 'opus', effort: 'max' })).toBe('max')
  })

  it('记忆不在清单：回退助手缺省', () => {
    expect(resolveModelChoice(proxy(), { model: 'gone', effort: 'low' })).toBe('sonnet')
    expect(resolveEffortChoice(proxy(), { model: 'gone', effort: 'ultra' })).toBe('medium')
  })

  it('没有记忆：用助手缺省', () => {
    expect(resolveModelChoice(proxy())).toBe('sonnet')
    expect(resolveEffortChoice(proxy())).toBe('medium')
  })

  it('助手缺省不可用：模型回退固定的“默认”项（无需清单上报）；强度回退不指定', () => {
    expect(resolveModelChoice(proxy({ default_model: 'gone' }))).toBe('default')
    expect(
      resolveModelChoice(proxy({ default_model: '', models: [{ id: 'sonnet', label: '' }] })),
    ).toBe('default')
    expect(resolveEffortChoice(proxy({ default_effort: 'ultra' }))).toBe('')
  })

  it('记忆明确选了“默认”（空强度）时尊重它，不拿缺省覆盖', () => {
    expect(resolveEffortChoice(proxy(), { model: 'sonnet', effort: '' })).toBe('')
    expect(resolveModelChoice(proxy(), { model: 'default', effort: '' })).toBe('default')
  })

  it('initialChoice 一次给出模型与强度', () => {
    expect(initialChoice(proxy(), { model: 'opus', effort: 'low' })).toEqual({
      model: 'opus',
      effort: 'low',
    })
    expect(initialChoice(proxy())).toEqual({ model: 'sonnet', effort: 'medium' })
  })

  it('选择校验：只在清单内放行；空强度合法（不指定）', () => {
    expect(isOfferedModel(proxy(), 'opus')).toBe(true)
    expect(isOfferedModel(proxy(), 'default')).toBe(true)
    expect(isOfferedModel(proxy(), 'gone')).toBe(false)
    expect(isOfferedEffort(proxy(), 'high')).toBe(true)
    expect(isOfferedEffort(proxy(), '')).toBe(true)
    expect(isOfferedEffort(proxy(), 'ultra')).toBe(false)
  })
})

describe('chatModelModel 切换状态', () => {
  it('在线且空闲才可切换；离线/暂停/在途各有禁用原因', () => {
    expect(switchAvailability(proxy(), false)).toEqual({ disabled: false, reasonKey: '' })
    expect(switchAvailability(proxy(), true)).toEqual({
      disabled: true,
      reasonKey: 'chatModel.switching',
    })
    expect(switchAvailability(proxy({ online: false }), false)).toEqual({
      disabled: true,
      reasonKey: 'chatModel.offline',
    })
    expect(switchAvailability(proxy({ paused: true }), false)).toEqual({
      disabled: true,
      reasonKey: 'chatModel.paused',
    })
  })

  it('“下一轮生效”只在切换成功且这一轮仍在跑时出现', () => {
    expect(nextTurnPending(null, true)).toBe(false)
    expect(nextTurnPending({ model: 'opus', effort: 'low' }, true)).toBe(true)
    expect(nextTurnPending({ model: 'opus', effort: 'low' }, false)).toBe(false)
  })
})