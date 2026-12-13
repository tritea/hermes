<script setup lang="ts">
// 分叉续开卡（remote-agent 票 15，spec 决策 21 / ADR-0014）：非代理会话
// （hook 上报的本机终端会话）在对话工作台 composer 位置的主行动卡。原地
// 续开本地交互会话等于两个进程写同一 transcript（数据损坏不可逆），唯一
// 正确路径是 --fork-session 分叉成代理托管的新会话、原会话不动。组件只
// 负责形态与上抛 fork 事件：目标代理的选取（pickForkAgent）、fork 调用与
// 成功后的路由跳转都在父层（ChatWorkspaceView）编排。
// 票 19 方案 C（spec 决策 31）：卡上补次级动作“接管原对话”（原地续开、
// 单线历史）——主按钮仍是默认安全档分叉；接管的确认弹窗与调用都在父层，
// 组件只上抛 takeover 事件。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ForkTargetState } from '@/components/chatWorkspaceModel'

// state 决定可点与禁用提示（ready 可点；offline/ambiguous 禁用并给对应
// 文案）；busy 是 fork 请求在途——禁用防重复提交，按钮转加载态。
const props = withDefaults(defineProps<{ state?: ForkTargetState; busy?: boolean }>(), {
  state: 'ready',
  busy: false,
})
const emit = defineEmits<{ fork: []; takeover: [] }>()

const { t } = useI18n({ useScope: 'global' })

// disabled 收敛三种不可点形态；hintKey 只在禁用态给出提示行（可点时不
// 占版面，说明行由 desc 承担）。
const disabled = computed(() => props.busy || props.state !== 'ready')
const hintKey = computed(() => {
  if (props.state === 'offline') return 'chatFork.offline'
  if (props.state === 'ambiguous') return 'chatFork.ambiguous'
  return null
})

// click 带守卫：测试环境的事件派发会绕过原生 disabled 的激活限制，组件
// 自己拦一道，禁用态绝不发 fork / takeover。
function click(): void {
  if (disabled.value) return
  emit('fork')
}

function takeover(): void {
  if (disabled.value) return
  emit('takeover')
}
</script>

<template>
  <section class="chat-fork" data-testid="chat-fork-card">
    <h2 class="chat-fork__title" data-testid="chat-fork-title">{{ t('chatFork.title') }}</h2>
    <p class="chat-fork__desc" data-testid="chat-fork-desc">{{ t('chatFork.desc') }}</p>
    <van-button
      size="large"
      round
      type="primary"
      class="chat-fork__action"
      :loading="props.busy"
      :disabled="disabled"
      data-testid="chat-fork-action"
      @click="click"
    >
      {{ t('chatFork.action') }}
    </van-button>
    <!-- 次级动作（票 19 方案 C）：接管原对话——确认弹窗在父层；busy/不可点
         形态与主按钮同一把锁。 -->
    <van-button
      size="small"
      plain
      class="chat-fork__takeover"
      :disabled="disabled"
      data-testid="chat-fork-takeover"
      @click="takeover"
    >
      {{ t('chatFork.takeover') }}
    </van-button>
    <p v-if="hintKey !== null" class="chat-fork__hint" data-testid="chat-fork-hint">{{ t(hintKey) }}</p>
  </section>
</template>

<style lang="scss" scoped>
// 卡在 SessionChatPanel 的 composer 槽位里：面板已经把 composer 做成
// 白底卡面（full 形态），这里只排版不另起卡面，避免双重描边。
.chat-fork {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-1);
  text-align: center;

  &__title {
    margin: 0;
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__desc {
    margin: 0;
    max-width: 46ch;
    font-size: var(--fs-12);
    line-height: 1.6;
    color: var(--ink-3);
  }

  // 主行动按钮占满卡宽（留边距），成为 composer 区域里唯一的大目标。
  &__action {
    width: min(320px, 100%);
    margin-top: var(--sp-1);
    font-weight: 600;
  }

  // 次级动作（票 19 方案 C）：接管原对话——小号弱化按钮压在主按钮下，
  // 视觉上明确“不是主路径”。
  &__takeover {
    width: min(320px, 100%);
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__hint {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--warning);
  }
}
</style>
