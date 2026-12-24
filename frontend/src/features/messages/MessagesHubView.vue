<!--
  MessagesHubView —— 「消息」tab（2026-10-03 全局 IA 重组）。

  ## 重组动机

  重组前这三类东西分散在三处，用户为了「看一眼今天有什么要我处理」要点三个地方：
    - 重要邮件 → /email（要在「重要」分类里翻）
    - 订阅新闻 → /rss
    - 任务与系统消息 → 顶栏铃铛 → /notifications
  它们其实是**同一件事的三个来源**：外部世界给这个人的待处理输入。拆开的结果是
  用户必须自己记住「哪类在哪」，而不是让平台替他聚合。

  重组后：三类合并成一条按时间倒序的统一时间线，顶部 chips 切来源。
  「全部」这一档就是答案本身——今天有什么要我处理，一条流看完。

  ## 三个来源各自能独立失败 —— 这是刻意的

  与 NotesHubView 不同，这里的三个来源**不在同一个存储层**：
    - 邮件 → 本地加密库（local_emails），库未解锁就查不到
    - 订阅 → 服务端 /api/rss/*（remote-only 部署下可能 503）
    - 任务消息 → 服务端 /api/notifications（同样可能 503）
  所以一个源挂掉时另外两个**必须照常显示**。任何一次失败都只降级成
  「顶部一条说明哪个来源没加载上 + 该来源为空」，绝不整页报错——
  一个订阅源挂了就看不到邮件，是不可接受的退化。

  曾经这里用 `dbNotReady`（由**邮件**一路的失败推导）在失败时整页换成
  「本地库未解锁，请解锁」：订阅和任务已经加载成功的内容会被一起收走，
  而且用户被引导去按一个解决不了问题的按钮。listEmails 的失败原因也不止
  「未解锁」（schema 迁移、加密配置、字段类型都能抛），把它一律说成
  「未解锁」本身就是错的诊断。现在改成：整页只保留一条 per-source 错误条，
  仅当**三个来源全挂**时才认为页面不可用。

  路由：`/messages`；进入：BottomNav 4 tab 的「消息」入口。
  深链：/email/:id、/rss/items/:id、/notifications 均保留。

  ## 2026-10-06：日历搬进本 tab，作为第二档看法

  顶部现在有两档：**时间线**（原来这一屏）与**日历**（月视图 + 当日议程）。
  独立路由 /calendar 仍保留，可直接深链进月视图。

  放在这里的理由不是「日历属于消息」，而是两件事本来就是一件：
  时间线回答「有什么要我处理」，月视图回答「什么时候」。
  用户问「我周三几点有空」时，他脑子里那批待办和那天的日程是同一张图；
  让他在两个一级入口之间来回跳，等于要求他自己做平台该做的聚合。

  形态上刻意**没有**把日历塞进来源 chips 当第 4 档——见 setView 处的注释。
  代价是本视图从「一条流」变成了「两档互斥的流」，所以：
  - 标题栏动作跟着档走（时间线：全部已读/管理订阅；日历：新建日程）。
    HeaderActionsPortal 的注入点全 App 唯一，同页挂两份是抢同一个容器。
  - 来源 chips 只在时间线档出现。日历自带来源筛选（勾掉即隐藏一类条目），
    再套一层「全部/邮件/订阅/任务」会让人以为月格受邮件未读数影响。
  - 三个来源的 per-source 降级条也只属于时间线档：切到日历时，
    「邮件订阅挂了」横在月视图上方，而它管的事用户这会儿看不见。
-->
<template>
  <div class="msg-hub">
    <HeaderActionsPortal>
        <!--
          2026-12-23 第一波极简：标题栏只留一个「筛选与视图」入口，
          原来并排的「全部已读 / 管理订阅」收进面板的快捷操作区（二次展开）。
          日历在嵌入态不注入自己的标题栏（见 CalendarView 注释），动作上收到这里，
          通过 CalendarView expose 出来的 openCreate 触发新建面板。
        -->
        <button
          class="hdr-action"
          type="button"
          :aria-label="t('messagesHub.action.openFilter')"
          data-testid="msg-hub-filter-open"
          @click="filterOpen = true"
        >
          <span class="material-symbols-outlined" aria-hidden="true">tune</span>
          <span class="sr-only">{{ t('messagesHub.action.openFilter') }}</span>
        </button>
        <button
          v-if="view === 'calendar'"
          class="hdr-action"
          type="button"
          :aria-label="t('calendar.action.newEvent')"
          data-testid="msg-hub-new-event"
          @click="newEventFromHeader()"
        >
          <span class="material-symbols-outlined" aria-hidden="true">add</span>
        </button>
      </HeaderActionsPortal>

      <!-- 第一波：只回答「今天有什么要我处理」。概览 + 一条按时间倒序的统一流。 -->
      <section v-if="view === 'timeline'" class="hub-hero" data-testid="msg-hub-hero">
        <p class="hub-hero-eyebrow">
          {{ t('messagesHub.hero.eyebrow') }}<template v-if="todayLabel"> · {{ todayLabel }}</template>
        </p>
        <h1 class="hub-hero-title">{{ t('messagesHub.hero.title') }}</h1>
        <p class="hub-hero-summary">
          {{ t('messagesHub.hero.summary', { total: allRows.length, unread: globalUnread }) }}
        </p>
      </section>

      <!-- 消息分类 + 快速检索（2026-12-23）：首屏直接可用，不再需要先打开面板。
           分类是单一维度（全部/未读/重要/邮件/订阅/任务），检索跨三来源本地过滤。 -->
      <section v-if="view === 'timeline'" class="msg-controls" data-testid="msg-hub-controls">
        <form class="msg-search" role="search" @submit.prevent>
          <span class="material-symbols-outlined msg-search-icon" aria-hidden="true">search</span>
          <input
            v-model="query"
            class="msg-search-input"
            type="search"
            enterkeyhint="search"
            :placeholder="t('messagesHub.search.placeholder')"
            :aria-label="t('messagesHub.search.placeholder')"
            data-testid="msg-hub-search"
          />
          <button
            v-if="query"
            type="button"
            class="msg-search-clear"
            :aria-label="t('messagesHub.search.clear')"
            data-testid="msg-hub-search-clear"
            @click="query = ''"
          >
            <span class="material-symbols-outlined" aria-hidden="true">close</span>
          </button>
        </form>
        <div
          class="msg-cats"
          role="tablist"
          :aria-label="t('messagesHub.categories.label')"
          data-testid="msg-hub-categories"
        >
          <button
            v-for="c in categoryOptions"
            :key="c.value"
            type="button"
            role="tab"
            class="msg-cat"
            :class="{ active: activeCategory === c.value }"
            :aria-selected="activeCategory === c.value ? 'true' : 'false'"
            :data-testid="`msg-cat-${c.value}`"
            @click="setCategory(c.value)"
          >
            <span>{{ c.label }}</span>
            <span v-if="c.count > 0" class="msg-cat-count">{{ c.count }}</span>
          </button>
        </div>
        <p v-if="query.trim()" class="search-summary" data-testid="msg-hub-search-summary">
          <span>{{ t('messagesHub.search.results', { count: rows.length }) }}</span>
          <button type="button" class="link-btn" data-testid="msg-hub-search-reset" @click="query = ''">
            {{ t('messagesHub.search.clear') }}
          </button>
        </p>
      </section>

      <!-- 非默认分类时给一条当前视图提示，点它回到面板改筛选；默认「全部」不占位。 -->
      <button
        v-if="view === 'timeline' && source !== 'all'"
        type="button"
        class="filter-active"
        data-testid="msg-hub-filter-active"
        @click="filterOpen = true"
      >
        <span class="material-symbols-outlined" aria-hidden="true">filter_list</span>
        <span class="filter-active-label">
          {{ t('messagesHub.filter.active', { name: activeCategoryLabel }) }}
        </span>
        <span class="material-symbols-outlined filter-active-chevron" aria-hidden="true">chevron_right</span>
      </button>

      <!-- 时间线这一档的全部内容。三个来源的降级条 / 骨架屏 / 列表 / 空态
           都属于这一档：切到日历时它们必须整体消失，否则一个「邮件订阅挂了」
           的提示会横在月视图上方，而它管的事用户这会儿根本看不见。 -->
      <template v-if="view === 'timeline'">
      <!-- per-source 降级条：哪个来源没加载上就点名哪个，不牵连已成功的来源。
           只在**确实有来源失败**时出现，全部成功时不占任何纵向空间。 -->
      <p v-if="failedSources.length" class="src-error" role="status" data-testid="msg-hub-src-error">
        <span class="material-symbols-outlined" aria-hidden="true">cloud_off</span>
        <span>{{ t('messagesHub.partialFailure', { sources: failedSources.join(' · ') }) }}</span>
        <button type="button" class="src-retry" @click="load">{{ t('common.retry') }}</button>
      </p>

      <div v-if="loading" class="state">
        <Skeleton :count="4" />
      </div>

      <template v-else>
        <ul v-if="rows.length" class="row-list" data-testid="messages-hub-list">
          <li v-for="row in rows" :key="`${row.kind}:${row.id}`">
            <button
              class="row"
              type="button"
              :class="{ unread: row.unread, urgent: row.urgent }"
              @click="open(row)"
            >
              <!-- 未读此前只靠左边框色 + 字重 + 底色表达，读屏用户完全无从分辨。
                   补一份仅读屏可见的标记；.sr-only 是 scoped 规则，不依赖全局。 -->
              <span v-if="row.unread" class="sr-only">{{ t('messagesHub.unreadBadge', { count: 1 }) }}</span>
              <span class="row-icon" :class="row.kind" aria-hidden="true">
                <span class="material-symbols-outlined">{{ sourceIcon(row.kind) }}</span>
              </span>
              <span class="row-main">
                <span class="row-head">
                  <span class="row-source">{{ t(`messagesHub.filter.${row.filterKey}`) }}</span>
                  <span v-if="row.important" class="row-flag">{{ t('messagesHub.badge.important') }}</span>
                  <span class="row-time">{{ formatRelative(row.ts, t) }}</span>
                </span>
                <span class="row-title">{{ row.title }}</span>
                <span v-if="row.subtitle" class="row-subtitle">{{ row.subtitle }}</span>
                <span v-if="row.preview" class="row-preview">{{ row.preview }}</span>
                <span v-if="row.action" class="row-action">
                  <span class="material-symbols-outlined" aria-hidden="true">auto_awesome</span>
                  {{ t('messagesHub.meta.suggestedAction', { action: row.action }) }}
                </span>
              </span>
            </button>
          </li>
        </ul>

        <EmptyState
          v-else-if="query.trim()"
          icon="🔍"
          :title="t('messagesHub.search.empty')"
          :hint="t('messagesHub.search.emptyHint')"
          :action-label="t('messagesHub.search.clear')"
          size="sm"
          @action="query = ''"
        />
        <EmptyState
          v-else-if="activeCategory !== 'all'"
          icon="🔍"
          :title="t('messagesHub.empty.filtered')"
          :hint="t('messagesHub.empty.filteredHint')"
          :action-label="t('messagesHub.filter.all')"
          size="sm"
          @action="setCategory('all')"
        />
        <EmptyState
          v-else
          icon="📭"
          :title="t('messagesHub.empty.title')"
          :hint="t('messagesHub.empty.hint')"
          :action-label="t('messagesHub.action.manageFeeds')"
          size="sm"
          @action="go('/rss/add')"
        />

      </template>
      </template>

      <!--
        日历这一档。用 defineAsyncComponent 而不是静态 import：
        /messages 本身就是懒加载路由，静态 import 会把日历（Intl 时区换算 +
        月宫格 + 3 个来源的 feed 解析）并进同一个 chunk，等于让「只想看未读邮件」
        的用户为日历付首屏流量。异步组件保证它仍是独立 chunk，点到这一档才下载。

        embedded：告诉 CalendarView 不要注入自己的标题栏（动作已上收到上面）。
        状态不隔离——useCalendarStore 是 Pinia 单例，与 /calendar 路由共用同一份，
        所以「时间线 → 日历 → 时间线」来回切不会重新取数或丢掉当前月份。
      -->
      <AsyncCalendarView
        v-else
        ref="calendarRef"
        embedded
        data-testid="msg-hub-calendar"
      />

      <!-- 二次展开：筛选、视图切换与快捷操作都收进这一张面板。
           第一波只留概览 + 列表；需要换来源或去管理页时再进来。 -->
      <BottomSheet
        v-model="filterOpen"
        :title="t('messagesHub.filter.title')"
        data-testid="msg-hub-filter-sheet"
      >
        <div class="sheet-group">
          <h3 class="sheet-label">{{ t('messagesHub.view.label') }}</h3>
          <ViewSegmentBar
            :model-value="view"
            :options="viewOptions"
            :aria-label="t('messagesHub.view.label')"
            @update:model-value="setView"
          />
        </div>

        <div v-if="view === 'timeline'" class="sheet-group">
          <h3 class="sheet-label">{{ t('messagesHub.filter.sources') }}</h3>
          <SourceFilterBar
            :model-value="source"
            :options="sourceOptions"
            :aria-label="t('messagesHub.filter.sources')"
            @update:model-value="setSource"
          />
        </div>

        <div v-if="view === 'timeline'" class="sheet-group">
          <h3 class="sheet-label">{{ t('messagesHub.filter.quickActions') }}</h3>
          <nav class="see-all" :aria-label="t('messagesHub.filter.quickActions')">
            <button
              type="button"
              class="see-all-btn"
              :disabled="!visibleUnread"
              data-testid="msg-hub-mark-all"
              @click="handleMarkAllRead"
            >
              <span class="material-symbols-outlined" aria-hidden="true">done_all</span>
              <span class="see-all-label">{{ t('messagesHub.action.markAllRead') }}</span>
              <span class="see-all-chevron material-symbols-outlined" aria-hidden="true">chevron_right</span>
            </button>
            <button
              type="button"
              class="see-all-btn"
              data-testid="msg-hub-manage-feeds"
              @click="go('/rss')"
            >
              <span class="material-symbols-outlined" aria-hidden="true">rss_feed</span>
              <span class="see-all-label">{{ t('messagesHub.action.manageFeeds') }}</span>
              <span class="see-all-chevron material-symbols-outlined" aria-hidden="true">chevron_right</span>
            </button>
            <button
              type="button"
              class="see-all-btn"
              data-testid="msg-hub-open-mail"
              @click="go('/email')"
            >
              <span class="material-symbols-outlined" aria-hidden="true">mail</span>
              <span class="see-all-label">{{ t('messagesHub.action.openMail') }}</span>
              <span class="see-all-chevron material-symbols-outlined" aria-hidden="true">chevron_right</span>
            </button>
          </nav>
        </div>
      </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { EmptyState, Skeleton } from '../../components'
import BottomSheet from '../../components/base/BottomSheet.vue'
import SourceFilterBar from '../../components/interactive/SourceFilterBar.vue'
import ViewSegmentBar from '../../components/interactive/ViewSegmentBar.vue'
import HeaderActionsPortal from '../../components/layout/HeaderActionsPortal.vue'
import { ICON, type IconName } from '../../constants/icons'
import { rssApi, type RSSItem } from '../../api/rss'
import {notificationsApi,type Notification} from '../../api/notifications'
import {assertAuthSession,captureAuthSession,useAuthStore} from '../../stores/auth'
import {overlayRssItemStates} from '../rss/rss-item-state'
import { useNotificationStore } from '../../stores/notification'
import { listEmails, markRead as markEmailRead, type LocalEmail } from '../email/emails-store'
import { notificationSourceLabel } from './sourceLabels'
import { filterMessages, countMessageCategories, type MessageCategory } from './message-filter'
import { hubViewQuery, parseHubView, type HubView } from './hub-view.ts'
import { formatRelative, toEpochSeconds } from '../../utils/relative-time'

defineOptions({ name: 'MessagesHubView' })

const { t, locale } = useI18n()
const router = useRouter()
const route = useRoute()
const notifications = useNotificationStore()
const auth=useAuthStore()
let generation=0,readVersion=0,loadedSession:ReturnType<typeof captureAuthSession>|null=null
let rssStatusRead=0,rssRefreshQueued=false

/**
 * 日历是「消息」这一 tab 的第二档看法，异步挂载。
 * 见模板里的注释：这里用 defineAsyncComponent 而不是静态 import，是为了不让
 * 日历代码进 /messages 的 chunk。
 */
const AsyncCalendarView = defineAsyncComponent(() => import('../calendar/CalendarView.vue'))
/** 嵌入态的 CalendarView 实例；只用到它 expose 出来的 openCreate。 */
const calendarRef = ref<{ openCreate?: () => void } | null>(null)

type RowKind = 'email' | 'rss' | 'task'
interface HubRow {
  kind: RowKind
  filterKey: RowKind
  id: string
  ts: number
  title: string
  subtitle: string
  preview: string
  action: string
  unread: boolean
  urgent: boolean
  important: boolean
  to: string
  /**
   * 点击时的副作用（已读上报）。**返回 promise**，好让「全部已读」能等它落地。
   * 失败不阻断跳转：内部各自 catch，界面不弹 toast 打断心流。
   */
  onOpen?: () => Promise<unknown>
}

type Source = 'all' | RowKind

const PAGE = 50

/**
 * 「消息」tab 的两档看法：倒序统一时间线 / 月视图 + 当日议程。
 *
 * 为什么不把日历做成来源 chips 里的第 4 档：chips 的语义是**筛选**——
 * 底下永远是同一条流，它换的是「流里看哪几类」，所以能带未读角标。
 * 日历是另一种**形态**，点下去底下的东西要整个换掉。混成一个控件时，
 * 用户点「日历」发现下面还是一条消息流，或者月视图上方挂着「未读 12」的角标，
 * 都会去找一个并不存在的过滤关系。
 */
/**
 * 2026-12-23：分类 + 快速检索。
 * category 是单一维度（全部/未读/重要/邮件/订阅/任务）；source 由它派生，
 * 供底部面板的「来源」筛选与既有语义复用。query 为本地全文检索词。
 */
const category = ref<MessageCategory>('all')
const query = ref('')
const source = computed<Source>(() =>
  category.value === 'email' || category.value === 'rss' || category.value === 'task' ? category.value : 'all',
)
function setCategory(next: MessageCategory) {
  category.value = next
}
/** 面板里的「来源」只改来源维度：选「全部」或某个来源都会回到 source 对应的分类。 */
function setSource(next: string) {
  category.value = next === 'email' || next === 'rss' || next === 'task' ? next : 'all'
}

// 从 URL 起步而不是恒为 'timeline'：/messages?view=calendar 要能直接进日历档，
// 这样「今天的日程」可以被分享/收藏。解析与 query 拼装都在 hub-view.ts 里，
// 因为「切档不能吃掉 ?source= 深链」这条要求只有一个用例守得住，内联写会漏。
const view = ref<HubView>(parseHubView(route.query.view))

/** 二次展开面板（筛选 / 视图 / 快捷操作）。第一波不占屏。 */
const filterOpen = ref(false)

/** 今日日期（跟随应用语言，不硬编码中文格式）。 */
const todayLabel = computed(() => {
  try {
    const tag = String(locale.value || '') || undefined
    return new Intl.DateTimeFormat(tag, { month: 'long', day: 'numeric', weekday: 'short' }).format(new Date())
  } catch {
    return ''
  }
})

const viewOptions = computed(() => [
  { value: 'timeline', label: t('messagesHub.view.timeline'), icon: ICON.viewTimeline },
  // 复用 nav.calendar，不再加一个同义的 messagesHub.view.calendar：
  // 同一个词在同一个界面出现两次就该共用一个 key，否则改文案必漏一处。
  { value: 'calendar', label: t('nav.calendar'), icon: ICON.viewCalendar },
])

/**
 * 切分段。用 replace 而不是 push：切档不是一次「前进」，
 * 否则连点几下分段之后，用户要按十几次后退才能离开这个 tab。
 */
function setView(next: string) {
  const target = parseHubView(next)
  view.value = target
  filterOpen.value = false
  const query = hubViewQuery(target, route.query)
  // 同一个引用 = 已经在目标态，跳过这次导航（否则空转一次 replace 改写同一个 URL）
  if (query !== route.query) void router.replace({ query })
}

/** 标题栏「新建日程」：动作在宿主，真正开面板的是嵌入的日历。 */
function newEventFromHeader() {
  calendarRef.value?.openCreate?.()
}

const loading = ref(true)
/** 加载失败的来源（用 i18n 的来源名展示给用户）。空数组 = 三个都成功。 */
const failedSources = ref<string[]>([])
const emails = ref<LocalEmail[]>([])
const rssItems = ref<Awaited<ReturnType<typeof rssApi.listItems>>>([])
const taskItems = ref<typeof notifications.inbox>([])

function preview(raw: string | null | undefined, max = 140): string {
  if (!raw) return ''
  const text = raw
    .replace(/<[^>]*>/g, ' ')
    .replace(/[#*_>`~\[\]()]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return text.length > max ? `${text.slice(0, max)}…` : text
}

/** RSS 的 publishedAt 可能缺（有的源不给），回落到 fetchedAt，否则整条会排到最末。 */
function rssTime(item: { publishedAt?: string; fetchedAt: string }): number {
  const raw = item.publishedAt || item.fetchedAt
  const ms = raw ? Date.parse(raw) : NaN
  return Number.isNaN(ms) ? 0 : Math.floor(ms / 1000)
}

const emailRows = computed<HubRow[]>(() =>
  emails.value.map((e) => ({
    kind: 'email',
    filterKey: 'email',
    id: e.id,
    // 用邮件本身的收信时间，不用同步时间：同步时间会把三天前的信顶到最上面。
    // LocalEmail.date 是**毫秒**（emails-store 走 emailDateToMs），与
    // RSS/任务的秒混排会让「全部」永远把邮件排在最前——假的统一时间线。
    ts: toEpochSeconds(e.date),
    title: e.subject?.trim() || preview(e.snippet, 40) || t('nav.email'),
    // 「来自 X」而不是裸的发件人：裸名字在通知流里会和「来源」标签视觉打架
    // （上方已经有"邮件"二字），加前缀能让这一行读起来是完整的一句话。
    subtitle: (e.fromName || e.fromAddress)
      ? t('messagesHub.meta.from', { name: e.fromName || e.fromAddress })
      : '',
    preview: preview(e.aiSummary || e.snippet),
    action: e.suggestedAction || '',
    unread: !e.isRead,
    urgent: false,
    important: e.importance === 'high',
    to: `/email/${encodeURIComponent(e.id)}`,
    onOpen: () => (e.isRead ? Promise.resolve() : markEmailRead(e.id, true).catch((err) => {
      // 已读标记没能写回本地库 ⇒ 这封邮件下次仍显示未读。
      // 行内已乐观置过状态 ⇒ 界面上看不出差别 ⇒ 留痕。
      console.warn('[messages] 邮件已读标记未能写回本地库：', err)
    })),
  })),
)

const rssRows = computed<HubRow[]>(() =>
  rssItems.value.map((it) => ({
    kind: 'rss',
    filterKey: 'rss',
    id: it.id,
    ts: rssTime(it),
    title: it.title?.trim() || preview(it.summary, 40) || t('nav.rss'),
    subtitle: it.author || '',
    preview: preview(it.summary),
    action: '',
    unread: it.status === 'unread',
    urgent: false,
    // relevance 是后端算的相关度，≥0.8 才标「重要」——阈值写死在这里而不是
    // 塞进 f(i)，因为它是**产品决定**（多高才算值得打断用户）。
    important: it.relevance >= 0.8,
    to: `/rss/items/${encodeURIComponent(it.id)}`,
    onOpen: () => (it.status === 'unread' ? markRssRead(it).catch((e) => {
      // 服务端已读回写失败 ⇒ 下次拉列表这一条又变回未读。
      // 没有别处会提示 ⇒ 留痕。
      console.warn('[messages] RSS 已读回写失败：', e)
    }) : Promise.resolve()),
  })),
)

function currentHubSession(){
  if(loadedSession===null)throw new DOMException('Former messages view','AbortError')
  const session=loadedSession;assertAuthSession(auth,session);return ()=>assertAuthSession(auth,session)
}
async function markRssRead(item:RSSItem){
  const assertCurrent=currentHubSession(),updated=await rssApi.markRead(item,{assertCurrent})
  assertCurrent();if(rssItems.value.includes(item))item.status=updated.status
}

const taskRows = computed<HubRow[]>(() =>
  taskItems.value.map((n) => ({
    kind: 'task',
    filterKey: 'task',
    id: n.id,
    ts: n.created_at,
    title: n.title?.trim() || t('messagesHub.filter.task'),
    subtitle: notificationSourceLabel(n.source, n.kind, t),
    preview: preview(n.body),
    action: '',
    unread: !n.read_at,
    urgent: n.priority === 'urgent' || n.priority === 'high',
    important: n.priority === 'urgent' || n.priority === 'high',
    to: taskTarget(n.source),
    onOpen: async () => {
      if (n.read_at) return
      // 先本地置已读：否则等服务端往返的这几百毫秒里，这一行仍显示未读，
      // 用户会以为点了没反应。
      n.read_at = Math.floor(Date.now() / 1000)
      await notifications.markRead(n.id).catch((e) => {
        // 服务端已读回写失败 ⇒ 下一次拉收件箱这一条又变回未读。
        // 本地已乐观置位 ⇒ 界面上看不出差别 ⇒ 留痕。
        console.warn('[messages] 通知已读回写失败：', e)
      })
    },
  })),
)

/** 与 NotificationsView 原有映射保持一致：source → 落地页。 */
function taskTarget(s: string): string {
  if (s === 'scheduledtask') return '/settings/scheduled-tasks'
  if (s === 'email') return '/email'
  if (s === 'flashcards') return '/flashcards'
  return '/notifications'
}

const allRows = computed<HubRow[]>(() =>
  [...emailRows.value, ...rssRows.value, ...taskRows.value].sort((a, b) => b.ts - a.ts),
)

const rows = computed<HubRow[]>(() => filterMessages(allRows.value, category.value, query.value))

/**
 * 「全部」chip 上的未读数必须是**全局**的，不是当前筛选的。
 *
 * 早先它直接用了 unreadTotal（= 当前筛选后的 rows），于是切到「订阅」时
 * 「全部」只显示订阅的未读数；订阅已读完时角标整个消失，哪怕邮箱里还压着
 * 20 封——「全部」这个 chip 的语义就是「你一共有多少事没处理」，
 * 跟着筛选走等于让这个语义随用户点哪儿而变。
 */
const globalUnread = computed(() => allRows.value.filter((r) => r.unread).length)
/** 当前筛选下的未读数：只用来决定「全部已读」该不该可点。 */
const visibleUnread = computed(() => rows.value.filter((r) => r.unread).length)

const sourceOptions = computed(() => [
  { value: 'all', label: t('messagesHub.filter.all'), count: globalUnread.value },
  {
    value: 'email',
    label: t('messagesHub.filter.email'),
    count: emailRows.value.filter((r) => r.unread).length,
    emphasis: true,
  },
  { value: 'rss', label: t('messagesHub.filter.rss'), count: rssRows.value.filter((r) => r.unread).length },
  { value: 'task', label: t('messagesHub.filter.task'), count: taskRows.value.filter((r) => r.unread).length },
])

function sourceIcon(kind: RowKind): IconName {
  switch (kind) {
    case 'email':
      return ICON.msgSourceEmail
    case 'rss':
      return ICON.msgSourceRss
    case 'task':
      return ICON.msgSourceTask
  }
}

const categoryCounts = computed(() => countMessageCategories(allRows.value))
const categoryOptions = computed(() => [
  { value: 'all' as MessageCategory, label: t('messagesHub.filter.all'), count: categoryCounts.value.all },
  { value: 'unread' as MessageCategory, label: t('messagesHub.category.unread'), count: categoryCounts.value.unread },
  { value: 'important' as MessageCategory, label: t('messagesHub.category.important'), count: categoryCounts.value.important },
  { value: 'email' as MessageCategory, label: t('messagesHub.filter.email'), count: categoryCounts.value.email },
  { value: 'rss' as MessageCategory, label: t('messagesHub.filter.rss'), count: categoryCounts.value.rss },
  { value: 'task' as MessageCategory, label: t('messagesHub.filter.task'), count: categoryCounts.value.task },
])
const activeCategory = computed<MessageCategory>(() => category.value)
const activeCategoryLabel = computed(
  () => categoryOptions.value.find((o) => o.value === category.value)?.label ?? '',
)

function go(to: string) {
  filterOpen.value = false
  router.push(to)
}

function open(row: HubRow) {
  try{currentHubSession()()}catch{return}
  // 顺序很重要：先置已读再跳。倒过来的话用户返回列表时这一行还是「未读」，
  // 会以为刚才那次点击没生效。
  row.onOpen?.()
  if (row.to) go(row.to)
}

/**
 * 「全部已读」只作用于**当前可见的行**（当前 chips 筛选下的那批）。
 *
 * 刻意不做"三个来源无条件全清"：用户在「订阅」筛选下点一下就顺手清掉邮件，
 * 是一次不可逆且大概率非预期的动作。筛选即作用域，是这类批量操作的通用约定。
 *
 * 早先这里 `await nextTick()` 就去重拉——nextTick 只等 DOM flush，**不等网络**，
 * 而 onOpen 里是 fire-and-forget 的上报，于是重拉很可能早于服务端落库，
 * 行会「复活」成未读，用户以为按钮没生效。现在收集 promise 真的等它们落地，
 * 且**不再走 load()**（那会把整页换成骨架屏，每点一次白闪一次）。
 */
async function markAllRead() {
  if (!visibleUnread.value) return
  let assertCurrent:()=>void
  try{assertCurrent=currentHubSession()}catch{return}
  const jobs: Promise<unknown>[] = []
  const rssIDs=new Set(rows.value.filter(row=>row.kind==='rss'&&row.unread).map(row=>row.id)),rss=rssItems.value.filter(item=>rssIDs.has(item.id))
  if(rss.length)jobs.push(rssApi.bulkRead(rss,{assertCurrent}).then(()=>{assertCurrent();for(const item of rss)if(rssItems.value.includes(item))item.status='read'}))
  for (const row of rows.value) {
    if (!row.unread||row.kind==='rss') continue
    const done = row.onOpen?.()
    if (done) jobs.push(done)
  }
  await Promise.allSettled(jobs)
}

/** 面板内的「全部已读」：等动作落地后关面板，回到时间线看结果。 */
async function handleMarkAllRead() {
  if (!visibleUnread.value) return
  await markAllRead()
  filterOpen.value = false
}

async function refreshRssStatuses(){
  const read=++rssStatusRead
  if(loading.value||loadedSession===null){rssRefreshQueued=true;return}
  const stamp=generation,items=rssItems.value
  try{const assertCurrent=currentHubSession(),updated=await overlayRssItemStates(items);assertCurrent();if(stamp===generation&&read===rssStatusRead&&rssItems.value===items)rssItems.value=updated}
  catch(error){if(!(error instanceof Error&&error.name==='AbortError'))console.warn('[messages] RSS status refresh failed:',error)}
}
onMounted(()=>{void load();window.addEventListener('openpocket:portal-rss-applied',refreshRssStatuses)})
watch(()=>[auth.activationVersion,auth.userId,auth.workspaceId,auth.activationStatus],()=>{generation++;readVersion++;rssRefreshQueued=false;loadedSession=null;emails.value=[];rssItems.value=[];taskItems.value=[];failedSources.value=[];loading.value=false;if(auth.activationStatus==='ready')void load()},{flush:'sync'})
onBeforeUnmount(()=>{generation++;loadedSession=null;window.removeEventListener('openpocket:portal-rss-applied',refreshRssStatuses)})

/**
 * 三个来源并发拉、互不阻塞。**任何一个失败都不会让另外两个消失**——
 * 这是本页与 NotesHubView 最关键的差别（那边三个源同库，必须一起降级）。
 *
 * 全局通知 store 的增量缓存可能混有其他 owner，不能用它的最大时间作为
 * 当前 owner 的起点；无当前 owner 缓存时直接读取 since=0 的可信范围响应。
 */
async function load() {
  if(auth.activationStatus!=='ready'){loading.value=false;return}
  const stamp=generation,read=++readVersion,session=captureAuthSession(auth)
  loading.value = true
  const owned=(items:Notification[])=>items.filter(item=>item.user_id===auth.userId&&item.workspace_id===auth.workspaceId)
  const cached=owned(notifications.inbox)
  const [mail, feeds, tasks] = await Promise.allSettled([
    listEmails({ limit: PAGE, folder: '__all__' }),
    rssApi.listItems({ status: 'unread', limit: PAGE },{assertCurrent:()=>assertAuthSession(auth,session)}),
    cached.length?Promise.resolve(cached):notificationsApi.list({limit:200,since:0}).then(response=>response.notifications??[]),
  ])

  try{assertAuthSession(auth,session)}catch{return}
  if(stamp!==generation||read!==readVersion)return
  loadedSession=session

  const failed: string[] = []
  if (mail.status === 'fulfilled') emails.value = mail.value
  else failed.push(t('messagesHub.filter.email'))
  if (feeds.status === 'fulfilled') rssItems.value = feeds.value
  else failed.push(t('messagesHub.filter.rss'))
  taskItems.value = tasks.status==='fulfilled'?owned(tasks.value):cached
  if (tasks.status === 'rejected') failed.push(t('messagesHub.filter.task'))

  failedSources.value = failed
  loading.value = false
  if(rssRefreshQueued){rssRefreshQueued=false;void refreshRssStatuses()}
}
</script>

<style scoped>
.msg-hub {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  gap: var(--space-3);
  padding: 0 var(--space-3) var(--space-6);
}

.hdr-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border: none;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}

.hdr-action:disabled {
  opacity: 0.4;
  cursor: default;
}

.hdr-action .material-symbols-outlined {
  font-size: 20px;
}

.state {
  padding-top: var(--space-2);
}

/* 仅读屏可见。仓库里另有一份同名规则，但它在别的组件的 <style scoped> 里，
   scoped 不跨组件生效，这里必须自己声明。 */
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

/* per-source 降级条：不是阻塞态，所以不用整页接管；
   用 warning 底色 + 图标点明「哪一路没加载上」，旁边给一个重试。 */
.src-error {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--danger-bg);
  color: var(--danger);
  font-size: var(--text-sm);
  line-height: 1.4;
  /* 错误文案里是来源名拼接，长度不可控，必须能断行 */
  overflow-wrap: anywhere;
}

.src-error .material-symbols-outlined {
  font-size: 17px;
  flex-shrink: 0;
}

.src-error > span:nth-child(2) {
  flex: 1;
  min-width: 0;
}

.src-retry {
  flex-shrink: 0;
  padding: 2px var(--space-2);
  border: 1px solid currentColor;
  border-radius: var(--radius-full);
  background: transparent;
  color: inherit;
  font-size: var(--text-2xs);
  cursor: pointer;
}

.row-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--spacing-list-gap);
}

.row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  width: 100%;
  padding: var(--spacing-card-padding);
  background: var(--bg-card);
  border: 1px solid var(--border);
  /* 未读用左边框表达，和邮件/通知两个老列表的既有语言一致 */
  border-left: 3px solid transparent;
  border-radius: var(--radius-md);
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-fast) var(--ease-out);
}

.row.unread {
  border-left-color: var(--brand-primary);
  background: var(--bg-elevated);
}

.row.urgent {
  border-left-color: var(--danger);
}

.row:active {
  background: var(--bg-hover, var(--bg-subtle));
}

.row-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  flex-shrink: 0;
  border-radius: var(--radius-full);
  background: var(--bg-subtle);
  color: var(--text-secondary);
}

.row-icon .material-symbols-outlined {
  font-size: 17px;
}

.row-icon.email {
  background: var(--brand-bg);
  color: var(--brand-primary);
}

.row-icon.task {
  background: var(--danger-bg);
  color: var(--danger);
}

.row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.row-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--text-2xs);
  color: var(--text-muted);
}

.row-source {
  color: var(--text-secondary);
  font-weight: var(--font-weight-medium, 500);
}

.row-flag {
  padding: 0 5px;
  border-radius: var(--radius-sm);
  background: var(--danger-bg);
  color: var(--danger);
  line-height: 15px;
}

.row-time {
  margin-left: auto;
  flex-shrink: 0;
}

.row-title {
  font-size: var(--text-base);
  font-weight: var(--font-weight-medium, 500);
  overflow-wrap: anywhere;
}

.row.unread .row-title {
  font-weight: var(--font-weight-semibold, 600);
}

.row-subtitle {
  font-size: var(--text-sm);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-preview {
  font-size: var(--text-smd);
  color: var(--text-secondary);
  line-height: 1.4;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.row-action {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  align-self: flex-start;
  margin-top: 2px;
  padding: 2px var(--space-2);
  border-radius: var(--radius-sm);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-2xs);
  overflow-wrap: anywhere;
}

.row-action .material-symbols-outlined {
  font-size: var(--text-smd);
  flex-shrink: 0;
}

.see-all {
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  margin-top: var(--space-2);
  background: var(--bg-card);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  overflow: hidden;
}

.see-all-btn {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-height: 46px;
  padding: var(--space-3);
  border: none;
  border-bottom: 1px solid var(--border);
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  font-size: var(--text-base);
  cursor: pointer;
}

.see-all-btn:last-child {
  border-bottom: none;
}

.see-all-btn:active {
  background: var(--bg-hover, var(--bg-subtle));
}

.see-all-btn > .material-symbols-outlined:first-child {
  font-size: 19px;
  color: var(--text-secondary);
}

.see-all-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.see-all-chevron {
  font-size: var(--text-xl);
  color: var(--text-tertiary, var(--text-muted));
  flex-shrink: 0;
}

/* 第一波极简：hero 概览（2026-12-23） */
.hub-hero {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: var(--space-4) var(--space-1) var(--space-1);
}

.hub-hero-eyebrow {
  margin: 0;
  font-size: var(--text-sm);
  color: var(--text-muted);
}

.hub-hero-title {
  margin: 0;
  font-size: var(--text-2xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  line-height: 1.25;
}

.hub-hero-summary {
  margin: 0;
  font-size: var(--text-smd);
  color: var(--text-secondary);
}

/* 消息分类 + 快速检索（2026-12-23） */
.msg-controls {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  flex-shrink: 0;
}

.msg-search {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: 44px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
}

.msg-search:focus-within {
  border-color: var(--brand-primary);
}

.msg-search-icon {
  font-size: var(--text-xl);
  color: var(--text-muted);
  flex-shrink: 0;
}

.msg-search-input {
  flex: 1;
  min-width: 0;
  padding: 10px 0;
  border: none;
  outline: none;
  background: transparent;
  color: var(--text-primary);
  font-size: var(--text-base);
}

.msg-search-input::-webkit-search-cancel-button {
  display: none;
}

.msg-search-input::placeholder {
  color: var(--text-muted);
}

.msg-search-clear {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  flex-shrink: 0;
  border: none;
  border-radius: var(--radius-full);
  background: var(--bg-subtle);
  color: var(--text-secondary);
  cursor: pointer;
}

.msg-search-clear .material-symbols-outlined {
  font-size: var(--text-lg);
}

/* 六个分类一律换行排布、不横向滚动：真机实测横滚会把「订阅/任务」挤出首屏（别人看不见就不算入口）。 */
.msg-cats {
  display: flex;
  flex-wrap: wrap;
  gap: 6px var(--space-2);
}

.msg-cat {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
  min-height: 34px;
  padding: 0 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
  white-space: nowrap;
}

.msg-cat.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: var(--font-weight-semibold, 600);
}

.msg-cat-count {
  min-width: 18px;
  padding: 0 5px;
  border-radius: var(--radius-full);
  background: var(--bg-subtle);
  color: var(--text-muted);
  font-size: var(--text-2xs);
  line-height: 18px;
  text-align: center;
}

.msg-cat.active .msg-cat-count {
  background: var(--brand-primary);
  color: #fff;
}

.search-summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin: 0;
  padding: 0 2px;
  font-size: var(--text-sm);
  color: var(--text-secondary);
}

.link-btn {
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--text-sm);
  font-weight: var(--font-weight-semibold, 600);
  cursor: pointer;
  padding: 4px 2px;
}

.filter-active {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: 44px;
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-smd);
  text-align: left;
  cursor: pointer;
}

.filter-active .material-symbols-outlined {
  font-size: var(--text-xl);
  color: var(--brand-primary);
  flex-shrink: 0;
}

.filter-active-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.filter-active-chevron {
  color: var(--text-muted);
}

.sheet-group {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.sheet-group + .sheet-group {
  margin-top: var(--space-5);
}

.sheet-label {
  margin: 0;
  font-size: var(--text-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

.sheet-group :deep(.src-bar) {
  margin: 0;
  padding: 0;
}

.see-all-btn:disabled {
  opacity: 0.4;
  cursor: default;
}
</style>
