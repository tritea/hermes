// hook 配置模板渲染（api.md 第 6 节）：占位符 Bearer __TOKEN__ 只在
// headers.Authorization 处替换；入参对象不被改写；输出是 pretty JSON。
import { describe, expect, it } from 'vitest'
import { renderHookConfig } from '@/api/hookConfig'
import type { HookConfig } from '@/api/schema'

interface RenderedHook {
  type: string
  url: string
  headers: Record<string, string>
  timeout: number
}

interface RenderedConfig {
  hooks: Record<string, Array<{ hooks: RenderedHook[] }>>
  instructions: { user: string; project: string }
}

function sampleConfig(): HookConfig {
  return {
    public_url: 'https://hermes.example.com',
    events: [{ key: 'permission-request', label: 'PermissionRequest', required: true }],
    hooks: {
      PermissionRequest: [
        {
          hooks: [
            {
              type: 'http',
              url: 'https://hermes.example.com/api/v1/hooks/permission-request',
              headers: { Authorization: 'Bearer __TOKEN__' },
              timeout: 330,
            },
          ],
        },
      ],
      Stop: [
        {
          hooks: [
            {
              type: 'http',
              url: 'https://hermes.example.com/api/v1/hooks/stop',
              headers: { Authorization: 'Bearer __TOKEN__', 'X-Keep': 'Bearer __TOKEN__' },
              timeout: 90,
            },
          ],
        },
      ],
    },
    timeouts: { 'permission-request': 330, stop: 90 },
    instructions: { user: '用户级说明', project: '项目级说明', extras: '附加事件说明' },
  }
}

describe('renderHookConfig', () => {
  it('把 headers.Authorization 的占位符替换为明文', () => {
    const parsed = JSON.parse(renderHookConfig(sampleConfig(), 'hermes_abc_def')) as RenderedConfig
    expect(parsed.hooks.PermissionRequest?.[0]?.hooks[0]?.headers.Authorization).toBe('Bearer hermes_abc_def')
    expect(parsed.hooks.Stop?.[0]?.hooks[0]?.headers.Authorization).toBe('Bearer hermes_abc_def')
  })

  it('占位符以外的同名文本不动，保持结构原样', () => {
    const parsed = JSON.parse(renderHookConfig(sampleConfig(), 'hermes_abc_def')) as RenderedConfig
    const stopHook = parsed.hooks.Stop?.[0]?.hooks[0]
    // 非 Authorization 头里的占位文本保留原样：替换口径只看 Authorization 键。
    expect(stopHook?.headers['X-Keep']).toBe('Bearer __TOKEN__')
    expect(stopHook?.timeout).toBe(90)
    expect(stopHook?.url).toContain('/api/v1/hooks/stop')
    expect(parsed.hooks.PermissionRequest?.[0]?.hooks[0]?.timeout).toBe(330)
    expect(parsed.hooks.PermissionRequest?.[0]?.hooks[0]?.url).toContain('/api/v1/hooks/permission-request')
  })

  it('不改写入参对象（明文只进渲染结果）', () => {
    const config = sampleConfig()
    const before = JSON.stringify(config)
    renderHookConfig(config, 'hermes_secret')
    expect(JSON.stringify(config)).toBe(before)
    expect(JSON.stringify(config)).not.toContain('hermes_secret')
  })

  it('输出是带缩进的 JSON 文本，含两段说明', () => {
    const rendered = renderHookConfig(sampleConfig(), 'hermes_abc_def')
    expect(rendered).toContain('\n  "timeouts"')
    expect(rendered).toContain('用户级说明')
    expect(rendered).toContain('项目级说明')
  })
})
