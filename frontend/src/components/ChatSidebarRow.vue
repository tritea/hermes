<script setup lang="ts">
// 侧栏的一行对话（票 55，spec 决策 65；票 60 加“结束”按钮）：单行平面
// 解剖——运行中的行先给跳动小圆点，然后是标题（标题 → 首句话 → 未命名
// 对话，见 chatSidebarModel.folderRows）、短标识（只在同名会话旁显示）、
// “仅电脑”标记、时间与停止/结束图标。已结束的行不再整体变淡（可读性底
// 线）；停止不再藏进长按菜单，运行中的行直接给图标按钮。票 60：endable
// 为真时行尾再给“结束”（进程退出）——树里只有运行中/等你确认的行给，
// 置顶组里每行都给（空闲的也占并发名额，直到被结束）。纯展示：数据与动
// 作由侧栏提供（open/stop/end 只上抛）。行根元素用 div role=button（行内
// 要放按钮，按钮不能嵌按钮——与既有列表行同一先例）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ConversationDriver } from '@/api/conversationSchema'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import { driverLabelKey } from '@/components/conversationModel'

const props = withDefaults(
  defineProps<{
    row: SidebarRowView
    // depth 行所在层级（文件夹展开第几层，从 1 起）：深层的次要元信息让位
    // 给标题（票 55 修复）。
    depth?: number
    // current 当前打开的会话（已知行才有意义）——浅色底高亮。
    current: boolean
    // stopping 该行的停止请求在途（busy 态）。
    stopping: boolean
    // ending 该行的结束请求在途（busy 态，票 60）：禁用防重复。
    ending?: boolean
    // endable 该行给不给“结束”键（票 60）：由调用方按场景决定——树里
    // 只给活跃的远程行，置顶组里每行都给。
    endable?: boolean
    // testid 行根的 data-testid（树里是 chat-row；置顶组的行是
    // chat-open-row——组里的行不进树的按名查找）。
    testid?: string
  }>(),
  { depth: 0, ending: false, endable: false, testid: 'chat-row' },
)

// isDeep 三层及以下不再展示时间/“仅电脑”这类占宽的次要信息：缩进封顶后
// 标题仍需完整可读（完整标题另有 title 提示）。
const isDeep = computed(() => props.depth >= 3)

const emit = defineEmits<{ open: []; stop: []; end: [] }>()

const { t } = useI18n({ useScope: 'global' })

// isActive 活跃圆点按驱动状态（票 68）：不是“没在跑”就有圆点。
const isActive = computed(() => props.row.driver !== 'none')
// isWaiting 等你回话（警示色圆点）：电脑上挂起等回话，或网页行 waitng。
const isWaiting = computed(() => props.row.driver === 'local_waiting' || props.row.state === 'waiting')
// statusLabel 状态词（票 68 用户确认的四种词）：没在跑后跟最近更新时间；
// 在线状态取行上的 agentOnline（不写死）。
const statusLabel = computed(() =>
  t(driverLabelKey(props.row.driver as ConversationDriver, props.row.agentOnline)),
)
</script>

<template>
  <div
    role="button"
    tabindex="0"
    class="chat-row"
    :class="{ 'chat-row--active': props.current, 'chat-row--deep': isDeep }"
    :data-kind="props.row.kind"
    :data-depth="props.depth"
    :data-session-id="props.row.id"
    :data-active="props.current ? 'true' : 'false'"
    :data-running="isActive ? 'true' : 'false'"
    :data-testid="props.testid"
    @click="emit('open')"
    @keydown.enter="emit('open')"
  >
    <!-- 活跃的行才有跳动小圆点（票 55：圆点表达活动；票 68 按驱动状态：
         不是“没在跑”就算活跃；等你回话换警示色）。data-running 是
         “活跃”标记，供工作台用例断言。 -->
    <span
      v-if="isActive"
      class="chat-row__dot"
      :class="{ 'chat-row__dot--waiting': isWaiting }"
      data-testid="chat-row-dot"
      aria-hidden="true"
    ></span>
    <span class="chat-row__title" :title="props.row.title" data-testid="chat-row-name">{{ props.row.title }}</span>
    <!-- 短标识只在同名会话旁显示（票 55）：标题撞名时用于分辨谁是谁。 -->
    <span v-if="props.row.showKey" class="chat-row__key tabular" data-testid="chat-row-key">{{ props.row.shortKey }}</span>
    <!-- 只在电脑上：还没被网页接手的对话（点开建只读跟随行）。 -->
    <span v-if="props.row.onlyComputer" class="chat-row__computer" data-testid="chat-row-computer">
      {{ t('chatConversation.onlyComputer') }}
    </span>
    <!-- 状态词（票 68）：谁在驱动；没在跑后跟最近更新时间（时间仍给 title
         绝对时刻）。 -->
    <span class="chat-row__state" data-testid="chat-row-state">{{ statusLabel }}</span>
    <span
      v-if="props.row.time !== ''"
      class="chat-row__time tabular"
      data-testid="chat-row-time"
      :title="props.row.timeTitle"
    >{{ props.row.time }}</span>
    <!-- 行级停止（票 45 ⑥；票 55 起图标按钮）：stop 阻断冒泡，不得触发行
         导航（键盘 Enter 产生的 click 一并拦住）。 -->
    <button
      v-if="props.row.cancellable"
      type="button"
      class="chat-row__stop"
      :disabled="props.stopping"
      :data-busy="props.stopping ? 'true' : 'false'"
      :aria-label="t('sessions.rowStop')"
      :title="t('sessions.rowStop')"
      data-testid="chat-row-stop"
      @click.stop="emit('stop')"
      @keydown.enter.stop
    >
      <!-- 内联 SVG 方块（票 55：不引入图标库），claude code 同款停止形。 -->
      <svg viewBox="0 0 12 12" fill="currentColor" aria-hidden="true">
        <rect x="1.8" y="1.8" width="8.4" height="8.4" rx="2" />
      </svg>
    </button>
    <!-- 行级结束（票 60）：进程退出（GLOSSARY：区别于“停止”只打断这一
         轮）。endable 由调用方按场景给（树里只有活跃的远程行；置顶组里每
         行都有）。end 阻断冒泡不触发行导航；ending 在途禁用防重复。 -->
    <button
      v-if="props.endable"
      type="button"
      class="chat-row__end"
      :disabled="props.ending"
      :data-busy="props.ending ? 'true' : 'false'"
      :aria-label="t('chatEnd.rowEnd')"
      :title="t('chatEnd.rowEnd')"
      data-testid="chat-row-end"
      @click.stop="emit('end')"
      @keydown.enter.stop
    >
      <!-- 内联 SVG 电源形（票 60：不引入图标库）——“结束进程”读作关机。 -->
      <svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" aria-hidden="true">
        <path d="M6 1.6v3.8" />
        <path d="M3.4 2.9a4 4 0 1 0 5.2 0" />
      </svg>
    </button>
  </div>
</template>

<style lang="scss" scoped>
// 行（票 55）：去卡片改平面行——无描边无投影，选中浅色底、按压深一档，
// 触屏行高不低于 --row-touch；已结束的行不再整体变淡。
.chat-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  min-height: var(--row-touch);
  padding: 7px var(--sp-2);
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
  transition: background var(--dur) var(--ease);

  &:active {
    background: var(--accent-tint-strong);
  }

  &--active,
  &--active:active {
    background: var(--accent-tint);
  }

  &:focus-visible {
    outline: 2px solid var(--accent-ring);
    outline-offset: -2px;
  }

  &__dot {
    flex: none;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
    animation: chat-row-dot-breathe 1.6s var(--ease) infinite;

    // 等你确认（waiting）：警示色（票 55 审查 ④）——必须行动的状态不静默。
    &--waiting {
      background: var(--warning);
    }
  }

  &__title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-14);
    font-weight: 500;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;

    .chat-row--active & {
      font-weight: 600;
    }
  }

  // 短标识（同名会话旁）：等宽小字，第三档灰。
  &__key {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
    font-family: var(--font-mono);
  }

  // “仅电脑”（票 45）：提醒这是电脑上的记录、还没进入网页对话。
  &__computer {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  // 状态词（票 68）：谁在驱动，小字第三档灰（与时间同族）。
  &__state {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
    white-space: nowrap;
  }

  &__time {
    flex: none;
    max-width: 40%;
    font-size: var(--fs-12);
    color: var(--ink-3);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 深嵌套（≥3 层）：缩进已封顶，但窄侧栏里时间与“仅电脑”仍会把标题挤到
  // 只剩几个字——让位给标题本身（完整标题见 title 提示）。短标识保留：
  // 它用于分辨同名会话。
  &--deep {
    .chat-row__time,
    .chat-row__computer {
      display: none;
    }
  }

  // 停止图标（票 55）：安静的图标钮，悬停转警示红——止损入口不再藏在
  // 长按菜单里。透明点击扩展区（审查⑧）：26px 图标钮扩到触屏尺寸，
  // 点偏一点不会误触发行导航。
  &__stop {
    flex: none;
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--ink-3);
    cursor: pointer;
    transition: color var(--dur) var(--ease), background var(--dur) var(--ease);

    &::before {
      content: '';
      position: absolute;
      inset: -9px;
    }

    svg {
      width: 12px;
      height: 12px;
    }

    &:hover:not(:disabled) {
      color: var(--danger);
      background: var(--surface-2);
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

  // 结束图标（票 60）：与停止同族安静的图标钮（形状与 busy 语义一致，
  // 故样式同款另立一份——“&__stop” 的规则被票 55 样式契约按名钉住，不
  // 并选择器）。悬停转警示红；透明点击扩展区到触屏尺寸。
  &__end {
    flex: none;
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--ink-3);
    cursor: pointer;
    transition: color var(--dur) var(--ease), background var(--dur) var(--ease);

    &::before {
      content: '';
      position: absolute;
      inset: -9px;
    }

    svg {
      width: 13px;
      height: 13px;
    }

    &:hover:not(:disabled) {
      color: var(--danger);
      background: var(--surface-2);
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

// 窄侧栏（桌面固定 300px、手机抽屉）：时间先让位，标题保持可读；时间仍
// 在 timeTitle 提示里。容器宽度由树/助手列表声明（container-type）。
@container (max-width: 360px) {
  .chat-row__time {
    display: none;
  }
}

@keyframes chat-row-dot-breathe {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-row__dot {
    animation: none;
  }
}
</style>
