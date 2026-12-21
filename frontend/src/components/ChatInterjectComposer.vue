<script setup lang="ts">
// 插话输入框（票 67）：跟随中的对话（只读形态 + 本机行能解析）在只读说明
// 的位置放一个输入端——输入即创建一条“下一轮结束”送达的指令（接口与签名
// 编排在 useChatInterject，这里纯展示）。说明行按本机行状态给（noteKey 由
// 工作台经 chatInterjectModel 算出），经 aria-describedby 与输入框关联。
// 草稿由父层的成功信号 clearSignal 清空（票 67 审查修复 1）：失败时信号
// 不动，草稿保留可重试。票 68：“看进展”内联入口已移除（跟随由服务器自动
// 补齐）。
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    // 说明行的文案键（chatInterject 命名空间；空串不渲染说明行）。
    noteKey?: string
    // 次要说明行的文案键（票 69：如“留的话不能替你批准权限”；空串不渲染）。
    hintKey?: string
    disabled?: boolean
    sending?: boolean
    // 上次成功留话的序号（父层在接口成功后才 +1）：变化即清空草稿。
    clearSignal?: number
  }>(),
  {
    noteKey: '',
    hintKey: '',
    disabled: false,
    sending: false,
    clearSignal: 0,
  },
)

const emit = defineEmits<{ send: [text: string] }>()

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
    <!-- 票 69：次要说明（不能替用户批准权限），跟在状态说明之后。 -->
    <p v-if="props.hintKey !== ''" class="chat-interject__note" data-testid="interject-hint">
      {{ t(props.hintKey) }}
    </p>
  </div>
</template>

<style lang="scss" scoped>
// 插话输入端：居中收拢，安静版式；说明行不浅于第三档灰（票 55 可读性底线）。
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
}
</style>
