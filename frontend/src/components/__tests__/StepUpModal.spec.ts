// 验证弹窗的「N 天内不再要求」用例（票 78）：默认不勾——提交与现状一致
// （verify 第二参 0，请求体不带 remember_days）；勾选后出现 1/3/7 档位
// （默认 1 天，审查修复轻3：安全功能默认保守）与「本次登录内」范围说明，
// 提交带对应档位；重新打开回到默认不勾。store 动作用 spy 截获（不真发请求）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import StepUpModal from '@/components/StepUpModal.vue'
import { mountWithApp } from '@/test-utils/mount'
import { useStepUpStore } from '@/stores/stepUp'

type ModalWrapper = ReturnType<typeof mountWithApp>

async function flush(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 0))
}

// 打开弹窗并挂载：popup 懒渲染，show=false 时拿不到内容。
function mountOpenModal(): { wrapper: ModalWrapper; verifySpy: ReturnType<typeof vi.fn> } {
  const store = useStepUpStore()
  store.modalOpen = true
  const verifySpy = vi.spyOn(store, 'verify').mockResolvedValue(undefined)
  return { wrapper: mountWithApp(StepUpModal), verifySpy }
}

async function checkRemember(wrapper: ModalWrapper): Promise<void> {
  await wrapper.find('[data-testid="step-up-remember-toggle"]').trigger('click')
}

describe('StepUpModal 记住 N 天（票 78）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('默认不勾：没有档位区，提交只带验证码（与现状一致）', async () => {
    const { wrapper, verifySpy } = mountOpenModal()

    expect(wrapper.find('[data-testid="step-up-remember-toggle"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="step-up-remember-tiers"]').exists()).toBe(false)

    await wrapper.find('[data-testid="step-up-code"] input').setValue('123456')
    await wrapper.find('[data-testid="step-up-verify"]').trigger('click')
    await flush()

    expect(verifySpy).toHaveBeenCalledTimes(1)
    expect(verifySpy).toHaveBeenCalledWith('123456', 0)
  })

  it('勾选后出现 1/3/7 档位（默认 1 天，审查修复轻3）与「本次登录内」说明，提交带 1', async () => {
    const { wrapper, verifySpy } = mountOpenModal()

    await checkRemember(wrapper)

    expect(wrapper.find('[data-testid="step-up-remember-tiers"]').exists()).toBe(true)
    for (const days of [1, 3, 7]) {
      expect(wrapper.find(`[data-testid="step-up-remember-${days}"]`).exists()).toBe(true)
    }
    expect(wrapper.find('[data-testid="step-up-remember-hint"]').text()).toContain('本次登录')

    await wrapper.find('[data-testid="step-up-code"] input').setValue('123456')
    await wrapper.find('[data-testid="step-up-verify"]').trigger('click')
    await flush()

    expect(verifySpy).toHaveBeenCalledWith('123456', 1)
  })

  it('改选 7 天档位后提交带 7', async () => {
    const { wrapper, verifySpy } = mountOpenModal()

    await checkRemember(wrapper)
    await wrapper.find('[data-testid="step-up-remember-7"]').trigger('click')

    await wrapper.find('[data-testid="step-up-code"] input').setValue('123456')
    await wrapper.find('[data-testid="step-up-verify"]').trigger('click')
    await flush()

    expect(verifySpy).toHaveBeenCalledWith('123456', 7)
  })

  it('重新打开弹窗回到默认不勾：再次提交不带记住档位', async () => {
    const { wrapper, verifySpy } = mountOpenModal()
    const store = useStepUpStore()

    await checkRemember(wrapper)
    expect(wrapper.find('[data-testid="step-up-remember-tiers"]').exists()).toBe(true)

    // 关了再开（各隔一轮 tick，watch 才能看到 false）：勾选态被重置。
    // jsdom 的过渡残留可能保留旧节点，所以用行为断言——重开后的提交
    // 必须与现状一致。
    store.modalOpen = false
    await flush()
    store.modalOpen = true
    await flush()

    await wrapper.find('[data-testid="step-up-code"] input').setValue('123456')
    await wrapper.find('[data-testid="step-up-verify"]').trigger('click')
    await flush()

    expect(verifySpy).toHaveBeenCalledWith('123456', 0)
  })
})
