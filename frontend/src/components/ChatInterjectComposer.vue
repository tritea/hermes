<script setup lang="ts">
// 插话输入框（票 67）：跟随中的对话（只读形态 + 本机行能解析）在只读说明
// 的位置放一个输入端——输入即创建一条“下一轮结束”送达的指令（接口与签名
// 编排在 useChatInterject，这里纯展示）。说明行按本机行状态给（noteKey 由
// 工作台经 chatInterjectModel 算出），经 aria-describedby 与输入框关联；
// showView 为真（还没有跟随行）时加一行“还没看进展”说明与内联动作发出 view。
// 草稿由父层的成功信号 clearSignal 清空（票 67 审查修复 1）：失败时信号
// 不动，草稿保留可重试。
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    // 说明行的文案键（chatInterject 命名空间；空串不渲染说明行）。
    noteKey?: string
    disabled?: boolean
    sending?: boolean
    // 本机行页面且还没有跟随行：提示“看进展”并带一个内联动作。
    showView?: boolean
    // 上次成功留话的序号（父层在接口成功后才 +1）：变化即清空草稿。
    clearSignal?: number
  }>(),
  {
    noteKey: '',
    disabled: false,
    sending: false,
    showView: false,
    clearSignal: 0,
  },
)

const emit = defineEmits<{ send: [text: string]; view: [] }>()

const { t } = useI18n({ useScope: 'global' })

const draft = ref('')

watch(
  () => props.clearSignal,
  () => {
    draft.value = ''
  },
)

// send 把首尾空白去掉后的非空正文交给上层；成功清空由 clearSignal 通知，
// 失败保留草稿可重试。
function send(): void {
  const text = draft.value.trim()
  if (text === '' || props.disabled || props.sending) return
  emit('send', text)
}

function onView(): void {
  emit('view')
}
</script>

<template>
  <div class="chat-interject" data-testid="interject-composer">
    <van-field
      v-model="draft"
      type="textarea"
      rows="2"
      autosize
      maxlength="9000"
      :placeholder="t('chatInterject.placeholder')"
      :disabled="props.disabled"
      :aria-describedby="props.noteKey !== '' ? 'interject-note' : undefined"
      data-testid="interject-input"
    />
    <div class="chat-interject__actions">
      <van-button
        size="small"
        type="primary"
        round
        :loading="props.sending"
        :disabled="props.disabled || props.sending || draft.trim() === ''"
        data-testid="interject-send"
        @click="send"
      >{{ t('chatInterject.send') }}</van-button>
    </div>
    <p v-if="props.noteKey !== ''" id="interject-note" class="chat-interject__note" data-testid="interject-note">
      {{ t(props.noteKey) }}
    </p>
    <p v-if="props.showView" class="chat-interject__note">
      {{ t('chatInterject.noteNoFollow') }}
      <button type="button" class="chat-interject__view" data-testid="interject-view" @click="onView">
        {{ t('chatView.action') }}
      </button>
    </p>
  </div>
</template>

<style lang="scss" scoped>
// 插话输入端：居中收拢，与只读说明块（ChatHookContinue）同一档的安静
// 版式；说明行不浅于第三档灰（票 55 可读性底线）。
.chat-interject {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2);

  :deep(.van-field) {
    width: 100%;
    max-width: 480px;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    padding: var(--sp-2);
  }

  &__actions {
    display: flex;
    justify-content: flex-end;
    width: 100%;
    max-width: 480px;
  }

  &__note {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: center;
  }

  &__view {
    border: none;
    background: transparent;
    padding: 0;
    color: var(--accent-strong);
    font-size: var(--fs-12);
    cursor: pointer;

    &:hover {
      text-decoration: underline;
    }
  }
}
</style>
