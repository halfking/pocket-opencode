<!--
  AppLayout — shared shell that replaces the per-view duplicated top bar
  and bottom nav. Wraps <router-view/> with TopBar + BottomNav. Individual
  feature views set their title via the route meta or the setHeader event.

  This is the single source of truth for navigation; new modules only add
  an entry to BottomNav.vue and a route, not a copy of the markup.

  Accessibility:
  - Skip link is the first focusable element so keyboard users can jump
    directly to <main> instead of tabbing through the top bar every page.
  - <header role="banner"> marks the app-level top bar.
  - <main id="main" role="main"> is the single primary landmark per page.
  - <nav> in BottomNav carries aria-label="主导航".
-->
<template>
  <div
    class="app-layout"
    :class="{ 'chrome-snapping': chromeSnapping, 'chrome-hidden': chromeSettledHidden }"
    :style="chromeVars"
  >
    <a href="#main" class="skip-link" @click.prevent="focusMain">{{ t('layout.skipToMain') }}</a>

    <header v-if="showTopBar" class="top-bar" role="banner">
      <button
        v-if="showMenuButton && !canGoBack"
        class="menu-btn"
        type="button"
        :aria-label="t('layout.openMenu')"
        aria-haspopup="dialog"
        :aria-expanded="menuOpen"
        @click="menuOpen = true"
      >
        <span class="material-symbols-outlined" aria-hidden="true">menu</span>
      </button>
      <button
        v-if="canGoBack"
        class="back-btn"
        type="button"
        :aria-label="backAffordance.label"
        :title="backAffordance.label"
        @click="goBack"
      >
        <span class="material-symbols-outlined" aria-hidden="true">arrow_back</span>
      </button>
      <h1 class="title">{{ title }}</h1>
      <!--
        2026-10-03 全局 IA 重组：原来的常驻铃铛（跳 /notifications）已移除。

        为什么删而不是改指向：重组后「消息」tab 承载的是**同一批未读的超集**
        （重要邮件 + 订阅新闻 + 任务消息），并自带未读角标。留着铃铛会出现
        两个都带未读计数的入口指向两份不同的页面——用户点铃铛只看到任务消息，
        点 tab 才看到全部，同一条数据两套「未读」账互相不同步。
        「未读」在一个 App 里只能有一个真相，位置就是一级 tab。

        /notifications 路由本身**保留**：它是系统推送（APNs/FCM）的 deepLink 落点
        （services/notificationDispatchPolicy.ts 硬编码了这个路径），
        外部点击通知必须还能直达，只是不再有常驻入口。
      -->
      <!-- 页面经 HeaderActionsPortal 注入的标题栏右侧操作区（编辑/保存/筛选等）。
           与 ScrollChromePortal 同构，消灭 AgentDetail/Edit、CostQuota、MeetingRecord
           里的双层标题栏。 -->
      <div id="app-header-actions" class="header-actions"></div>
      <slot name="actions" />
    </header>

    <!-- 全局状态条：连接 / 同步 / 离线队列（08 §2.2，不用只显示 Toast）。 -->
    <GlobalStatusBar v-if="showTopBar" />

    <!-- ScrollChromePortal 的 Teleport 目标（页级搜索工具栏等 chrome 注入点）。
         8ddbc43 引入后某次 AppLayout 重构将其丢失，sessions/email/instances/
         meetings/vault 五个视图的工具栏随之静默不渲染——P1.5+ 轮修复恢复。 -->
    <div v-if="showTopBar" id="app-chrome-sub" class="chrome-sub"></div>

    <main
      id="main"
      ref="mainEl"
      class="content"
      role="main"
      :class="[
        `scroll-${scrollMode}`,
        { 'has-bottom-nav': showBottomNav, fullscreen: isFullscreen },
      ]"
      :aria-label="title"
      tabindex="-1"
      @click="onContentTap"
      @focusin="onContentFocusIn"
      @focusout="onContentFocusOut"
    >
      <slot />
    </main>

    <!-- 统一菜单抽屉：所有页面左 ≡ 都打开这个（业界惯例：账户 + 设置入口集中）。
         meta.menu=false 的页面（设置详情、登录等）隐藏触发按钮。 -->
    <SettingsMenuDrawer v-if="showMenuButton" v-model="menuOpen" />

    <BottomNav v-if="showBottomNav" />

    <!-- 全局录音指示条:录音跨页存续后,切离宿主页时的状态可见性与停止入口。 -->
    <RecordingPill />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch, watchEffect, nextTick, onMounted, onUnmounted, provide } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { App as CapApp } from '@capacitor/app'
import { Capacitor } from '@capacitor/core'
import BottomNav from '../components/BottomNav.vue'
import GlobalStatusBar from '../components/GlobalStatusBar.vue'
import RecordingPill from '../components/RecordingPill.vue'
import SettingsMenuDrawer from '../components/base/SettingsMenuDrawer.vue'
import { useBreakpoint } from '../composables/useBreakpoint'
import { useDevicePosture } from '../composables/useDevicePosture'
import { createScrollHideChrome, bindScrollHideChrome } from '../composables/useScrollHideChrome'
import { SCROLL_CHROME_KEY, isChromeToggleTap } from '../composables/scroll-chrome'
import { headerTitleOverride } from '../composables/useAppHeaderTitle'
import { getShellRuntime, dispatchBack, SHELL_RUNTIME_KEY } from '../lib/shell'
import { useAuthStore } from '../stores/auth'

const { t } = useI18n()

const route = useRoute()
const router = useRouter()
const { isFoldableExpanded } = useBreakpoint()
const { hingeRect, hingeOrientation } = useDevicePosture()

/**
 * Hyper 运行时单例（2026-10-04）。
 *
 * 它把导航上下文、标题真源、返回裁决绑成一个整体，供顶栏返回钮与
 * Android 系统返回共用。scope 在登出/换账号时由 auth store 调
 * `setScope()` 更新——在那之前是空 scope，条目不带任何账号归属，
 * 因此不会被误当作「上一个账号的历史」恢复。
 */
const shellRuntime = getShellRuntime(router as never)

/**
 * 账号域 → 导航上下文 scope（2026-10-04）。
 *
 * 登出与换账号必须让 Hyper 上下文整体作废：导航条目与页面标题里含姓名、
 * 收件人、筛选条件，留在内存里等下一个人登录就是跨账号泄漏。
 * 登出时 `userId`/`workspaceId` 被清空，scope 变回空串，`setScope` 同样会触发
 * 清理（见 runtime.ts 里那条注释——早期实现在这里有缺陷）。
 */
const authStore = useAuthStore()
watch(
  () => [authStore.userId, authStore.workspaceId] as const,
  ([userId, workspaceId]) => {
    shellRuntime.setScope({ serverId: workspaceId || '', accountId: userId || '' })
  },
  { immediate: true },
)

const mainEl = ref<HTMLElement | null>(null)
const menuOpen = ref(false)

/* 测试钩子（仅 dev）：允许通过 JS 触发菜单打开或 URL 参数 `?openMenu=1` 自动打开。
   用途：模拟器无 UI 自动化时，可用 simctl openurl 打开菜单抽屉验证视觉。 */
if (import.meta.env.DEV && typeof window !== 'undefined') {
  ;(window as unknown as { __openMenu?: () => void }).__openMenu = () => {
    menuOpen.value = true
  }
}

/** URL `#/ai?openMenu=1` 自动打开（仅 dev，便于无 UI 自动化后端时验证）。
    清参必须走 history.replaceState：走 router.replace 会触发下面的
    fullPath watch 把刚打开的抽屉立即关掉。 */
if (import.meta.env.DEV && route.query.openMenu) {
  nextTick(() => {
    const [hashPath, hashQuery = ''] = window.location.hash.slice(1).split('?')
    const params = new URLSearchParams(hashQuery)
    params.delete('openMenu')
    const clean = params.toString()
    window.history.replaceState(null, '', `#${hashPath}${clean ? `?${clean}` : ''}`)
    menuOpen.value = true
  })
}

/**
 * 顶栏标题（2026-10-04 起经 TitleResolver）。
 *
 * 改造前这里是 `headerTitleOverride.value || route.meta.title || 'Redclaw'` ——
 * 顶栏读路由 meta，页面读自己的 DOM，是两条独立路径。后果是异步实体名
 * （例如邮件详情里到达的联系人名）到达时两边会短暂不一致，旧页面的晚到响应
 * 还能覆盖新页面标题。
 *
 * 现在顶栏与页面共用同一个解析结果：`override > 已登记标题 > meta 回落`。
 * `headerTitleOverride` 仍保留最高优先级，因为它是页面**显式**的临时覆盖
 * （例如列表录音时长），语义上强于自动解析。
 */
const title = computed(() => {
  // ⚠️ 必须显式读 version：store 的其余状态是普通模块变量，没有响应式依赖。
  // 不读它，这个 computed 只会算一次，路由变了标题也不动（判据见
  // navigationContext.test.mjs 的 version 用例）。
  void shellRuntime.store.version
  return (
    headerTitleOverride.value ||
    shellRuntime.titles.resolve(shellRuntime.store.snapshot(), shellRuntime.store).title ||
    'AI Work Mess'
  )
})

/* Android 系统返回：抽屉开着时先关抽屉，而不是把返回事件交给 WebView
   （默认行为会导航后退甚至退出应用，抽屉仍留在屏幕上）。仅原生壳生效。 */
if (Capacitor.isNativePlatform()) {
  const backSub = CapApp.addListener('backButton', () => {
    if (menuOpen.value) {
      menuOpen.value = false
      return
    }
    // BUG-B 修复（2026-09-22）: /login?unlock=1 状态下硬件 back 原本会
    // 跳过主密码验证直接回到受保护路由（/ai、/ai-chat 等）。
    // 解锁未完成时吞掉 back,要求用户必须输入主密码或点"退出重新登录"。
    if (route.query.unlock === '1') {
      // 没有任何回调,等价于吞掉事件——若栈空,也不退出 App,
      // 因为锁定态退出 app 比绕过验证更严重。
      return
    }
    // 2026-10-04：抽屉与解锁态这两个前置守卫保持原样（它们优先级高于任何
    // 导航仲裁）。之后的决策交给 BackDispatcher 统一裁决，避免这里与左上角
    // 返回钮各判各的、出现「关了两层」或「关了弹窗又跳路由」。
    void submitSystemBack()
  })
  onUnmounted(() => {
    void backSub.then(h => h.remove()).catch((e) => {
      // 移除监听失败 ⇒ 订阅残留：下次进页面会再挂一个，硬件返回键会触发两次。
      // 不影响本次交互，但「返回一次却跳了两层」只能靠这条线索定位。
      console.warn('[app-layout] 返回键监听移除失败：', e)
    })
  })
}

/**
 * 系统返回的统一出口（2026-10-04）。
 *
 * 交给 BackDispatcher 裁决，让它与左上角返回钮共用同一套优先级
 * （先关最上层覆盖层 → 脏表单拒绝则消费 → 页面回退 → 安全 fallback →
 * 交还系统）。它**永不返回 undefined**，因此这里能可靠区分
 * 「已处理」与「没处理」，后者才需要我们兜底退出应用。
 */
async function submitSystemBack() {
  const outcome = await dispatchBack(shellRuntime)
  if (outcome.kind === 'handed-to-system' || outcome.kind === 'noop') {
    // 没有可回退的页面：接管了 backButton 就必须兜底 Capacitor 被覆盖的
    // 默认退出行为，否则用户在根页面无法退出 App。
    if (window.history.state?.back == null) {
      void CapApp.exitApp()
    } else {
      window.history.back()
    }
  }
  // blocked / overlay-closed / overlay-rejected / page-popped 都已就地处理。
  // overlay-rejected 尤其**不能**再退，否则就是「返回穿透到背景路由」。
}

/**
 * Esc 与内容区左滑手势（2026-10-04）——补齐返回的第 3、4 个来源。
 *
 * 之前只有返回钮与 Android 硬件返回，两者各判各的。现在四个来源都只发意图，
 * 由 BackDispatcher 裁决一次。
 *
 * 手势判据沿用 UI规范 07 §7 的初始值：12px 死区 + `|dx| > 1.3|dy|` 方向锁，
 * 命中后**消费该次手势**（不触发 click），且必须在**同一根手指**上完成——
 * 出现第二指或 touchcancel 就放弃，避免和页面内横滑（表格/轮播）打架。
 *
 * ⚠️ 这条只处理**应用内容区**的快捷返回，不碰系统边缘返回手势：
 * 浏览器 Safari 不能保证用 JS 阻止系统边缘手势，也不该假装能。
 */
const SWIPE_DEAD_ZONE_PX = 12
const SWIPE_ANGLE_RATIO = 1.3

let swipeStartX = 0
let swipeStartY = 0
let swipeTracking = false

function onTouchStart(e: TouchEvent) {
  if (e.touches.length !== 1) {
    swipeTracking = false
    return
  }
  // 输入控件内的触摸不参与（否则会抢走文本选择）
  const t = e.target as HTMLElement | null
  if (t?.closest?.('input, textarea, select, [contenteditable], [data-hyper-gesture="ignore"]')) {
    swipeTracking = false
    return
  }
  swipeStartX = e.touches[0].clientX
  swipeStartY = e.touches[0].clientY
  swipeTracking = true
}

function onTouchEnd(e: TouchEvent) {
  if (!swipeTracking) return
  swipeTracking = false
  const t = e.changedTouches?.[0]
  if (!t) return
  const dx = t.clientX - swipeStartX
  const dy = t.clientY - swipeStartY
  // 死区 + 方向锁：只有明确横向才归本手势
  if (Math.abs(dx) < SWIPE_DEAD_ZONE_PX) return
  if (Math.abs(dx) <= Math.abs(dy) * SWIPE_ANGLE_RATIO) return
  // 只识别**左滑返回**（本项目需求，与 iOS 常见的右滑返回不同）
  if (dx > 0) return
  void dispatchBack(shellRuntime)
}

function onKeydown(e: KeyboardEvent) {
  // Esc 只关可关闭的上层，不默认退出整个 App（UI规范 06 §5）
  if (e.key !== 'Escape' && e.key !== 'Esc') return
  void dispatchBack(shellRuntime)
}

onMounted(() => {
  document.addEventListener('keydown', onKeydown)
  mainEl.value?.addEventListener('touchstart', onTouchStart, { passive: true })
  mainEl.value?.addEventListener('touchend', onTouchEnd, { passive: true })
})

onUnmounted(() => {
  document.removeEventListener('keydown', onKeydown)
  mainEl.value?.removeEventListener('touchstart', onTouchStart)
  mainEl.value?.removeEventListener('touchend', onTouchEnd)
})
// hideAppHeader：视图自带全屏头部（会话工作台等）时隐藏壳层顶栏与全局状态条，
// 避免与视图头部双层堆叠（P1.5 界面减负；meta 契约此前只被 ScrollChromePortal 消费）。
const showTopBar = computed(
  () => route.meta.showTopBar !== false && route.meta.hideAppHeader !== true,
)
const showBottomNav = computed(() => {
  if (route.meta.bottomNav === false) return false
  // 平板会话工作台选中 detail 后进入详情态，按 08 §2.2 隐藏底部导航。
  if (
    isFoldableExpanded.value &&
    route.name === 'sessions' &&
    typeof route.query.selected === 'string' &&
    route.query.selected !== ''
  ) {
    return false
  }
  return true
})
/**
 * 返回钮的语义由仲裁器决定（UI规范 06 §5）：页面「返回」/ 弹窗「关闭」/
 * 专注「退出专注」。UI 只渲染，不自己判断。
 *
 * ⚠️ 可见性**仍**由 `meta.canGoBack` 决定，未改成「按上下文是否有前驱」。
 * 原因：现有 40+ 条路由逐个声明 canGoBack，改判据会让一部分历史深链入口
 * 突然不显示返回钮 —— 那是行为回归，不是改进。接前驱判据需要逐路由核对，
 * 列入 UI规范 09 的 H1 剩余项。
 */
const backAffordance = computed(() => {
  void shellRuntime.store.version
  return shellRuntime.back.affordance(shellRuntime.store.snapshot())
})

const canGoBack = computed(() => Boolean(route.meta.canGoBack))

type ScrollMode = 'shell' | 'self' | 'split'
const scrollMode = computed<ScrollMode>(() => {
  const mode = route.meta.scrollMode as ScrollMode | undefined
  if (mode === 'self') return 'self'
  if (mode === 'split') return isFoldableExpanded.value ? 'split' : 'shell'
  return 'shell'
})

/* ── 滚动联动底部 chrome（tabbar + 视图输入区）：iOS Safari 工具栏模式 ──
   上滑一定距离 → 输入区与 tabbar 跟手下移并吸附隐藏；下滑/内容区点击/
   聚焦输入框 → 从底部唤出。引擎由壳层持有并 provide：
   - BottomNav 上报自身高度（bottomNavHeight）；
   - 视图上报自有输入区高度（bottomInsetHeight：/ai-chat composer、
     /ai voice-bar）；
   - 滚动容器上报增量：shell 页面绑定下方 <main>；自管滚动页面由
     PullToRefresh（内置）/ AIChatView .msg-area 上报。
   隐藏量经 --bottom-chrome-hide 变量下发，上述消费方统一读取位移。 */
const bottomNavHeight = ref(0)
const bottomInsetHeight = ref(0)
const chromeEnabled = computed(() => showBottomNav.value)
const chrome = createScrollHideChrome(() =>
  chromeEnabled.value ? bottomNavHeight.value + bottomInsetHeight.value : 0,
)
const chromeSnapping = chrome.snapping
const chromeSettledHidden = chrome.hidden
const chromeVars = computed(() => ({
  '--bottom-chrome-hide': `${chrome.hiddenOffset.value}px`,
  // 视图输入区（composer/voice-bar）实高：吸附落定后的布局让位量
  '--bottom-chrome-inset': `${bottomInsetHeight.value}px`,
}))

// 把**已经建好的**运行时实例传下去。
// 弹窗不能自己 getShellRuntime(router)：那是进程内单例且必须传 router，
// 自己调会造出第二个没有守卫的实例（返回仲裁形同虚设）。
// ⚠️ 2026-10-06：这层桥此前整个不存在 ⇒ BackDispatcher.registerOverlay
// 全仓零调用，「覆盖层优先」契约从未在产品里生效。
provide(SHELL_RUNTIME_KEY, shellRuntime)

provide(SCROLL_CHROME_KEY, {
  ...chrome,
  chromeTotalHeight: computed(() => bottomNavHeight.value + bottomInsetHeight.value),
  bottomNavHeight,
  bottomInsetHeight,
  enabled: chromeEnabled,
  topHiddenPx: ref(0),
  bottomHiddenPx: chrome.hiddenOffset,
})

/* 导航不渲染的页面（详情/编辑等）冻结隐藏态 */
watch(chromeEnabled, (v) => {
  if (!v) chrome.reset()
})

/* shell 滚动页：把 <main> 的滚动喂给引擎；self/split 页由视图自管上报 */
watchEffect((onCleanup) => {
  if (scrollMode.value !== 'shell' || !chromeEnabled.value) return
  const el = mainEl.value
  if (!el) return
  onCleanup(bindScrollHideChrome(el, chrome))
})

/* 内容区点击唤出：非链接/按钮/输入区的点击（消息气泡、卡片留白）触发 */
function onContentTap(e: MouseEvent) {
  if (!chromeEnabled.value || chrome.hiddenOffset.value <= 0) return
  if (!isChromeToggleTap(e.target as HTMLElement)) return
  chrome.reveal()
}

/* 聚焦输入类控件：唤出并钉住（键盘在场时输入区不能藏；
   也避免浏览器为露出光标产生的程序化滚动误触发隐藏） */
const TEXT_INPUT_SEL = 'input,textarea,select,[contenteditable]'
function onContentFocusIn(e: FocusEvent) {
  const target = e.target as HTMLElement | null
  if (!target?.matches?.(TEXT_INPUT_SEL)) return
  chrome.setPinned(true)
}
function onContentFocusOut() {
  chrome.setPinned(false)
}

/**
 * 顶栏左 ≡ 菜单触发按钮：业界惯例（iOS HIG / Material 3）每个主页面都应有菜单入口，
 * 把"账户 / 设置 / 次要功能"集中到 SettingsMenuDrawer。
 * meta.menu=false 的页面（设置详情、登录、服务器选择）隐藏此按钮，避免冗余。
 * 路由切换时关闭抽屉（防止深链打开后旧抽屉卡住）。
 */
const showMenuButton = computed(() => route.meta.menu !== false)
watch(() => route.fullPath, () => {
  menuOpen.value = false
  chrome.reset()
  bottomInsetHeight.value = 0
  headerTitleOverride.value = null
})

/**
 * 全屏自管页（hideAppHeader：会话工作台等自带完整头部/滚动的视图）：
 * 去掉 .content 常规 padding，让视图头部贴住状态栏下方（body padding 之下），
 * 否则 12px 内边距叠加在视图自己的头部上方浪费空间（P1.5+ 真机排查）。
 */
const isFullscreen = computed(() => route.meta.hideAppHeader === true)

/* 折叠屏铰链中线（CSS 变量）：供 SplitLayout 等分屏视图对齐铰链边缘，
   避免内容跨铰链产生可读性损失。 */
const foldHingePx = computed(() => {
  if (hingeOrientation.value !== 'vertical') return null
  return `${hingeRect.value?.x ?? 0}px`
})
watch(foldHingePx, (v) => {
  if (typeof document === 'undefined') return
  if (v) document.documentElement.style.setProperty('--fold-hinge-x', v)
  else document.documentElement.style.removeProperty('--fold-hinge-x')
}, { immediate: true })

/**
 * 返回策略（2026-10-04 起先经 BackDispatcher，再落到首页兜底）。
 *
 * 为什么不是直接 router.back()：左上角返回钮与 Android 系统返回必须走
 * **同一套**优先级，否则会出现「系统返回先关了弹窗，返回钮又跳了一页」。
 * 所以这里先问仲裁器；只有它明确说「没有可回退的页面」时，才用下面的
 * 首页兜底。
 *
 * 兜底仍按 sessionStorage 标记判断是否"从首页栈出发"（根路由 `/ai` 等）：
 *  1. 从首页 push 来的 → router.back() 回首页，结果可预测；
 *  2. 就在首页根 → router.back() 会落到 entry 空白页，改用 push('/messages')。
 * 这样不依赖 window.history.length，避免 Capacitor WebView 启动期 length
 * 起点异常与深链入口干扰。
 */
async function goBack() {
  const FALLBACK_HOME = '/messages'
  const outcome = await dispatchBack(shellRuntime)
  // page-popped 表示已由仲裁器完成回退；overlay-* / blocked 都已就地处理。
  if (outcome.kind === 'page-popped') return
  if (outcome.kind === 'handed-to-system' || outcome.kind === 'noop') {
    if (typeof sessionStorage === 'undefined') {
      void router.push(FALLBACK_HOME)
      return
    }
    const cameFromHome = sessionStorage.getItem('pocket:navigatedFromHome') === '1'
    if (cameFromHome) {
      sessionStorage.removeItem('pocket:navigatedFromHome')
      router.back()
    } else {
      void router.push(FALLBACK_HOME)
    }
  }
}

// ---- 通知中心入口 ----
// 2026-10-03 全局 IA 重组：顶栏铃铛已移除，未读计数改由 BottomNav 的
// 「消息」tab 角标承载（见 components/BottomNav.vue）。这里不再需要
// notification store —— 铃铛的跳转与徽标逻辑已随按钮一起删除。

function focusMain() {
  // Move focus to <main> so the skip link lands keyboard users at content.
  mainEl.value?.focus()
  mainEl.value?.scrollTo({ top: 0 })
}
</script>

<style scoped>
.app-layout {
  height: 100%;
  min-height: 0;
  width: 100%;
  background: var(--bg-base);
  color: var(--text-primary);
  display: flex;
  flex-direction: column;
  /* Safe area: keep fold/notch screens full-bleed without overlap. */
  padding-left: env(safe-area-inset-left, 0);
  padding-right: env(safe-area-inset-right, 0);
}

/* Skip link — visually hidden until focused via keyboard. */
.skip-link {
  position: absolute;
  left: var(--space-2);
  top: -40px;
  z-index: var(--z-toast);
  padding: var(--space-2) var(--space-3);
  background: var(--brand-primary);
  color: var(--text-inverse);
  border-radius: var(--radius-md);
  font-size: var(--text-sm);
  font-weight: var(--font-weight-semibold);
  text-decoration: none;
  transition: top var(--duration-fast) var(--ease-out);
}

.skip-link:focus,
.skip-link:focus-visible {
  top: var(--space-2);
  outline: 2px solid var(--text-inverse);
  outline-offset: 2px;
}

.top-bar {
  height: var(--topbar-height);
  /* ⚠️ 这一行**不是冗余**，删掉会被静默压扁 3px（2026-10-06 真机实测）。
   * 父容器 .app-layout 是 `display:flex; flex-direction:column`，本元素是它的
   * flex item；`height` 只声明**基准尺寸**，不阻止压缩（CSS Flexbox §9.7：
   * 「flex item 的用尺寸可能偏离其指定尺寸」），而 flex-shrink 默认就是 1。
   * ⇒ 矮视口下 .content 撑不下时，压缩是按基准尺寸**按比例分摊**的，
   *   顶栏也跟着缩：横屏（高 411px）与分屏（高 500px）实测 h=45px，
   *   竖屏（高 914px）h=48px。
   * 真正的让位者只有 .content —— 它显式写了 `flex: 1 1 auto; min-height: 0`，
   * 且 overflow-y: auto，本来就该由它吸收压缩。
   * 判据：scripts/device-matrix.mjs 的 UI-06d（token 值 vs 实测高度）。 */
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2-5);
  padding: 0 var(--space-3);
  /* 安全区唯一来源是 body 的 padding-top（styles.css）；此处再加会双重下移
     （真机实测标题被压低 39px，P1.5+ 排查）。 */
  background: var(--bg-card);
  border-bottom: 1px solid var(--border);
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
}

.back-btn {
  width: 44px;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-primary);
  border-radius: var(--radius-full);
  line-height: 1;
  transition: background var(--duration-fast) var(--ease-out);
}

.back-btn .material-symbols-outlined {
  font-size: var(--text-2xl);
}

.back-btn:active {
  background: var(--bg-subtle);
}

/* 顶栏左 ≡：与 back-btn 同尺寸，业界惯例菜单入口。 */
.menu-btn {
  width: 44px;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-primary);
  background: transparent;
  border: none;
  border-radius: var(--radius-full);
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--duration-fast) var(--ease-out);
}

.menu-btn:active {
  background: var(--bg-subtle);
}

.menu-btn .material-symbols-outlined {
  font-size: var(--text-2xl);
}

.title {
  flex: 1;
  /* 真机（360dp）实测：邮箱页右侧注入 4 个动作（搜索/归类/删除/更多，共 188px），
     `flex: 1` 允许标题一路压缩到 30px，「邮箱」被 ellipsis 截成「邮...」。
     给 2~3 个汉字设下限，短标题不再退化；过长标题仍按 ellipsis 截断。
     2.5em = 40px（--text-lg: 16px），够放 2 个汉字且不挤。
     真机 360dp 实测：标题占 56px 时，AI 对话页的 4 个动作（227px）
     加左侧 chrome 共 413px，超出视口 53px。降到 40px 才能给动作区腾出空间。 */
  min-width: 2.5em;
  font-size: var(--text-lg);
  font-weight: var(--font-weight-semibold);
  margin: 0;
  color: var(--text-primary);
  /* Allow long titles to ellipsize instead of wrapping. */
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 页面注入的右侧操作容器：横向排布，与 back-btn 同侧对齐 */
.header-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  /* 真机（360dp）实测：AI 对话页注入 4 个动作（会话胶囊 83 + 3 个图标按钮各 44 = 227px），
     叠加左侧 menu(44) + 标题(56) + 通知(44) 后总宽 413px，超出视口 53px，
     「对比模式」「对话参数」「新建对话」三个按钮整块落在屏幕外，根本点不到。
     原来的 `flex-shrink: 0` 让容器宁可不缩也不让位，直接把按钮挤出屏幕。
     改为容器可压缩：宽度不够时由下面显式声明 `.shrinkable-action` 的那个动作让位，
     其余动作保持 44px 可点区域，不裁切。 */
  flex-shrink: 1;
  min-width: 0;
  overflow: hidden;
}

/* 显式声明「这个动作可以被压缩」——唯一允许突破 44px 下限的入口。
   下限取 36px：22px 图标 + 左右各 6px 内边距 + 2px 边框，图标刚好完整不被裁切。
   由页面自己选择让位者（通常是带文字、可省略的胶囊），壳层不猜。 */
:deep(.header-actions > .shrinkable-action) {
  min-width: 36px;
  flex-shrink: 1;
}

/* 窄屏收紧动作间距。
   真机 360dp 实测：AI 对话页动作区可用 178px，而内容要 180px
   （胶囊 36 + 3 个图标按钮 44 + 3 个 4px 间距），最右侧胶囊边框被裁掉 2px。
   把间距收到 2px 可腾出 6px，让胶囊保住 36px 的可点区域 —— 
   相比把胶囊下限压到 30px，牺牲的是点按手感而不是外观。 */
@media (max-width: 380px) {
  .header-actions { gap: 2px; }
}

.header-actions:empty {
  display: none;
}

/* 页面经 HeaderActionsPortal 注入的按钮统一外观（scoped 穿透 teleport 内容） */
:deep(.header-actions > *) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 44px;
  height: 44px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-md);
  color: var(--text-primary);
  background: transparent;
  border: none;
  font-size: var(--text-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  transition: background var(--duration-fast) var(--ease-out);
  white-space: nowrap;
}

:deep(.header-actions > *:active) {
  background: var(--bg-subtle);
}

:deep(.header-actions > button:disabled) {
  opacity: 0.5;
}

:deep(.header-actions .material-symbols-outlined) {
  font-size: var(--text-2xl);
  line-height: 1;
}

.content {
  flex: 1 1 auto;
  width: 100%;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  /* 路由转场（App.vue Transition）：离场页 absolute 快照的定位基准 */
  position: relative;
  /* Large screens (foldable expanded / tablet): center and cap width. */
  max-width: var(--content-max, 100%);
  margin: 0 auto;
  padding: var(--space-3);
  /* main is the scroll container for focus management. */
  outline: none;
}

.content.has-bottom-nav {
  padding-bottom: calc(var(--bottom-chrome-height) + var(--space-3));
}

/* 吸附落定为全隐后，导航条占位让给内容（离散切换，配合吸附动画过渡；
   跟手阶段纯 transform 不动布局，避免「位移+槽位收缩」叠加下移过快）。 */
.app-layout.chrome-hidden .content.has-bottom-nav {
  padding-bottom: var(--space-3);
}

/* 吸附阶段动画；prefers-reduced-motion 由 styles.css 全局降级 */
.app-layout.chrome-snapping .content.has-bottom-nav {
  transition: padding-bottom var(--duration-chrome) var(--ease-chrome);
}

.content.scroll-self,
.content.scroll-split,
.content.fullscreen {
  overflow-y: hidden;
}

/* chrome 注入点为空时不占位（无 chrome 的页面零成本）。 */
.chrome-sub:empty {
  display: none;
}

/* 全屏自管页：视图自带头部与滚动，取消常规内容内边距（见 isFullscreen 注释）。 */
.content.fullscreen {
  padding: 0;
  display: flex;
  flex-direction: column;
}

/* Foldable expanded / tablet (≥840px): widen content and switch lists to 2-col. */
@media (min-width: 840px) {
  .app-layout {
    --content-max: 1100px;
  }
  .content {
    padding: var(--space-4) var(--space-5);
  }
  .content :is(.note-list, .meeting-list, .meetings-page .meeting-list, .contact-list, .email-list) {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-3);
  }
}

@media (min-width: 1280px) {
  .app-layout {
    --content-max: 1320px;
  }
  .content :is(.note-list, .meeting-list, .contact-list, .email-list) {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
</style>
