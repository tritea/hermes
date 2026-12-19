<script setup lang="ts">
// 对话头部的模型芯片（票 58，计划 §4.2）：有清单才出现；点开是贴底面板
// （两组单选：模型按清单顺序、推理强度另有“默认”）。确定 → 已配对时签名
// → POST /sessions/{id}/model → 用回应刷新详情 → 写本机记忆 → 关闭。
//
// 在途由父层持有一个 prop（switching）并同时传给 SessionChatPanel 禁发：
// 切换返回前会话行仍是旧值，用旧值签名的消息必然验签失败（计划 §2.6）。
// 运行中切换成功给“下一轮生效”旁注（代理在下一轮开始时重启进程）。
// 老远程助手回 unknown_frame：提示更新，不当作错误弹窗。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { switchSessionModel } from '@/api/endpoints'
import type { AgentProxy, SessionDetail } from '@/api/schema'
import { modelForWire, setModelPayload } from '@/security/commandPayload'
import {
  browserStorage,
  writeChatModelMemory,
  type ChatModelChoice,
} from '@/components/chatModelMemory'
import {
  effortLabel,
  effortOptions,
  isOfferedEffort,
  isOfferedModel,
  modelLabel,
  modelOptionLabel,
  modelOptions,
  nextTurnPending,
  offersModels,
  resolveEffortChoice,
  resolveModelChoice,
  switchAvailability,
} from '@/components/chatModelModel'
import { commandAuth } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_SET_MODEL } from '@/security/signing'

const props = withDefaults(
  defineProps<{
    session: SessionDetail | null
    proxy?: AgentProxy
    signing: ProxySigningState
    // switching 是父层持有的在途状态（同时禁用发送键）。
    switching?: boolean
    running?: boolean
  }>(),
  { proxy: undefined, switching: false, running: false },
)

const emit = defineEmits<{ switching: [value: boolean]; switched: [detail: SessionDetail] }>()

const { t } = useI18n({ useScope: 'global' })

const open = ref(false)
const chipRef = ref<HTMLButtonElement | null>(null)
const cardRef = ref<HTMLElement | null>(null)
// cardStyle 是贴着头部的浮层坐标（fixed）：Teleport 到 body 后不再受
// 头部 backdrop-filter 包含块约束；开合/滚动/尺寸变化时按芯片重算。
const cardStyle = ref<Record<string, string>>({})
const draftModel = ref('')
const draftEffort = ref('')
// inFlight 是组件自持的在途标记：父层 prop（switching）同时用于禁发，
// 两者任一为真都算在途（父层渲染节拍慢一拍时按钮也不会重复提交）。
const inFlight = ref(false)
// local 是最近一次切换成功的详情：父层也会更新 session，这里先让芯片
// 立刻显示新标签（不依赖父层渲染节拍）。
const local = ref<SessionDetail | null>(null)
// switchedChoice 非空表示这次切换成功；配合 running 决定“下一轮生效”。
const switchedChoice = ref<ChatModelChoice | null>(null)

const switchingNow = computed(() => props.switching || inFlight.value)
const current = computed(() => local.value ?? props.session)
const currentModel = computed(() => current.value?.model ?? '')
const currentEffort = computed(() => current.value?.effort ?? '')
// 离线时若这段对话已有模型取值，保留芯片显示标签（禁用 + 点击说明）；
// 从未上报过清单的助手仍不渲染。暂停同理。
const currentHasChoice = computed(() => currentModel.value !== '' || currentEffort.value !== '')
const available = computed(
  () => offersModels(props.proxy) && (props.proxy?.online === true || currentHasChoice.value),
)
const availability = computed(() => switchAvailability(props.proxy, switchingNow.value))
const note = computed(() => nextTurnPending(switchedChoice.value, props.running))
const chipText = computed(() =>
  switchingNow.value ? t('chatModel.switching') : modelLabel(props.proxy, currentModel.value, t),
)

// 换一个对话：本地快照与状态全部复位（父层按 :key 重挂是常态，这里兜底）。
watch(
  () => props.session?.id,
  () => {
    local.value = null
    switchedChoice.value = null
    open.value = false
  },
)

// 这一轮结束：切换已经作用到下一轮，“下一轮生效”收起；之后再开新一轮
// 也不会把它带回来。
watch(
  () => props.running,
  (running) => {
    if (!running) switchedChoice.value = null
  },
)

function close(): void {
  open.value = false
}

// positionSheet 把浮层贴到芯片下方（下方放不下时翻到上方），左右夹在
// 视口内；宽度取 min(360, 视口 - 16)。Teleport 之后 fixed 以视口为参照，
// 不再被头部 backdrop-filter 的包含块裁切。
function positionSheet(): void {
  const chip = chipRef.value
  if (chip === null || typeof window === 'undefined') return
  const rect = chip.getBoundingClientRect()
  const viewportWidth = window.innerWidth
  const viewportHeight = window.innerHeight
  const width = Math.min(360, viewportWidth - 16)
  const height = cardRef.value?.offsetHeight ?? 260
  const left = Math.max(8, Math.min(rect.right - width, viewportWidth - width - 8))
  const below = rect.bottom + 6
  const top = below + height <= viewportHeight - 8 ? below : Math.max(8, rect.top - height - 6)
  cardStyle.value = {
    top: `${Math.round(top)}px`,
    left: `${Math.round(left)}px`,
    width: `${Math.round(width)}px`,
  }
}

// onChipClick 离线/暂停时只给提示，不打开面板；在途时按钮本身 disabled。
function onChipClick(): void {
  if (switchingNow.value) return
  if (availability.value.disabled) {
    if (availability.value.reasonKey !== '') showToast(t(availability.value.reasonKey))
    return
  }
  draftModel.value = isOfferedModel(props.proxy, currentModel.value === '' ? 'default' : currentModel.value)
    ? currentModel.value === ''
      ? 'default'
      : currentModel.value
    : resolveModelChoice(props.proxy)
  draftEffort.value = isOfferedEffort(props.proxy, currentEffort.value)
    ? currentEffort.value
    : resolveEffortChoice(props.proxy)
  open.value = true
  void nextTick(positionSheet)
}

// switchErrorMessage 把服务端/代理的失败翻成用户能懂的一句话：老远程
// 助手不认识切换帧（unknown_frame）与“清单里没有这个模型”各有专门文案。
function switchErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === 'unknown_frame') return t('chatModel.outdated')
    if (err.code === 'model_not_allowed') return t('sessions.chatReject_model_not_allowed')
    if (err.code === 'agent_offline') {
      return err.message !== '' ? err.message : t('chatModel.offline')
    }
    if (err.message !== '') return err.message
  }
  return t('chatModel.switchFailed')
}

// confirm 提交切换：签名载荷绑会话行；成功写记忆并上抛新详情。
async function confirm(): Promise<void> {
  const detail = current.value
  if (detail === null || switchingNow.value) return
  const choice: ChatModelChoice = { model: draftModel.value, effort: draftEffort.value }
  // “默认”归一成空串：签名载荷与请求体都不带这两个键（让远程助手用它
  // 配置的默认模型）。记忆仍存界面选择，下次打开仍停在“默认”。
  const wireModel = modelForWire(choice.model)
  const payload = setModelPayload({ session_row_id: detail.id, model: wireModel, effort: choice.effort })
  const auth = await commandAuth(props.signing, SIGN_ACTION_SET_MODEL, payload)
  inFlight.value = true
  emit('switching', true)
  try {
    const wire: { model?: string; effort?: string } = {
      ...(wireModel !== '' ? { model: wireModel } : {}),
      ...(choice.effort !== '' ? { effort: choice.effort } : {}),
    }
    const next = await switchSessionModel(detail.id, auth === undefined ? wire : { ...wire, auth })
    local.value = next
    switchedChoice.value = choice
    const agentID = props.proxy?.agent_id ?? ''
    if (agentID !== '') writeChatModelMemory(browserStorage(), agentID, choice)
    emit('switched', next)
    close()
  } catch (err) {
    showToast(switchErrorMessage(err))
  } finally {
    inFlight.value = false
    emit('switching', false)
  }
}

// Escape 关闭面板（点在卡片外由遮罩处理）。
function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') close()
}

watch(open, (value) => {
  if (typeof document === 'undefined' || typeof window === 'undefined') return
  if (value) {
    document.addEventListener('keydown', onKeydown)
    window.addEventListener('resize', positionSheet)
    // capture：桌面双栏/手机抽屉里的滚动容器各有自己的滚动源。
    window.addEventListener('scroll', positionSheet, true)
    return
  }
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', positionSheet)
  window.removeEventListener('scroll', positionSheet, true)
})

onBeforeUnmount(() => {
  if (typeof document === 'undefined' || typeof window === 'undefined') return
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', positionSheet)
  window.removeEventListener('scroll', positionSheet, true)
})
</script>

<template>
  <div v-if="available" class="chat-model">
    <span v-if="note" class="chat-model__note" data-testid="chat-model-next-turn">{{ t('chatModel.nextTurn') }}</span>
    <button
      ref="chipRef"
      type="button"
      class="chat-model__chip"
      :class="{ 'is-disabled': availability.disabled, 'is-switching': switchingNow }"
      data-testid="chat-model-chip"
      aria-haspopup="dialog"
      :aria-expanded="open ? 'true' : 'false'"
      :aria-disabled="availability.disabled ? 'true' : undefined"
      :disabled="switchingNow"
      :title="chipText"
      @click="onChipClick"
    >
      <span class="chat-model__chip-label">{{ chipText }}</span>
      <span class="chat-model__caret" aria-hidden="true">▾</span>
    </button>

    <!-- Teleport 到 body：头部的 backdrop-filter 会形成包含块，留在头部
         里 fixed 也会被裁切。坐标由 positionSheet 按芯片 rect 计算。 -->
    <Teleport v-if="open" to="body">
      <div
        class="chat-model__sheet"
        data-testid="chat-model-dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="t('chatModel.switchTitle')"
      >
        <div class="chat-model__backdrop" aria-hidden="true" @click="close"></div>
        <section ref="cardRef" class="chat-model__card" :style="cardStyle">
          <h2 class="chat-model__title">{{ t('chatModel.switchTitle') }}</h2>

        <p class="chat-model__group-label">{{ t('chatModel.model') }}</p>
        <div class="chat-model__group" role="radiogroup" :aria-label="t('chatModel.model')">
          <button
            v-for="option in modelOptions(props.proxy)"
            :key="option.id"
            type="button"
            role="radio"
            class="chat-model__option"
            :class="{ 'is-selected': draftModel === option.id }"
            :aria-checked="draftModel === option.id"
            data-testid="chat-model-option"
            :data-model-id="option.id"
            @click="draftModel = option.id"
          >{{ modelOptionLabel(option, t) }}</button>
        </div>

        <template v-if="effortOptions(props.proxy).length > 0">
          <p class="chat-model__group-label">{{ t('chatModel.effort') }}</p>
          <div class="chat-model__group" role="radiogroup" :aria-label="t('chatModel.effort')">
            <button
              type="button"
              role="radio"
              class="chat-model__option"
              :class="{ 'is-selected': draftEffort === '' }"
              :aria-checked="draftEffort === ''"
              data-testid="chat-effort-option"
              data-effort=""
              @click="draftEffort = ''"
            >{{ t('chatModel.defaultEffort') }}</button>
            <button
              v-for="level in effortOptions(props.proxy)"
              :key="level"
              type="button"
              role="radio"
              class="chat-model__option"
              :class="{ 'is-selected': draftEffort === level }"
              :aria-checked="draftEffort === level"
              data-testid="chat-effort-option"
              :data-effort="level"
              @click="draftEffort = level"
            >{{ effortLabel(level, t) }}</button>
          </div>
        </template>

        <div class="chat-model__actions">
          <van-button
            size="small"
            type="primary"
            data-testid="chat-model-confirm"
            :disabled="switchingNow"
            @click="confirm"
          >{{ t('common.confirm') }}</van-button>
          <van-button size="small" plain data-testid="chat-model-cancel" @click="close">
            {{ t('common.cancel') }}
          </van-button>
        </div>
        </section>
      </div>
    </Teleport>
  </div>
</template>

<style lang="scss" scoped>
.chat-model {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  min-width: 0;

  // 芯片：紧凑、单行省略；出现时头部让位短编号（工作台负责不渲染）。
  &__chip {
    display: flex;
    align-items: center;
    gap: 2px;
    min-width: 0;
    max-width: 96px;
    height: 28px;
    padding: 0 var(--sp-2);
    border: 1px solid var(--border);
    border-radius: 999px;
    background: var(--surface-2);
    color: var(--ink-2);
    font-size: var(--fs-12);
    cursor: pointer;
    transition: border-color var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      border-color: var(--accent);
      color: var(--accent-strong);
    }

    &.is-disabled {
      color: var(--ink-4);
    }

    &.is-switching {
      color: var(--ink-3);
      cursor: default;
    }
  }

  &__chip-label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__caret {
    flex-shrink: 0;
    font-size: 10px;
    opacity: 0.7;
  }

  // “下一轮生效”：芯片旁的安静旁注，随这一轮结束收起。
  &__note {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--warning);
    white-space: nowrap;
  }

  // 浮层：Teleport 到 body 后固定定位在视口（坐标由 positionSheet 给），
// 不再受头部 backdrop-filter 包含块影响。
  &__sheet {
    position: fixed;
    inset: 0;
    z-index: 120;
  }

  &__backdrop {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.4);
  }

  &__card {
    position: fixed;
    max-height: calc(100vh - 16px);
    overflow-y: auto;
    padding: var(--sp-4) var(--sp-4) calc(var(--sp-4) + 8px);
    background: var(--surface);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-md);
  }

  &__title {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__group-label {
    margin: 0 0 4px;
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__group {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin-bottom: var(--sp-3);
  }

  &__option {
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    padding: var(--sp-1) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface-2);
    color: var(--ink-2);
    font-size: var(--fs-13);
    cursor: pointer;

    &.is-selected {
      border-color: var(--accent);
      color: var(--accent-strong);
      background: var(--accent-tint);
    }
  }

  &__actions {
    display: flex;
    gap: var(--sp-2);
  }
}
</style>