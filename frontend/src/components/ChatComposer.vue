<script setup lang="ts">
// 对话输入区（从 SessionChatPanel 拆出的渲染职责；票 55，spec 决策 65）：
// 收成一个圆角容器——无边框输入区 + 容器内圆形发送图标钮；运行中的会话
// 另给图标停止钮（打断当前生成，claude code 同款交互，票 21/32 语义随迁：
// 发送与停止并排、互不替代）。纯展示：发送/停止在面板，禁用条件由面板
// 算好传入。
import { onMounted, ref, type ComponentPublicInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import { useViewportScrollReset } from '@/components/useViewportScrollReset'

const draft = defineModel<string>({ default: '' })

const props = withDefaults(
  defineProps<{
    // disabled 输入与发送的硬禁用（hooks 已结束/签名被阻/助手暂停）。
    disabled?: boolean
    // running 运行中：出现图标停止钮（打断当前生成）。
    running?: boolean
    ended?: boolean
    sending?: boolean
    stopping?: boolean
    placeholder?: string
    // 票 68：“在网页上继续”形态的发送键文案（缺省用 sessions.chatSend）。
    sendLabel?: string
  }>(),
  { disabled: false, running: false, ended: false, sending: false, stopping: false, placeholder: '', sendLabel: '' },
)

const emit = defineEmits<{ send: []; stop: [] }>()

const { t } = useI18n({ useScope: 'global' })

// 键盘收起后的文档滚动复位（移动端输入区下方留白缺口的兜底）：键盘弹出
// 时浏览器把文档顶上去露出输入框，部分引擎收起后不还原偏移。全局的
// visualViewport 监听在应用级（main.ts）；这里只补输入框 blur 这一个触发
// 源。van-field 的内部 textarea 要等挂载后才能拿到。
const fieldRef = ref<ComponentPublicInstance | null>(null)
const inputEl = ref<EventTarget | null>(null)

onMounted(() => {
  const root = fieldRef.value?.$el as HTMLElement | undefined
  inputEl.value = root?.querySelector('textarea') ?? null
})

useViewportScrollReset({ blurTarget: inputEl })
</script>

<template>
  <div class="chat-composer">
    <div class="chat-composer__box">
      <van-field
        ref="fieldRef"
        v-model="draft"
        class="chat-composer__input"
        type="textarea"
        rows="1"
        autosize
        :disabled="props.disabled"
        :placeholder="props.placeholder !== '' ? props.placeholder : t('sessions.chatPlaceholder')"
        data-testid="chat-input"
      />
      <!-- 发送（票 32 起“生成中不再隐藏”）：容器内的圆形图标钮（内联 SVG
           上箭头，票 55）；在途/禁用时置灰。 -->
      <button
        type="button"
        class="chat-composer__send"
        :disabled="props.sending || props.disabled"
        :aria-label="props.sendLabel !== '' ? props.sendLabel : t('sessions.chatSend')"
        :title="props.sendLabel !== '' ? props.sendLabel : t('sessions.chatSend')"
        data-testid="chat-send"
        @click="emit('send')"
      >
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M8 12.5V4M4.6 7.4 8 4l3.4 3.4" />
        </svg>
      </button>
      <!-- 停止（票 21，spec 决策 33）：运行中方块停止图标；点击只打断当前
           生成（进程保留）；在途（stopping）禁用防重复提交。 -->
      <button
        v-if="props.running && !props.ended"
        type="button"
        class="chat-composer__stop"
        :disabled="props.stopping"
        :aria-label="t('sessions.chatStop')"
        :title="t('sessions.chatStop')"
        data-testid="chat-stop"
        @click="emit('stop')"
      >
        <span class="session-chat__stop-icon" aria-hidden="true"></span>
      </button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
// 输入区（票 55）：单个圆角容器（白底 + 细描边 + 极软投影），发送在容器
// 内、停止用图标按钮——与效果图同形。
.chat-composer {
  flex: none;

  &__box {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: 46px;
    padding: 5px 5px 5px var(--sp-4);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-xs);
    transition: border-color var(--dur) var(--ease);

    &:focus-within {
      border-color: var(--accent);
    }
  }

  // 输入区：容器内无边框，占位文字用第四档灰（占位可淡，正文不可）。
  &__input {
    flex: 1;
    min-width: 0;
    padding: 0;
    background: transparent;
    border: none;
    font-size: var(--fs-14);
  }

  // 圆形发送钮：实心主色 + 克制投影（与主按钮同一语言）。
  &__send {
    display: flex;
    align-items: center;
    justify-content: center;
    flex: none;
    width: 34px;
    height: 34px;
    border: none;
    border-radius: 50%;
    background: var(--accent);
    color: #fff;
    cursor: pointer;
    box-shadow: 0 4px 12px var(--accent-ring);
    transition: background var(--dur) var(--ease), transform var(--dur) var(--ease);

    svg {
      width: 16px;
      height: 16px;
    }

    &:hover:not(:disabled) {
      background: var(--accent-strong);
    }

    &:active:not(:disabled) {
      transform: scale(0.96);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: 2px;
    }

    &:disabled {
      background: var(--ink-4);
      box-shadow: none;
      cursor: default;
    }
  }

  // 图标停止钮：安静的描边钮，方块图标警示红——打断正在进行的动作。
  &__stop {
    display: flex;
    align-items: center;
    justify-content: center;
    flex: none;
    width: 34px;
    height: 34px;
    border: 1px solid var(--border-strong);
    border-radius: 50%;
    background: var(--surface);
    color: var(--danger);
    cursor: pointer;
    transition: border-color var(--dur) var(--ease), background var(--dur) var(--ease);

    &:hover:not(:disabled) {
      border-color: var(--danger);
      background: var(--danger-tint);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: 2px;
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }
}

// 停止方块（票 21 的类名契约随迁；claude code 同款视觉）。
.session-chat__stop-icon {
  display: block;
  width: 12px;
  height: 12px;
  border-radius: 2px;
  background: currentColor;
}
</style>
