<script setup lang="ts">
// 工作台左栏的会话列表（remote-agent 票 08 + 票 13）：按文件夹（cwd）分组
// 渲染——组头给“路径末段 + 会话数”，可折叠（折叠状态存组件内存，不持久
// 化），含活动会话（running/waiting）的组默认展开、其余组默认折叠（spec
// 决策 19）。票 34（spec 决策 42）起行收敛为两行安静结构：第 1 行展示名
// + 待处理数点 + 相对时间；第 2 行 meta 一体小字——状态点+状态词 · 短编
// 号，代理名（仅列表里有多于一个不同代理名时）、“本机”小字（source≠
// agent 的少数派行）、子代理与“已接管”标记并入同一行。原“远程”chip 与
// 描边状态徽标随两行结构退役。票 16（spec 决策 23）起 /sessions 页并入
// 本组件，两个页面同一形态。本组件只展示与上报选择，数据与导航都由调用
// 方负责；唯一的组件内动作是票 32 的行级停止——活动（running/waiting）
// 远程会话行的“止损”小按钮，调既有免签端点（属主即可，未配对浏览器同样
// 可用），行状态交给既有状态事件流收敛（服务端仍是状态的唯一权威），
// /sessions 页与工作台共用同一实现。分组/展示名/状态/来源/活动时间/代理
// 名整表判定复用 chatWorkspaceModel 纯函数，相对时间复用 formatRelative
// （超过 24 小时回退绝对时间，悬停标题保留完整时刻）。
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { interruptSession } from '@/api/endpoints'
import type { SessionSummary } from '@/api/schema'
import { formatDate } from '@/utils/format'
import {
  agentNamesInUse,
  groupSessions,
  isRemoteSession,
  relativeLabel,
  sessionActivityISO,
  sessionDisplayName,
  stateLabelKey,
  takenOverSessionIDs,
  type SessionGroup,
} from '@/components/chatWorkspaceModel'

const props = defineProps<{ sessions: SessionSummary[]; currentID: string }>()

const emit = defineEmits<{ select: [id: string] }>()

const { t } = useI18n({ useScope: 'global' })

// RowView 是行的展示视图：把判定与文案拼好留给模板，模板只做渲染。
interface RowView {
  id: string
  name: string
  shortKey: string
  remote: boolean
  // agent 是代理归属名（token_name）：仅当整表存在多于一个不同代理名时
  // 才随行给值（票 34）——单代理部署下每行重复同名是噪音，整列省略；
  // 显示时收进 meta 行，不占行首。hook 会话没有代理，恒为空。
  agent: string
  // subAgent 子代理标记是 /sessions 扁平列表随迁的行语义（票 16）：是不
  // 是子代理行，两个页面都要看得到（票 34 起并入 meta 行小字）。
  subAgent: boolean
  // pending 待处理数（票 16 随迁）：票 34 起收成行首名称旁的小数字点，
  // 完整“N 条待处理”文案在悬停 title。
  pending: number
  // takenOver“已接管”标记（票 22，spec 决策 34）：与 agent 行同键的
  // hooks 行——接管后两行并存、各自演进，agent 行是主要的活动对话行，
  // hooks 行只弱标注提醒“远程对话在那一行”（票 34 起并入 meta 行小字）。
  takenOver: boolean
  // cancellable 行级停止的显示条件（票 32）：远程会话（source=agent）且
  // 仍在活动（running/waiting）——hooks 行没有远程对话可停，已收敛的行
  // 没有止损需求，都不显示按钮。
  cancellable: boolean
  stateKey: string | null
  state: string
  time: string
  timeTitle: string
}

// toRow 行的展示视图全部新对象：输入数组与对象不被改动（不可变约定）。
// takenOver 是整表判定（takenOverSessionIDs）里查自己，showAgentName 是
// 整表判定（agentNamesInUse 多于一个不同名）的结论——都判定一次算好传
// 进来，行内不做跨行比较。
function toRow(session: SessionSummary, takenOver: ReadonlySet<string>, showAgentName: boolean): RowView {
  // 活动时间（ui 评审修复 3）：last_event_at 优先、created_at 兜底（远程
  // 链路的服务端目前不回填 last_event_at）；都缺为空串，不渲染时间。
  const activityISO = sessionActivityISO(session)
  const state = session.state ?? 'idle'
  return {
    id: session.id,
    name: sessionDisplayName(session),
    shortKey: session.short_key,
    remote: isRemoteSession(session),
    agent: showAgentName && isRemoteSession(session) ? (session.token_name ?? '') : '',
    subAgent: session.sub_agent === true,
    pending: session.pending_requests ?? 0,
    takenOver: takenOver.has(session.id),
    cancellable: isRemoteSession(session) && (state === 'running' || state === 'waiting'),
    stateKey: stateLabelKey(session.state),
    state,
    time: activityISO === '' ? '' : relativeLabel(activityISO, new Date(), t),
    timeTitle: activityISO === '' ? '' : formatDate(activityISO),
  }
}

// GroupView 是组的展示视图：分桶排序后的组加行视图，模板不再做判定。
interface GroupView {
  key: string
  label: string
  hasActive: boolean
  rows: RowView[]
}

// groupHasActive 组里有没有活动会话（running/waiting）：等待审批与进行中
// 都是需要用户行动/关注的状态，这类组默认展开。
function groupHasActive(group: SessionGroup): boolean {
  return group.rows.some((session) => session.state === 'running' || session.state === 'waiting')
}

// groups 分组视图（票 13）：groupSessions 纯函数负责分桶与排序（组内/组间
// 都按最近活动倒序），行视图在这里一次拼好，模板只渲染。“已接管”判定
// （票 22）与代理名整表判定（票 34）都对整表算一次：同键 agent 行存在即
// hooks 行已接管；不同代理名多于一个行内才显示归属。
const groups = computed<GroupView[]>(() => {
  const takenOver = takenOverSessionIDs(props.sessions)
  const showAgentName = agentNamesInUse(props.sessions).size > 1
  return groupSessions(props.sessions).map((group) => ({
    key: group.key,
    label: group.label,
    hasActive: groupHasActive(group),
    rows: group.rows.map((session) => toRow(session, takenOver, showAgentName)),
  }))
})

// collapsed 折叠记忆（组件内存，不持久化）：记录被手动收起或默认收起的组
// 键。只增改整个 Set（不可变更新），不原地改。
const collapsed = ref<ReadonlySet<string>>(new Set())

// seeded 首次分组时按“含活动会话展开、其余折叠”初始化折叠记忆；之后 props
// 刷新不再重置用户手动展开/收起的状态。
let seeded = false

watch(
  groups,
  (next) => {
    if (seeded || next.length === 0) return
    seeded = true
    // hasActive 已在组视图里算好：有活动组（running/waiting）时活动组展开、
    // 其余折叠——把注意力让给需要行动的组；一个活动组都没有时不收任何组
    // （全收起会让列表看起来像空的，与“默认展开”的初衷相悖）。
    if (next.some((group) => group.hasActive)) {
      collapsed.value = new Set(next.filter((group) => !group.hasActive).map((group) => group.key))
    }
  },
  { immediate: true },
)

// isExpanded 组的展开态：不在折叠记忆里即展开（只看组键，组视图形状无关）。
function isExpanded(group: { key: string }): boolean {
  return !collapsed.value.has(group.key)
}

// toggle 点组头切换折叠：换新 Set（不可变），不原地增删。
function toggle(key: string): void {
  const next = new Set(collapsed.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  collapsed.value = next
}

// —— 行级停止（票 32）：列表行的“止损”出口 ——

// stoppingIDs 行级停止的在途集合：点击即入集合置 busy（防重复提交），
// 请求返回（无论成败）即移除——行状态不在这里手工改写，收敛交给既有
// 状态事件流（服务端仍是状态的唯一权威，与会话详情同一口径）。全程
// 新 Set（不可变约定）。
const stoppingIDs = ref<ReadonlySet<string>>(new Set())

// isStopping 该行的停止请求是否在途（busy 态的门）。
function isStopping(id: string): boolean {
  return stoppingIDs.value.has(id)
}

// stopRow 行级停止：调既有免签端点 POST /sessions/{id}/interrupt（属主
// 即可、不绑签名状态——未配对浏览器同样能止损；与对话内停止键同路）。
// 失败 toast 服务端可读消息并解除 busy，按钮恢复可重试。
async function stopRow(row: RowView): Promise<void> {
  if (isStopping(row.id)) return
  stoppingIDs.value = new Set([...stoppingIDs.value, row.id])
  try {
    await interruptSession(row.id)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.chatStopFailed'))
  } finally {
    stoppingIDs.value = new Set([...stoppingIDs.value].filter((id) => id !== row.id))
  }
}
</script>

<template>
  <div class="chat-session-list" data-testid="chat-session-list">
    <section
      v-for="group in groups"
      :key="group.key"
      class="chat-session-list__group"
      :data-folder="group.key"
      :data-expanded="isExpanded(group) ? 'true' : 'false'"
      data-testid="chat-session-group"
    >
      <!-- 组头：路径末段（完整路径在 title 提示）+ 会话数；缺 cwd 与项目
           名（旧服务端）的会话归兜底组，组头用 i18n 文案。 -->
      <button
        type="button"
        class="chat-session-list__ghead"
        :title="group.key !== '' ? group.key : undefined"
        :aria-expanded="isExpanded(group) ? 'true' : 'false'"
        data-testid="chat-session-group-head"
        @click="toggle(group.key)"
      >
        <van-icon :name="isExpanded(group) ? 'arrow-down' : 'arrow'" class="chat-session-list__garrow" />
        <span class="chat-session-list__glabel" data-testid="chat-session-group-label">
          {{ group.label !== '' ? group.label : t('sessions.groupUnknown') }}
        </span>
        <span class="chat-session-list__gcount tabular" data-testid="chat-session-group-count">{{ group.rows.length }}</span>
      </button>
      <!-- 会话行（票 32 起由 button 改 div role=button；票 34 起两行安静
           结构）：行内要放“停止”小按钮——HTML 不允许按钮嵌按钮（焦点顺
           序与无语义嵌套都会坏），/sessions 页 L2 目录行同款形态（role +
           tabindex + Enter 激活）是仓库既有先例；点击语义与原来完全一致。 -->
      <div
        v-for="row in (isExpanded(group) ? group.rows : [])"
        :key="row.id"
        role="button"
        tabindex="0"
        class="chat-session-list__row"
        :class="{
          'chat-session-list__row--active': row.id === currentID,
          // ended 行置灰（票 06 随迁）：/exit 或到期清理后的行弱化显示，
          // 但仍可点开看历史。
          'chat-session-list__row--ended': row.state === 'ended',
        }"
        :data-active="row.id === currentID ? 'true' : 'false'"
        data-testid="chat-session-item"
        :data-session-id="row.id"
        @click="emit('select', row.id)"
        @keydown.enter="emit('select', row.id)"
      >
        <!-- 第 1 行：展示名（截断）+ 待处理数点 + 相对时间（小字灰，悬停
             给完整时刻——相对时间的 title 契约从旧 stamp 容器随迁到这里）。 -->
        <span class="chat-session-list__head">
          <span class="chat-session-list__name">{{ row.name }}</span>
          <!-- 待处理数点（票 06 随迁，票 34 收成小数字点）：只看得出哪里
               在等，强调色底白字小圆；完整“N 条待处理”文案在悬停 title，
               可读性不减。 -->
          <span
            v-if="row.pending > 0"
            class="chat-session-list__pending"
            data-testid="chat-session-pending"
            :title="t('sessions.pendingCount', { n: row.pending })"
          >{{ row.pending }}</span>
          <span
            v-if="row.time !== ''"
            class="chat-session-list__time tabular"
            data-testid="chat-session-time"
            :title="row.timeTitle"
          >{{ row.time }}</span>
        </span>
        <!-- 第 2 行 meta 一体小字（票 34）：状态点+状态词 · 短编号，代理
             名（仅多代理时）/“本机”小字/子代理/已接管并入同一行，行级
             停止按钮靠右。 -->
        <span class="chat-session-list__meta">
          <span
            v-if="row.stateKey !== null"
            class="chat-session-list__state"
            :class="`chat-session-list__state--${row.state}`"
            data-testid="chat-session-state"
          ><span class="chat-session-list__statedot" aria-hidden="true"></span>{{ t(row.stateKey) }}</span>
          <!-- 状态词与短编号之间的分隔点：两侧都在场才渲染，不落单。 -->
          <span v-if="row.stateKey !== null && row.shortKey !== ''" class="chat-session-list__dot" aria-hidden="true">·</span>
          <span v-if="row.shortKey !== ''" class="chat-session-list__key tabular" data-testid="chat-session-key">{{ row.shortKey }}</span>
          <!-- 代理归属名（票 13 引入，票 34 收进 meta 行且仅多代理时显示）：
               单代理部署下每行重复同名是噪音，整列省略。 -->
          <span v-if="row.agent !== ''" class="chat-session-list__agent" data-testid="chat-session-agent">{{ row.agent }}</span>
          <!-- “本机”来源小字（票 34）：“远程”chip 已删（多数派远程会话每
               行重复无信息量），source≠agent 的少数派行才标注。 -->
          <span v-if="!row.remote" class="chat-session-list__local" data-testid="chat-session-local">{{ t('sessions.localSource') }}</span>
          <!-- 子代理标记（票 06 随迁，票 16；票 34 并入 meta 行小字）。 -->
          <span v-if="row.subAgent" class="chat-session-list__sub" data-testid="chat-session-subagent">{{ t('inbox.subAgent') }}</span>
          <!-- “已接管”（票 22，spec 决策 34；票 34 并入 meta 行小字）：与
               agent 行同键的 hooks 行弱标注——远程对话以 agent 行为准，
               这里只提示血统。 -->
          <span
            v-if="row.takenOver"
            class="chat-session-list__taken"
            data-testid="chat-session-taken-over"
          >{{ t('agentPanel.takenOverMark') }}</span>
          <!-- 行级停止（票 32）：活动远程会话行的止损小按钮。调既有免签
               端点（属主即可），点击后行经既有状态事件流收敛“已结束”，
               这里不手工改行状态。stop/keydown 阻断冒泡——行内按钮不得
               触发行导航（键盘 Enter 产生的 click 一并拦住）；在途置 busy
               防重复提交，失败 toast 后可重试。 -->
          <button
            v-if="row.cancellable"
            type="button"
            class="chat-session-list__stop"
            :disabled="isStopping(row.id)"
            :data-busy="isStopping(row.id) ? 'true' : 'false'"
            data-testid="chat-session-stop"
            @click.stop="stopRow(row)"
            @keydown.enter.stop
          >
            {{ t('sessions.rowStop') }}
          </button>
        </span>
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
.chat-session-list {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  min-height: 0;

  // 分组（票 13）：组与组之间留缝，组头与行在同一 section 里。
  &__group {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }

  // 组头（票 34 降一档）：小一号、字距拉开、灰度更低——目录层级要立得住，
  // 不与普通行抢灰度；左侧箭头示意可折叠，右侧会话数同灰度。
  &__ghead {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    width: 100%;
    padding: var(--sp-1);
    border: none;
    background: transparent;
    text-align: left;
    cursor: pointer;
    transition: color var(--dur) var(--ease);

    &:hover {
      color: var(--ink-3);
    }
  }

  &__garrow {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  &__glabel {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    letter-spacing: 0.06em;
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__gcount {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-variant-numeric: tabular-nums;
  }

  &__row {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    box-shadow: var(--shadow-xs);
    text-align: left;
    cursor: pointer;
    transition: border-color var(--dur) var(--ease), background var(--dur) var(--ease);

    // 当前会话高亮：强调色描边 + 浅底，一眼可辨正在聊的是谁。
    &--active {
      border-color: var(--accent);
      background: var(--accent-tint);
    }

    // ended 行置灰（票 06 随迁，票 16）：整行弱化但保留可点。
    &--ended {
      opacity: 0.55;
    }
  }

  // 第 1 行（票 34）：名称吃掉余宽，待处理数点与相对时间靠右成组。
  &__head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 待处理数点（票 06 随迁，票 34 收形）：名称右侧的强调色小数字点——
  // 在等的事一眼可辨又不占徽标位；完整文案在悬停 title。
  &__pending {
    flex-shrink: 0;
    min-width: var(--sp-4);
    padding: 0 var(--sp-1);
    border-radius: 999px;
    background: var(--accent);
    color: var(--surface);
    font-size: var(--fs-11);
    font-weight: 600;
    line-height: var(--sp-4);
    text-align: center;
    font-variant-numeric: tabular-nums;
  }

  // 相对时间（票 34 从 meta 行挪到行首右侧）：小字灰，悬停 title 保留
  // 完整时刻（契约自旧 stamp 容器随迁）。
  &__time {
    flex-shrink: 0;
    max-width: 40%;
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 第 2 行 meta（票 34）：一体小字灰，行内各要素之间用分隔点与留白分层，
  // 停止按钮靠右收尾。
  &__meta {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
    min-width: 0;
  }

  // 状态 = 彩色小圆点 + 词（票 34）：替代旧描边徽标——running 强调色、
  // waiting 警示色、idle/ended 灰；点色随状态换，文字保持安静小字。
  &__state {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 500;
    color: var(--ink-3);

    &--running {
      color: var(--accent-strong);

      .chat-session-list__statedot {
        background: var(--accent);
        // 呼吸动画（可选增强）：运行中的“活”感；减弱动效偏好下退化。
        animation: session-dot-breathe 1.6s var(--ease) infinite;
      }
    }

    &--waiting {
      color: var(--warning);

      .chat-session-list__statedot {
        background: var(--warning);
      }
    }

    &--idle,
    &--ended {
      color: var(--ink-4);

      .chat-session-list__statedot {
        background: var(--ink-4);
      }
    }
  }

  &__statedot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ink-4);
  }

  &__dot {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  // 短编号（票 34 并入 meta 行）：安静等宽小字，不再带底色徽标。
  &__key {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
  }

  // 代理归属名（票 34 并入 meta 行，仅多代理时渲染）：与短编号同档弱字。
  &__agent {
    flex-shrink: 0;
    max-width: 40%;
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // “本机”来源小字（票 34）：source≠agent 的少数派行才标注——比归属名
  // 高一档灰度，扫一眼能挑出来，又不与状态抢视觉。
  &__local {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-3);
  }

  // 子代理标记（票 06 随迁，票 16；票 34 并入 meta 行小字）：保留警示色
  // 语义，去底色徽标形态。
  &__sub {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--warning);
  }

  // “已接管”（票 22，spec 决策 34；票 34 并入 meta 行小字）：低调中性小
  // 字——只提示血统归属，不与状态/警示抢视觉（远程对话行才是主对话）。
  &__taken {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  // 行级停止（票 32）：安静的止损小按钮——常态弱化（描边 + 淡字），悬停
  // 转警示红传达“这是打断动作”；在途（disabled）降透明度。与 meta 行
  // 同一字号档（fs-11），靠右收尾不抢行的视觉重心。
  &__stop {
    flex-shrink: 0;
    margin-left: auto;
    border: 1px solid var(--border);
    background: transparent;
    color: var(--ink-3);
    font-size: var(--fs-11);
    line-height: var(--sp-5);
    border-radius: var(--radius-sm);
    padding: 0 var(--sp-2);
    cursor: pointer;
    transition: color var(--dur) var(--ease), border-color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      color: var(--danger);
      border-color: var(--danger);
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

// 状态点呼吸（票 34，可选增强）：减弱动效偏好下退化为静态点。
@keyframes session-dot-breathe {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-session-list__statedot {
    animation: none;
  }
}
</style>
