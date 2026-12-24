<!--
  TasksView — 指挥中心（设计方案 v2 §3.3/§4.2，路由 /ai）

  Layout:
  L0. 分诊条（sticky）— 聚合计数：需要你 / 疑似卡死 / 全部正常；点击展开 L1
  L1. 需介入列表   — 审批卡片（内联 批准/拒绝/候选 chips）+ 疑似卡死任务
  A.  运行中       — 任务卡片第二行 = 健康信号 · 当前动作 · 距上次活动（§4.1 五态）
  B.  会话         — 最近会话纵列（长按：停止 / 归档）
  C.  已结束       — collapsed expandable section（completed / failed / cancelled）
  D.  Voice bar    — 默认隐藏；点「提问」才展开，dock tabbar 上沿
-->
<template>
  <!-- flex 根容器：滚动区（PullToRefresh）+ 停靠 footer（快速提问）。
       voice-bar 必须在滚动容器之外——PullToRefresh 的 .refresh-content 带
       inline transform，fixed 后代会以它为包含块而非视口，导致输入区
       浮在内容流末尾而不是 dock 到 tabbar。 -->
  <div class="ai-view">
  <PullToRefresh :on-refresh="handleRefresh" class="ai-hub-scroll">
  <div class="ai-hub">
    <!-- 状态徽章注入到 AppLayout 标题栏右侧（消灭双层标题栏）。
         原来 L0 sticky 分诊条的全部信息收敛到此按钮：🟢 全部正常·N 在跑 /
         🔴 N 项需要你 / 疑似卡死时一并显示。点击切换下方 triage 折叠区。 -->
    <HeaderActionsPortal>
      <button
        type="button"
        :class="{ active: quickPromptOpen }"
        :aria-pressed="quickPromptOpen"
        aria-label="快速提问"
        @click="onToggleQuickPrompt"
      >
        <span class="material-symbols-outlined" aria-hidden="true">forum</span>
        <!-- sr-only 的文字子节点不是冗余，是**唯一**能让读屏和 UI 自动化
             拿到这个名字的东西。aria-label 在这个组合下会被丢掉：
             button 带 aria-pressed ⇒ Chromium 把 role 算成 button，但
             Android 桥接层把它映射成 android.widget.ToggleButton，
             而**该桥接只保留来自内容子节点的文字，丢掉纯 aria-label**。
             2026-10-03 vivo V2436A / Android 16 实测：改之前 uiautomator
             dump 出来是 ToggleButton{text='', contentDescription=''}，
             读屏播报为空、Maestro 永远 assert 不到「快速提问」；
             加了这个非 aria-hidden 的文字节点后，同一棵树里
             ToggleButton{text='快速提问'}，断言立刻成立。
             Chromium 侧两种写法算出的 name 都是「快速提问」，所以别拿
             DevTools 的 a11y 面板当判据——它看不到这一层丢失。 -->
        <span class="sr-only">快速提问</span>
      </button>
      <button
        class="triage-pill"
        :class="triage.hasAttention ? 'attention' : 'allclear'"
        type="button"
        :aria-expanded="showTriage"
        :aria-label="triage.hasAttention ? '需要你介入' : '全部正常'"
        @click="toggleTriage"
      >
        <span class="triage-dot" aria-hidden="true">
          {{ triage.hasAttention ? '🔴' : '🟢' }}
        </span>
        <span class="triage-text">
          <template v-if="triage.hasAttention">
            <strong>{{ triage.needsInput }}</strong>
            <span v-if="triage.stalled > 0" class="triage-sub"> · {{ triage.stalled }} 卡</span>
          </template>
          <template v-else>
            <span class="triage-label">全部正常 · </span>{{ triage.running }}
          </template>
        </span>
      </button>
    </HeaderActionsPortal>

    <!-- L1: Needs-attention list（原 sticky triage 折叠区，改为内联卡片） -->
    <section v-if="showTriage && triage.hasAttention" class="triage-card">
      <div class="triage-card-head">
        <span>需要你介入</span>
        <button class="link-btn" @click="showTriage = false">收起</button>
      </div>
      <div v-if="attentionItems.length === 0" class="triage-empty">
        待办明细拉取中，可下拉刷新
      </div>
      <div v-for="card in attentionItems" :key="card.key" class="attention-card" :class="card.type">
        <!-- 审批 / 提问卡片：内联操作（两步介入） -->
        <template v-if="card.type === 'approval'">
          <div class="attn-head">
            <span class="attn-kind" :class="card.item.kind">{{ card.item.kind === 'permission' ? '等审批' : '提问' }}</span>
            <span class="attn-title">{{ approvalTitle(card.item) }}</span>
            <span class="attn-wait">等了 {{ formatDuration(card.waitMs) }}</span>
          </div>
          <div v-if="card.item.kind === 'permission'" class="attn-actions">
            <button
              class="attn-btn primary"
              :disabled="approvalBusy !== null"
              @click.stop="inlineReply(card.item, 'once')"
            >✓ 批准</button>
            <button
              class="attn-btn ghost-danger"
              :disabled="approvalBusy !== null"
              @click.stop="inlineReply(card.item, 'reject')"
            >✕ 拒绝</button>
            <button class="attn-btn ghost" @click.stop="openApprovalDetail(card.item)">详情</button>
          </div>
          <div v-else class="attn-actions">
            <button
              v-for="opt in questionOptions(card.item)"
              :key="opt"
              class="attn-btn chip"
              :disabled="approvalBusy !== null"
              @click.stop="inlineAnswer(card.item, opt)"
            >{{ opt }}</button>
            <button class="attn-btn ghost" @click.stop="openApprovalDetail(card.item)">详情</button>
          </div>
        </template>
        <!-- 疑似卡死任务卡片 -->
        <template v-else>
          <div class="attn-head" @click="viewTask(card.task.id)">
            <span class="attn-kind stalled">疑似卡死</span>
            <span class="attn-title">{{ card.task.title }}</span>
            <span class="attn-wait">{{ formatDuration(card.waitMs) }}无响应</span>
          </div>
          <div class="attn-actions">
            <button class="attn-btn ghost" @click.stop="viewTask(card.task.id)">查看</button>
            <button class="attn-btn ghost-danger" @click.stop="stopTaskSessions(card.task)">⏹ 停止会话</button>
          </div>
        </template>
      </div>
    </section>

    <!-- ACC 派单待批（2026-10-26）——
         ACC 上没有 command 级 permission 端点（实测 404），agent-companion
         把待批项停在自己的干预队列等人应答。这块就是那个队列在 App 里的面：
         看得到、答得了；答完智能体继续跑。

         ★ 2026-10-26 20:5x 修掉的**结构缺陷**（实测，见 handoff round55）：
           ① 一次危险工具调用会让 opencode **连发 2~3 个审批请求**，而且是
              **同一个 toolCallId**。daemon 帧日志实测：
                id=0「写路径检查」(kind=other) → id=1「执行检查」(kind=execute)
                → id=2「读检查」；
              每个都要单独应答，漏一个就 120s 超时 fail-closed（attempt9 实测：
              答了 2 个、第 3 个没人答 ⇒ 14:01:22 permission denied ⇒ 任务失败）。
              ⇒ 「答一条 ⇒ 列表清空 ⇒ 下一条又来」是**常态**，不是异常。
           ② 这个 <section> 原来挂着 v-if：列表空时**整段被卸载**，下一条待批
              到达时又**重建**。而 Android WebView 的无障碍树（= Maestro 的
              visible 判据、= TalkBack 读屏用户的唯一入口）在「节点被卸载后
              同位置重建」时会**丢一整段子树**。attempt9 现场，同一时刻：
                · 截图：卡片和「允许一次」按钮**明明在屏幕上**；
                · uiautomator 快照：main 的子节点从「下拉同步邮件」直接跳到
                  「ACC 生态」—— 中间整个 section 节点**不见了**。
              ⇒ Maestro 点不到那张卡（visible 断言连 WARNED）⇒ 人被迫再等
                120s ⇒ 任务被判失败。这**不是测试专属问题**：读屏用户同样
                看不到待批卡片。
           ⇒ 修法：**section 元素常驻 DOM**（只有里面的内容随列表进出）。
             空的时候靠 .is-empty 去掉外观（**不用 display:none** —— 那会把
             节点也从无障碍树里摘掉，等于换一种方式犯同样的错）。
             再给列表容器加 aria-live="polite"：内容变化时强制发一次无障碍
             事件，读屏软件也会播报新增的待批项。 -->
    <section
      class="triage-card acc-approval-card"
      :class="{ 'is-empty': accApprovals.approvals.length === 0 }"
      data-testid="acc-approval-card"
    >
      <template v-if="accApprovals.approvals.length > 0">
        <div class="triage-card-head">
          <span data-testid="acc-approval-count">ACC 待批（{{ accApprovals.approvals.length }}）</span>
          <button class="link-btn" @click="accApprovals.loadApprovals()">刷新</button>
        </div>
        <div class="acc-approval-list" aria-live="polite">
          <div v-for="item in accApprovals.approvals" :key="item.id" class="attention-card approval" data-testid="acc-approval-item">
            <div class="attn-head">
              <span class="attn-kind permission">等审批</span>
              <span class="attn-title" data-testid="acc-approval-title">{{ accApprovalSummary(item) }}</span>
            </div>
            <div class="attn-actions">
              <!--
                option id 必须取智能体给过的那一个：daemon 会逐个比对，
                自造的 id 一律拒；而 daemon 又按 option 的 kind 决定允许/拒绝。
                ⇒ 挑不到就不渲染那个按钮（渲染一个必然被拒的按钮是假动作）。
              -->
              <button
                v-if="pickAccAllowOptionId(item)"
                class="attn-btn primary"
                data-testid="acc-approval-allow-once"
                :disabled="accApprovals.decidingId !== null"
                @click.stop="decideAccApproval(item, pickAccAllowOptionId(item)!)"
              >✓ 允许一次</button>
              <button
                v-if="pickAccRejectOptionId(item)"
                class="attn-btn ghost"
                data-testid="acc-approval-reject"
                :disabled="accApprovals.decidingId !== null"
                @click.stop="decideAccApproval(item, pickAccRejectOptionId(item)!)"
              >✕ 拒绝</button>
            </div>
          </div>
        </div>
      </template>
    </section>

    <!-- 二次展开（2026-12-23 第一波极简）：ACC 生态与任务历史默认收起，
         只留常驻的 ACC 待批卡片 + 这一个入口。 -->
    <div class="acc-more">
      <button
        type="button"
        class="acc-more-toggle"
        :aria-expanded="accMoreOpen ? 'true' : 'false'"
        data-testid="acc-more-toggle"
        @click="accMoreOpen = !accMoreOpen"
      >
        <span class="acc-more-title">ACC 生态与历史</span>
        <span class="material-symbols-outlined acc-more-chevron" :class="{ open: accMoreOpen }" aria-hidden="true">chevron_right</span>
      </button>
      <div v-if="accMoreOpen" class="acc-more-body">
    <!-- ACC 生态：当前任务与已上报的会话。
         这两个读面此前只有 API 没有调用方（前端门禁 check:dead-api 判为
         「新增死能力」⇒ 红的），而它们正是需求里的「获取到当前的会话和
         任务等信息」⇒ 接上来，而不是删导出。
         ⚠ 它**不在**「委托给 ACC」弹窗里：弹窗里多一块内容会让 sheet
         变高到顶满屏（实测：sheet 顶部从 y≈1200 变成 y=0），于是弹窗里
         输入框的坐标全部位移 —— 而那些坐标是 Maestro 流的判据。 -->
    <section class="triage-card acc-eco-card" data-testid="acc-eco-card">
      <div class="triage-card-head">
        <span>ACC 生态</span>
        <button
          class="link-btn"
          data-testid="acc-eco-toggle"
          :disabled="accStore.ecosystemLoading"
          @click="accStore.loadEcosystem()"
        >
          {{ accStore.ecosystemLoading ? '读取中…' : '读取任务与会话' }}
        </button>
      </div>
      <div v-if="accStore.ecosystemError" class="acc-error">
        读不到 ACC 生态：{{ apiError(accStore.ecosystemError, 'errors.operateFailed') }}
      </div>
      <div v-if="accStore.accTasks.length > 0" class="acc-eco-block" data-testid="acc-eco-tasks">
        <div class="acc-eco-title">任务（{{ accStore.accTasks.length }}）</div>
        <div v-for="t in accStore.accTasks.slice(0, 5)" :key="t.id" class="acc-eco-row">
          <span class="acc-eco-name">{{ t.title || t.id }}</span>
          <span v-if="t.status" class="acc-eco-status">{{ t.status }}</span>
        </div>
      </div>
      <div v-if="accStore.accSessions.length > 0" class="acc-eco-block" data-testid="acc-eco-sessions">
        <div class="acc-eco-title">会话（{{ accStore.accSessions.length }}）</div>
        <div v-for="s in accStore.accSessions.slice(0, 5)" :key="s.id" class="acc-eco-row">
          <span class="acc-eco-name">{{ s.agentId || s.agentKind || s.id }}</span>
          <span v-if="s.dispatchId" class="acc-eco-status">{{ s.dispatchId }}</span>
        </div>
      </div>
    </section>

    <!-- ★ 任务历史与产出（2026-10-27）。
         这一块此前**整个不存在**：daemon 侧对 ACC 派单不留 run（已修），
         pocketd 侧也没有出口 ⇒ 手机上既看不到「任务历史」，也看不到
         「生成的文件」。

         ⚠⚠ 三条**判据纪律**（都是真机踩出来的，不是风格偏好）：

         ① **默认收起**：只有用户点了「读取任务历史」才去加载。
            否则本卡的行文本会被两条真机流的无障碍判据命中
            （`notVisible: "maestro-acc-stop"`、
              `notVisible: "已完成|已取消|已失败"`）⇒ 流会红在一个跟被测
            功能无关的地方。

         ② **不在行里渲染智能体的答复原文**：实测 maestro-acc-approve 的
            答复就是「已完成」这三个字 ⇒ 渲染它就等于往屏上放一个
            「已完成」节点。

         ③ 状态标签用「成功 / 失败 / 取消」而**不是**「已完成 / 已失败 /
            已取消」：Maestro 的 visible 是**完整匹配**，那三个词正是
            flow1 里 `notVisible: "已完成|已取消|已失败"` 的目标。

         ⚠ 展开状态在**离开页面时复位**：Maestro 的两条流可能复用一个还
            在前台运行的 App ⇒ 上一次流展开的本卡会把文本留在无障碍树里，
            污染下一次流的判据。 -->
    <section class="triage-card acc-eco-card" data-testid="acc-history-card">
      <div class="triage-card-head">
        <span>任务历史与产出</span>
        <button
          class="link-btn"
          data-testid="acc-history-toggle"
          :disabled="accStore.runsLoading"
          @click="accStore.loadRuns()"
        >
          {{ accStore.runsLoading ? '读取中…' : '读取任务历史' }}
        </button>
      </div>
      <div v-if="accStore.runsError" class="acc-error">
        读不到任务历史：{{ apiError(accStore.runsError, 'errors.operateFailed') }}
      </div>
      <div v-if="accStore.runs.length > 0" class="acc-eco-block" data-testid="acc-history-runs">
        <div class="acc-eco-title">历史（{{ accStore.runs.length }}）</div>
        <div v-for="r in accStore.runs.slice(0, 10)" :key="r.run_id" class="acc-eco-row acc-run-item">
          <button class="acc-run-open" @click="toggleRunDetail(r.run_id)">
            <span class="acc-eco-name">{{ runRowLabel(r) }}</span>
          </button>
          <div v-if="expandedRunId === r.run_id" class="acc-run-detail">
            <div v-if="accStore.runDetailLoading === r.run_id" class="acc-eco-sub">
              读取产出中…
            </div>
            <div v-else-if="accStore.runDetailError" class="acc-error">
              读不到产出：{{ apiError(accStore.runDetailError, 'errors.operateFailed') }}
            </div>
            <template v-else-if="accStore.runDetails[r.run_id]">
              <!--
                ★ 「答复：」这一行**只在答复非空时**渲染。
                这样「看得见『答复：』」就是「答复非空」的证据，而不是
                「标签在、内容空」也能绿。标签本身带前缀，所以它的文本
                节点是「答复：xxx」而不是「xxx」⇒ 不会和
                「已完成|已取消|已失败」那条完整匹配的判据撞上。
              -->
              <div v-if="r.answer" class="acc-eco-sub">
                答复：{{ r.answer }}
              </div>
              <div class="acc-eco-sub">
                产出文件（{{ accStore.runDetails[r.run_id].files.length }}）
              </div>
              <div v-if="accStore.runDetails[r.run_id].files.length === 0" class="acc-eco-sub">
                这次运行没有留下文件
              </div>
              <div
                v-for="f in accStore.runDetails[r.run_id].files"
                :key="f.name"
                class="acc-file-row"
              >
                <button
                  class="link-btn acc-file-name"
                  @click="accStore.loadArtifactContent(r.run_id, f.name)"
                >
                  {{ f.name }}
                </button>
                <span class="acc-eco-time">{{ f.size }} 字节</span>
                <!--
                  ★ 同理：「文件内容」只在**真的读到了内容**时才渲染
                  ⇒ 真机上「看得见『文件内容』」= 「这次真的拿到了字节」。
                -->
                <span
                  v-if="accStore.artifactContents[`${r.run_id}/${f.name}`]"
                  class="acc-eco-sub"
                >文件内容</span>
                <pre
                  v-if="accStore.artifactContents[`${r.run_id}/${f.name}`]"
                  class="acc-file-content"
                >{{ accStore.artifactContents[`${r.run_id}/${f.name}`] }}</pre>
              </div>
              <div class="acc-eco-sub">
                工具调用（{{ accStore.runDetails[r.run_id].artifacts.length }}）
              </div>
              <div
                v-for="(a, i) in accStore.runDetails[r.run_id].artifacts"
                :key="a.tool_call_id || i"
                class="acc-eco-row acc-tool-row"
              >
                <span class="acc-eco-name">{{ toolRowLabel(a, i) }}</span>
              </div>
            </template>
          </div>
        </div>
      </div>
    </section>
      </div>
    </div>

    <!-- Section A: Running Tasks -->
    <section class="section running-section">
      <div class="section-header">
        <h2>
          <span class="dot pulse" />运行中
          <span class="badge">{{ visibleActiveTasks.length }}</span>
        </h2>
        <button class="link-btn" @click="showCreateModal = true">+ 新任务</button>
        <button class="link-btn acc-delegate-btn" @click="openAccDelegate">委托 ACC</button>
      </div>

      <!--
        工作 = 任务：按类型分类（docs/学习muse/03-架构方案.md §1）。
        两行 chip：先按 typeGroup 折叠（工作 / 生活 / 学习 / 其他），
        再按到期收窄（逾期 / 今天 / 本周）。默认不过滤，行为与改造前一致。
      -->
      <!-- 二次展开：分类与到期筛选默认收起，第一波只显示任务列表。 -->
      <div class="work-filter-toggle-row">
        <button
          type="button"
          class="filter-toggle"
          :aria-expanded="filtersOpen ? 'true' : 'false'"
          data-testid="task-filters-toggle"
          @click="filtersOpen = !filtersOpen"
        >
          <span class="material-symbols-outlined" aria-hidden="true">filter_list</span>
          <span>筛选</span>
          <span v-if="filtersActive" class="filter-active-dot" aria-hidden="true" />
        </button>
      </div>
      <div v-if="filtersOpen" class="work-filters" data-testid="task-filters">
        <div class="filter-row">
          <button
            v-for="g in GROUP_CHIPS"
            :key="g.key"
            class="chip"
            :class="{ active: typeGroupFilter === g.key }"
            type="button"
            :data-testid="`task-group-${g.key || 'all'}`"
            @click="typeGroupFilter = g.key"
          >
            {{ g.label }}
            <span v-if="g.count > 0" class="chip-count">{{ g.count }}</span>
          </button>
        </div>
        <div class="filter-row">
          <button
            v-for="d in DUE_CHIPS"
            :key="d.key"
            class="chip subtle"
            :class="{ active: dueFilter === d.key }"
            type="button"
            :data-testid="`task-due-${d.key || 'any'}`"
            @click="dueFilter = d.key"
          >
            {{ d.label }}
          </button>
        </div>
      </div>

      <Skeleton v-if="loading" :count="3" />

      <div v-else-if="visibleActiveTasks.length > 0" class="task-scroll">
        <!-- §843：有行时的失败不打断已加载内容（与 §840/§841/§842 同一套两档契约）。 -->
        <div v-if="tasksError" class="list-error-banner" role="alert">
          <span>{{ tasksErrorNotice.hint }}</span>
          <button type="button" class="banner-retry" @click="loadTasks">{{ tasksErrorNotice.action }}</button>
        </div>
        <template v-for="group in groupedActiveTasks" :key="group.key">
          <div v-if="group.label" class="group-label" :data-testid="`task-group-label-${group.key}`">
            {{ group.label }}
            <span class="badge">{{ group.tasks.length }}</span>
          </div>
          <div
            v-for="task in group.tasks"
            :key="task.id"
            class="task-card compact"
            @click="onTaskClick(task.id)"
            @touchstart="onTaskTouchStart(task, $event)"
            @touchmove="onTouchMove"
            @touchend="onTouchEnd"
            @touchcancel="onTouchCancel"
          >
            <div class="priority-bar" :class="task.priority" />
            <div class="task-body">
              <div class="task-title">{{ task.title }}</div>
              <div class="task-meta-row">
                <span v-if="signalFor(task)" class="health-signal" :class="'tone-' + signalFor(task)!.tone">
                  <span class="health-dot" />{{ signalFor(task)!.action }}<template v-if="signalFor(task)!.since"> · {{ signalFor(task)!.since }}</template>
                </span>
                <span v-if="task.instanceName" class="instance-tag">{{ task.instanceName }}</span>
                <span v-if="task.type && task.type !== 'other'" class="type-tag">{{ typeLabel(task.type) }}</span>
                <span v-if="dueChip(task)" class="due-tag" :class="dueChip(task)!.tone">{{ dueChip(task)!.text }}</span>
                <span v-if="(task.assignees?.length ?? 0) > 0" class="assignee-tag">
                  {{ task.assignees!.length }} 人协作
                </span>
              </div>
            </div>
            <span class="chevron">›</span>
          </div>
        </template>
      </div>

      <!--
        §843：读失败**不得**落进下面的真空态，也**不得**把已加载的任务换掉。
        原来的 catch 写着 `tasks.value = []` ⇒ 一次失败整屏任务消失，
        并显示「暂无运行中的任务」+「点击「+ 新任务」创建」（引导建重复任务）。
        ⚠ 条件自带 `.length === 0` 守卫，且必须排在真空态分支之前（v-else-if 链
          只认第一个为真的）；标志名里的 `Error` 不能省（门禁靠 /error/i 认它）。
      -->
      <EmptyState
        v-else-if="tasksError && visibleActiveTasks.length === 0"
        class="empty-inline"
        icon="⚠️"
        :title="tasksErrorNotice.title"
        :hint="tasksErrorNotice.hint"
        :action-label="tasksErrorNotice.action"
        size="sm"
        variant="inline"
        @action="loadTasks"
      />

      <div v-else class="empty-inline">
        <EmptyState
          icon="📋"
          :title="activeTasks.length > 0 ? '当前筛选下没有任务' : '暂无运行中的任务'"
          hint="点击「+ 新任务」创建，或长按任务卡片操作"
          size="sm"
          variant="inline"
        />
      </div>

      <!-- Blocked tasks (inline) -->
      <div v-if="blockedTasks.length > 0" class="blocked-strip">
        <div class="strip-header">
          <span class="dot blocked" />已阻塞
          <span class="badge warn">{{ blockedTasks.length }}</span>
        </div>
        <div
          v-for="task in blockedTasks"
          :key="task.id"
          class="task-card compact blocked-card"
          @click="onTaskClick(task.id)"
          @touchstart="onTaskTouchStart(task, $event)"
          @touchmove="onTouchMove"
          @touchend="onTouchEnd"
            @touchcancel="onTouchCancel"
        >
          <div class="priority-bar" :class="task.priority" />
          <div class="task-body">
            <div class="task-title">{{ task.title }}</div>
            <div class="task-meta-row">
              <span v-if="signalFor(task)" class="health-signal" :class="'tone-' + signalFor(task)!.tone">
                <span class="health-dot" />{{ signalFor(task)!.action }}<template v-if="signalFor(task)!.since"> · {{ signalFor(task)!.since }}</template>
              </span>
            </div>
          </div>
          <span class="chevron">›</span>
        </div>
      </div>
    </section>

    <!-- Section B: AI Sessions -->
    <section class="section sessions-section">
      <div class="section-header">
        <h2>
          <span class="dot session" />会话
          <span class="badge">{{ sessions.length }}</span>
        </h2>
        <button class="link-btn" @click="onToggleQuickPrompt">提问</button>
        <button class="link-btn" @click="router.push('/sessions')">全部</button>
      </div>

      <Skeleton v-if="sessionsLoading" :count="3" />

      <div v-else-if="visibleSessions.length > 0" class="session-list">
        <!-- §843：同上，有行时挂横幅而不是清空。 -->
        <div v-if="sessionsError" class="list-error-banner" role="alert">
          <span>{{ sessionsErrorNotice.hint }}</span>
          <button type="button" class="banner-retry" @click="loadSessions">{{ sessionsErrorNotice.action }}</button>
        </div>
        <div
          v-for="s in visibleSessions"
          :key="s.id"
          class="session-item"
          @click="openSession(s)"
          @touchstart="onSessionTouchStart(s, $event)"
          @touchmove="onTouchMove"
          @touchend="onTouchEnd"
            @touchcancel="onTouchCancel"
        >
          <span class="status-dot" :class="s.status" />
          <div class="session-body">
            <div class="session-title">{{ s.title || '未命名会话' }}</div>
            <div class="session-meta">
              <span v-if="s.instanceName" class="instance-tag sm">{{ s.instanceName }}</span>
              <span v-if="s.updatedAt" class="meta-muted time">{{ timeAgo(s.updatedAt) }}</span>
            </div>
          </div>
          <span class="chevron">›</span>
        </div>
      </div>

      <!-- §843：读失败分支，与任务区同形（条件自带 `.length === 0` 守卫、排在真空态之前）。 -->
      <EmptyState
        v-else-if="sessionsError && visibleSessions.length === 0"
        class="empty-inline"
        icon="⚠️"
        :title="sessionsErrorNotice.title"
        :hint="sessionsErrorNotice.hint"
        :action-label="sessionsErrorNotice.action"
        size="sm"
        variant="inline"
        @action="loadSessions"
      />

      <div v-else class="empty-inline" role="button" tabindex="0" @click="onToggleQuickPrompt" @keydown.enter="onToggleQuickPrompt">
        <EmptyState
          icon="💬"
          title="暂无会话"
          hint="点这里提问，开始新对话"
          size="sm"
          variant="inline"
        />
      </div>
    </section>

    <!-- Section C: 已结束（collapsed）——
         ★ 2026-10-26 修：这一区原来只收 status==='completed'，
           于是 **failed / cancelled 的任务在手机上彻底消失** ——
           用户分不清「我停掉了」和「它不见了」，而需求里明写着
           「识别它的状态」「同步查看任务历史」。
           ⇒ 现在收 completed / failed / cancelled 三种终态，并逐条标出状态。
           ⚠ 分区标题从「已完成」改成「已结束」：把失败的任务写进「已完成」
             是把失败藏进成功桶（同一个坑 refine-outcome-notice 里已经踩过）。
           ⚠ 标题的 testid 带状态后缀（finished-task-title-<status>）：
             断言「某标题出现在**已完成**里」和「某标题出现在**失败**里」
             是两件不同的事，共用一个 testid 就分不出来（会命中另一条）。 -->
    <section v-if="finishedTasks.length > 0" class="section completed-section">
      <div class="section-header" data-testid="completed-section-toggle" @click="showCompleted = !showCompleted">
        <h2>
          <span class="dot done" />已结束
          <span class="badge muted">{{ finishedTasks.length }}</span>
        </h2>
        <span class="expand-icon" :class="{ open: showCompleted }">›</span>
      </div>

      <div v-if="showCompleted" class="completed-list" role="list" aria-live="polite">
        <div
          v-for="task in finishedTasks"
          :key="task.id"
          role="listitem"
          class="task-card compact completed-card"
          :class="`status-${task.status}`"
          @click="onTaskClick(task.id)"
          @touchstart="onTaskTouchStart(task, $event)"
          @touchmove="onTouchMove"
          @touchend="onTouchEnd"
            @touchcancel="onTouchCancel"
        >
          <div class="task-body">
            <div class="task-title done" :data-testid="`finished-task-title-${task.status}`">{{ task.title }}</div>
            <span class="meta-muted time">{{ timeAgo(task.updatedAt) }}</span>
            <span class="task-status-tag" :class="`tone-${task.status}`" data-testid="finished-task-status">
              {{ finishedStatusLabel(task.status) }}
            </span>
          </div>
        </div>
      </div>
    </section>

    <!-- Task Context Menu (long-press) -->
    <BottomSheet
      :model-value="showContextMenu && !!contextTask"
      :title="contextTask?.title ?? ''"
      close-on-overlay
      @update:model-value="(v) => { if (!v) closeContextMenu() }"
    >
      <div class="context-actions">
        <button class="ctx-btn" @click="ctxViewDetail">查看详情</button>
        <button
          v-if="contextTask?.status === 'active'"
          class="ctx-btn danger"
          @click="ctxStopSessions"
        >⏹ 停止会话</button>
        <button
          v-if="contextTask?.status === 'active'"
          class="ctx-btn danger"
          :disabled="stoppingTaskId === contextTask?.id"
          @click="ctxStopTask"
        >⏹ 停止任务</button>
        <!-- 移效（移交）：ACC 绑定任务转派到另一个 runtime/agent。
             组合事务在后端（task_transfer.go）；这里只收集目标。 -->
        <button
          v-if="contextTask?.status === 'active'"
          class="ctx-btn"
          :disabled="transferringTaskId === contextTask?.id"
          @click="ctxOpenTransfer"
        >🔀 移交到其他智能体</button>
        <button class="ctx-btn" @click="ctxResume">▶ 继续跟进</button>
        <button
          v-if="contextTask?.status !== 'active'"
          class="ctx-btn"
          @click="ctxUpdateStatus('active')"
        >▶ 恢复</button>
        <button
          v-if="contextTask?.status === 'active'"
          class="ctx-btn"
          @click="ctxUpdateStatus('blocked')"
        >⏸ 暂停</button>
        <button
          v-if="contextTask?.status !== 'completed'"
          class="ctx-btn"
          @click="ctxUpdateStatus('completed')"
        >✅ 完成</button>
        <button class="ctx-btn danger" @click="ctxDelete">🗑 删除</button>
      </div>
    </BottomSheet>

    <!-- 移效（移交）目标收集。提交后后端组合事务：取消旧派单 → 同一 ACC
         任务重派 → 换绑 → activity 记录；失败 fail-closed（502）。 -->
    <BottomSheet
      :model-value="showTransferSheet && !!transferTaskRef"
      :title="`移交「${transferTaskRef?.title ?? ''}」`"
      close-on-overlay
      @update:model-value="(v) => { if (!v) closeTransferSheet() }"
    >
      <div class="transfer-form">
        <label class="transfer-field">
          <span>目标 runtime</span>
          <input
            v-model="transferRuntimeId"
            type="text"
            placeholder="如 runtime-211-docker（留空 = 系统默认）"
          />
        </label>
        <label class="transfer-field">
          <span>目标 agent</span>
          <input
            v-model="transferAgentId"
            type="text"
            placeholder="如 opencode（留空 = 系统默认）"
          />
        </label>
        <p class="transfer-hint">移交会取消旧派单并重新派发同一任务；进行中的执行会被终止。</p>
        <button
          class="ctx-btn primary"
          :disabled="transferringTaskId === transferTaskRef?.id || !transferRuntimeId.trim()"
          @click="submitTransfer"
        >{{ transferringTaskId === transferTaskRef?.id ? '移交中…' : '确认移交' }}</button>
      </div>
    </BottomSheet>

    <!-- 「继续跟进 / 提示词的修改」：ACC 派单任务的原生会话抽屉。
         ★ 2026-10-27：原生会话没有 instance，全局会话视图发不了消息给它
           （stores/session.ts 的 sendPrompt 要求 instance_id）
           ⇒ 「继续」必须落在这里（任务域的 message 端点）。 -->
    <TaskSessionSheet
      :task-id="resumeSheetTaskId"
      :row="resumeSheetRow"
      :initial-prompt="resumePrompt"
      @close="closeResumeSheet"
    />

    <!-- Session Context Menu (long-press): 停止 / 归档 -->
    <BottomSheet
      :model-value="showSessionMenu && !!contextSession"
      :title="contextSession?.title || '未命名会话'"
      close-on-overlay
      @update:model-value="(v) => { if (!v) closeSessionMenu() }"
    >
      <div class="context-actions">
        <button
          v-if="contextSession?.status === 'active' || contextSession?.status === 'streaming'"
          class="ctx-btn danger"
          @click="ctxStopSession"
        >⏹ 停止</button>
        <button class="ctx-btn" @click="ctxArchiveSession">📥 归档（本地）</button>
      </div>
    </BottomSheet>

    <!-- Create Task Modal -->
    <BottomSheet
      :model-value="showCreateModal"
      title="创建任务"
      height="auto"
      @update:model-value="(v) => { showCreateModal = v }"
    >
      <div class="create-task-form">
        <div class="form-group">
          <label>标题 *</label>
          <input v-model="newTask.title" type="text" placeholder="输入任务标题" />
        </div>
        <div class="form-group">
          <label>描述</label>
          <textarea v-model="newTask.description" placeholder="输入任务描述" rows="2" />
        </div>
        <!--
          工作 = 任务：创建时就定分类与期限，而不是建完再补。
          分类是闭合枚举（后端 worktype.go 校验，非法值 400），下拉只给合法值。
        -->
        <div class="form-group">
          <label>分类</label>
          <select v-model="newTask.type" data-testid="create-task-type">
            <option v-for="opt in TYPE_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.group }} · {{ opt.label }}
            </option>
          </select>
        </div>
        <div class="form-row">
          <div class="form-group half">
            <label>优先级</label>
            <select v-model="newTask.priority">
              <option value="high">高</option>
              <option value="medium">中</option>
              <option value="low">低</option>
            </select>
          </div>
          <div class="form-group half">
            <label>状态</label>
            <select v-model="newTask.status">
              <option value="active">进行中</option>
              <option value="blocked">已阻塞</option>
            </select>
          </div>
        </div>
        <div class="form-row">
          <div class="form-group half">
            <label>截止日期</label>
            <input v-model="newTask.dueDate" type="date" data-testid="create-task-due" />
          </div>
          <div class="form-group half">
            <label>提醒</label>
            <select v-model="newTask.remindOffset">
              <option value="0">不提醒</option>
              <option value="3600">提前 1 小时</option>
              <option value="86400">提前 1 天</option>
            </select>
          </div>
        </div>
      </div>
      <template #footer>
        <button class="btn cancel" @click="showCreateModal = false">取消</button>
        <button class="btn primary" :disabled="!newTask.title || creating" @click="handleCreate">
          {{ creating ? '创建中…' : '创建' }}
        </button>
      </template>
    </BottomSheet>

    <!-- Delegate to ACC Modal -->
    <BottomSheet
      :model-value="showAccModal"
      title="委托给 ACC"
      close-on-overlay
      @update:model-value="(v) => { if (!v) closeAccDelegate() }"
    >
      <div class="create-task-form">
        <p class="acc-hint">ACC 会接管后续会话与执行，无需在手机上跟进。</p>
        <div class="form-group">
          <!-- ★ label[for]/input[id]（2026-11-19）：弹窗高度随键盘/数据状态位移，
               流按坐标点输入框必抖（实测同一坐标两轮一发中一发空）。label[for]
               让「点 label ⇒ 聚焦输入框」，Maestro 按 label 文本点击即与布局无关；
               同时也是真实用户的无障碍改进（点标签聚焦）。 -->
          <label for="acc-delegate-title">标题 *</label>
          <input
            id="acc-delegate-title"
            v-model="accDraft.title"
            type="text"
            placeholder="例如：实现登录页面"
            maxlength="120"
          />
        </div>
        <div class="form-group">
          <label for="acc-delegate-description">描述（可选）</label>
          <textarea
            id="acc-delegate-description"
            v-model="accDraft.description"
            placeholder="补充背景、目标或验收标准"
            rows="3"
            maxlength="500"
          />
          <div class="char-counter">{{ accDraft.description.length }} / 500</div>
        </div>
        <div class="form-group">
          <!-- ⚠ 这里**不能**给 label 加 for / select 加 id（2026-11-19 实测）：
               Chromium 会用关联 label 的文本当 select 的 a11y 名称，
               顶掉原先暴露的「选中 option 文本」，砸掉
               acc-delegate-stop 步骤2 的「自动选择当前可派的智能体」断言。 -->
          <label>派给哪个智能体（可选）</label>
          <select v-model="accDraft.agentId" class="acc-agent-select">
            <option value="">自动选择当前可派的智能体</option>
            <option v-for="a in accStore.agents" :key="a.id" :value="a.id">
              {{ a.name || a.id }}{{ a.status ? `（${a.status}）` : '' }}
            </option>
          </select>
          <div v-if="accStore.agentsLoading" class="char-counter">正在读取 ACC 智能体…</div>
          <div v-else-if="accStore.agentsError" class="acc-error">
            读不到智能体清单（可留空由服务端选）：{{ apiError(accStore.agentsError, 'errors.operateFailed') }}
          </div>
        </div>
        <div v-if="accStore.error" class="acc-error">{{ apiError(accStore.error, 'errors.operateFailed') }}</div>
      </div>
      <template #footer>
        <button class="btn cancel" :disabled="accStore.submitting" @click="closeAccDelegate">取消</button>
        <button
          class="btn primary"
          :disabled="!accDraft.title.trim() || accStore.submitting"
          @click="submitAccDelegate"
        >
          {{ accStore.submitting ? '提交中…' : '委托给 ACC' }}
        </button>
      </template>
    </BottomSheet>
  </div>
  </PullToRefresh>

  <!-- 快速提问：默认不占位，点标题栏/会话区「提问」才展开。 -->
  <div
    v-if="quickPromptOpen"
    ref="voiceBarEl"
    class="voice-bar"
    :class="{ snapping: chromeSnapping, 'chrome-hidden': chromeHidden }"
    :inert="voiceBarInert"
  >
    <div class="voice-bar-head">
      <span>快速提问</span>
      <button type="button" aria-label="关闭输入框" @click="onCloseQuickPrompt">
        <span class="material-symbols-outlined" aria-hidden="true">close</span>
      </button>
    </div>
    <UnifiedComposer
      v-model="quickPrompt"
      input-id="quick-prompt-input"
      placeholder="快速提问..."
      :enable="{ voice: true, image: false, camera: false, file: false, agent: true, optimize: true }"
      submit-label="提问"
      :agent-id="quickAgentId"
      @update:agent-id="quickAgentId = $event"
      @submit="sendQuickPrompt"
    />
  </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, inject, nextTick, onActivated, onMounted, onUnmounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, type Task, type TaskTypeGroup, type SessionLink, type TaskSessionBundleRow } from '../../api/client'
import { readSelectedInstance } from '../../config/selected-instance'
import wsClient from '../../api/websocket'
import { useToast } from '../../composables/useToast'
import { useListScene } from '../../composables/use-list-scene'
import {
  listReadFailureNotice,
  type ListReadFailureNotice,
} from '../../utils/list-load-state'
import { useApprovalAlerts } from '../../composables/useApprovalAlerts'
import { useAccTasksStore } from '../../stores/accTasks'
import { useAccApprovalsStore } from '../../stores/accApprovals'
import {
  accApprovalSummary,
  pickAccAllowOptionId,
  pickAccRejectOptionId,
} from './accApprovalLogic'
import { useAuthStore } from '../../stores/auth'
import { EmptyState, PullToRefresh, Skeleton, UnifiedComposer } from '../../components'
import HeaderActionsPortal from '../../components/layout/HeaderActionsPortal.vue'
import { assessHealth, summarizeHealth, formatDuration, type HealthSignal } from './health'
import { useInstanceApprovals, type PendingItem } from './useInstanceApprovals'
import {
  readArchivedIds,
  setSessionArchived,
  type ArchiveScope,
} from '../sessions/sessionArchive'
import { useConfirm } from '../../composables/useConfirm'
import BottomSheet from '../../components/base/BottomSheet.vue'
import TaskSessionSheet from './TaskSessionSheet.vue'
import { SCROLL_CHROME_KEY } from '../../composables/scroll-chrome'
import { useApiError } from '../../composables/useApiError'
import {
  QUICK_PROMPT_DEFAULT,
  closeQuickPrompt,
  quickPromptInset,
  toggleQuickPrompt,
} from './quick-prompt'

defineOptions({ name: 'TasksView' })

const apiError = useApiError()
const router = useRouter()
const { confirm } = useConfirm()

/* ── 滚动联动底部 chrome：滚动上报已由 PullToRefresh 内置（inject 同一
   context），这里只把 voice-bar 高度上报给引擎（参与隐藏距离与让位）。 */
const chromeCtx = inject(SCROLL_CHROME_KEY, null)
const chromeSnapping = chromeCtx?.snapping ?? ref(false)
const chromeHidden = chromeCtx?.hidden ?? ref(false)
const voiceBarEl = ref<HTMLElement | null>(null)
const voiceBarInert = computed(() => chromeHidden.value)
let voiceBarRO: ResizeObserver | null = null
const quickPromptState = ref(QUICK_PROMPT_DEFAULT)
const quickPromptOpen = computed(() => quickPromptState.value === 'open')
// 快速提问的专家角色（统一输入组件工具行内选择；随 prompt 传给目标会话）
const quickAgentId = ref<string | undefined>(undefined)
const auth = useAuthStore()

// ── 健康度 / 分诊（设计方案 v2 §4.1/§4.2，P0 近似数据） ──
const approvals = useInstanceApprovals(() => currentInstance.value?.id || '')
// ACC 派单的待批项（另一个数据源：agent-companion 的干预队列）。
const accApprovals = useAccApprovalsStore()
let accApprovalTimer: ReturnType<typeof setInterval> | null = null

async function decideAccApproval(item: { id: string }, optionId: string) {
  const ok = await accApprovals.decide(item.id, optionId)
  if (ok) {
    // 应答后立刻再拉一次：智能体可能紧接着又问下一条。
    await accApprovals.loadApprovals()
  }
}
useApprovalAlerts(approvals.pending, { instanceId: () => currentInstance.value?.id || '' })
const showTriage = ref(false)
/** 驱动 "距上次活动" 周期刷新的时钟（30s 一跳，避免整页轮询）。 */
const nowTick = ref(Date.now())
let nowTimer: ReturnType<typeof setInterval> | null = null
const approvalBusy = ref<string | null>(null)

function toggleTriage() {
  if (!triage.value.hasAttention) return
  showTriage.value = !showTriage.value
}

/** 每个任务的健康信号（P0：task.pendingApprovals + updatedAt 近似）。 */
function signalFor(task: Task): HealthSignal | undefined {
  if (!task) return undefined
  return assessHealth({
    active: task.status === 'active',
    updatedAt: task.updatedAt,
    pendingApprovals: task.status === 'active' ? task.pendingApprovals ?? 0 : 0,
    now: nowTick.value,
  })
}

/** L0 分诊条聚合计数：needs-input 以实例待审批拉取为准（最权威），任务信号兜底。 */
const triage = computed(() => {
  const signals: HealthSignal[] = []
  for (const t of activeTasks.value) {
    const sig = signalFor(t)
    if (sig) signals.push(sig)
  }
  const s = summarizeHealth(signals)
  const needsInput = Math.max(s.needsInput, approvals.pending.value.length)
  return {
    needsInput,
    stalled: s.stalled,
    running: s.running,
    hasAttention: needsInput + s.stalled > 0,
  }
})

/** L1 需介入：审批条目 + 疑似卡死任务，按等待时长降序。 */
const attentionItems = computed(() => {
  const approvalCards = approvals.pending.value.map((item) => ({
    type: 'approval' as const,
    key: item.requestId,
    waitMs: nowTick.value - item.firstSeenAt,
    item,
  }))
  const stalledCards: Array<{
    type: 'stalled'
    key: string
    waitMs: number
    task: Task
  }> = []
  for (const t of activeTasks.value) {
    const sig = signalFor(t)
    if (sig?.state === 'stalled') stalledCards.push({ type: 'stalled', key: `task-${t.id}`, waitMs: sig.sinceMs, task: t })
  }
  return [...approvalCards, ...stalledCards].sort((a, b) => b.waitMs - a.waitMs)
})

/** 审批卡标题：动作 / 问题 + 所属会话。 */
function approvalTitle(item: PendingItem): string {
  const base =
    item.kind === 'permission'
      ? item.action || '工具调用'
      : item.question?.question || 'AI 提问'
  const title = sessionTitleById.value.get(item.sessionId)
  return title ? `${base} · ${title}` : base
}

/** 问答候选 chips（最多展示 3 个，其余走详情）。 */
function questionOptions(item: PendingItem): string[] {
  return (item.question?.options ?? [])
    .map((o) => o.label)
    .filter(Boolean)
    .slice(0, 3)
}

const sessionTitleById = computed(
  () => new Map(sessions.value.map((s) => [s.id, s.title || s.id.slice(0, 8)])),
)

async function inlineReply(item: PendingItem, decision: 'once' | 'reject') {
  if (approvalBusy.value) return
  approvalBusy.value = item.requestId
  try {
    const status = await approvals.replyPermission(item, decision)
    if (status === 'confirmed') toast.success(decision === 'once' ? '已批准' : '已拒绝')
    else if (status === 'queued-offline') toast.info('当前离线，决定已入队，联网后自动发送')
    else if (status === 'conflict') toast.error('该请求已过期或已在别处处理')
    else toast.error('发送失败，请重试')
  } finally {
    approvalBusy.value = null
  }
}

async function inlineAnswer(item: PendingItem, optionLabel: string) {
  if (approvalBusy.value) return
  approvalBusy.value = item.requestId
  try {
    const status = await approvals.answerQuestion(item, optionLabel)
    if (status === 'confirmed') toast.success('已回答')
    else if (status === 'conflict') toast.error('该提问已过期或已在别处处理')
    else toast.error('发送失败，请重试')
  } finally {
    approvalBusy.value = null
  }
}

function openApprovalDetail(item: PendingItem) {
  router.push({
    path: `/sessions/${item.sessionId}`,
    query: { instance_id: currentInstance.value?.id || '', approval: 'open' },
  })
}

// ── 会话归档（本地元数据，sessionArchive.ts；归档从指挥中心列表隐藏） ──
const archivedSets = ref<Map<string, Set<string>>>(new Map())

function archiveScopeFor(instanceId?: string): ArchiveScope {
  return { workspaceId: auth.workspaceId || 'default', instanceId: instanceId || 'all' }
}

function loadArchivedSets() {
  const sets = new Map<string, Set<string>>()
  const instanceIds = new Set(sessions.value.map((s) => s.instanceId || 'all'))
  for (const iid of instanceIds) {
    sets.set(iid, readArchivedIds(localStorage, archiveScopeFor(iid === 'all' ? undefined : iid)))
  }
  archivedSets.value = sets
}

const visibleSessions = computed(() =>
  sessions.value.filter((s) => !archivedSets.value.get(s.instanceId || 'all')?.has(s.id)),
)

// ── Context menu (long-press) ──
const showContextMenu = ref(false)
const contextTask = ref<Task | null>(null)
// 「继续跟进」打开的原生会话抽屉（ACC 派单的会话没有 instance，
// 只能走任务域的会话抽屉 —— 见 ctxResume 的注释）。
const resumeSheetRow = ref<TaskSessionBundleRow | null>(null)
const resumeSheetTaskId = ref('')
const resumePrompt = ref('继续')
let longPressTimer: ReturnType<typeof setTimeout> | null = null
let pressStart = { x: 0, y: 0 }
let suppressClick = false

// ── State ──
const currentInstance = ref<any>(null)
const tasks = ref<Task[]>([])
const sessions = ref<any[]>([])
const loading = ref(true)
const sessionsLoading = ref(true)
/**
 * §843：读取失败说明（整份 notice 一个来源，模板只读不拼）。
 *
 * ⚠ 名字里必须带 `Error`：门禁 `list-error-failpath` 用 `/error/i` 认出
 *   「错误分支」再查它的行数守卫 ⇒ 叫 `tasksFailed` 的话这条分支会被整体跳过，
 *   守卫被拿掉也没人喊（§840 已在会议侧踩过一次，§842 又在目录侧踩了一次）。
 * ⚠ 另配一个**永远非空**的 computed 供模板绑定：`vue-tsc` 不用模板条件
 *   收窄后续属性，直接绑 `tasksError.title` 会报 TS18047 possibly null。
 */
const tasksError = ref<ListReadFailureNotice | null>(null)
const sessionsError = ref<ListReadFailureNotice | null>(null)
const tasksErrorNotice = computed<ListReadFailureNotice>(
  () => tasksError.value ?? listReadFailureNotice('任务'),
)
const sessionsErrorNotice = computed<ListReadFailureNotice>(
  () => sessionsError.value ?? listReadFailureNotice('会话'),
)
const showCreateModal = ref(false)
/** §855/D13：新建任务的「正在提交」守卫（防往返窗口内双击创建两条）。 */
const creating = ref(false)
const showCompleted = ref(false)
/** 二次展开：任务分类/到期筛选面板（默认收起）。 */
const filtersOpen = ref(false)
/** 二次展开：ACC 生态与任务历史（默认收起）。 */
const accMoreOpen = ref(false)
const quickPrompt = ref('')

const newTask = ref({
  title: '',
  description: '',
  priority: 'medium',
  status: 'active',
  // 工作=任务的分类与期限（docs/学习muse/03-架构方案.md §1）。
  // dueDate 用 <input type="date"> 的 yyyy-mm-dd，提交时换算成 unix 秒。
  type: 'other' as string,
  dueDate: '',
  remindOffset: 0,
})

/** 分类下拉的候选：与后端 worktype.go 的 typeGroups 一一对应（闭合枚举）。 */
const TYPE_OPTIONS: Array<{ value: string; label: string; group: string }> = [
  { value: 'dev', label: '开发', group: '工作' },
  { value: 'ops', label: '运维', group: '工作' },
  { value: 'project', label: '项目', group: '工作' },
  { value: 'meeting', label: '会议', group: '工作' },
  { value: 'doc', label: '文档', group: '工作' },
  { value: 'comms', label: '沟通', group: '工作' },
  { value: 'admin', label: '行政', group: '工作' },
  { value: 'errand', label: '杂事', group: '生活' },
  { value: 'family', label: '家庭', group: '生活' },
  { value: 'finance', label: '财务', group: '生活' },
  { value: 'health', label: '健康', group: '生活' },
  { value: 'study', label: '学习', group: '学习' },
  { value: 'research', label: '研究', group: '学习' },
  { value: 'review', label: '复盘', group: '学习' },
  { value: 'other', label: '未分类', group: '其他' },
]

/** yyyy-mm-dd → 当天 23:59 的 unix 秒；空值或非法值返回 0（不设期限）。 */
function parseDueDate(value: string): number {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return 0
  const d = new Date(`${value}T23:59:00`)
  const sec = d.getTime()
  return Number.isFinite(sec) ? Math.floor(sec / 1000) : 0
}

// ── Delegate to ACC ──
const toast = useToast()
const accStore = useAccTasksStore()
const showAccModal = ref(false)
const accDraft = ref({ title: '', description: '', agentId: '' })

/* ── 任务历史与产出（2026-10-27）────────────────────────────────────────
 *
 * ⚠ 展开状态必须在**离开页面时复位**。
 *
 * Maestro 的两条真机流可能复用同一个还活着的 App 进程 ⇒ 上一次流里
 * 展开的本卡会把它的行文本留在无障碍树里，而 flow1 用
 * `notVisible: "已完成|已取消|已失败"` 判「已结束分区是不是折叠着」、
 * flow2 用 `notVisible: "maestro-acc-stop"` 判「任务是不是离开了列表」
 * ⇒ 残留的文本会让下一次流红在一个跟被测功能无关的地方。
 *
 * 这不是洁癖：判据必须打在**它要判的那个对象**上，屏上多出来的同形
 * 文本就是污染源。 */
const expandedRunId = ref<string | null>(null)

/**
 * run 的状态标签。
 *
 * ★ 刻意用「成功 / 失败 / 取消」，**不是**「已完成 / 已失败 / 已取消」。
 *   Maestro 的 visible 是**完整匹配**，那三个带「已」的词正是 flow1 里
 *   `notVisible: "已完成|已取消|已失败"` 的匹配目标 ⇒ 一旦渲染出来，
 *   「已结束分区是不是折叠着」这个判据永远为假。
 */
function runStateLabel(state?: string): string {
  switch (state) {
    case 'succeeded':
      return '成功'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '取消'
    case 'running':
      return '进行中'
    case 'waiting_permission':
      return '等待审批'
    case 'cancelling':
      return '取消中'
    case 'queued':
      return '排队中'
    default:
      return state || '未知'
  }
}

/**
 * 一行 run 的标题。
 *
 * ★ 单一插值 ⇒ 无障碍树里只有**一个**文本节点。
 *   多个插值会被拆成多个文本节点，其中一个可能恰好是「已完成」。
 *
 * ★ 不渲染答复原文：实测智能体的答复可能就是「已完成」三个字 ⇒ 渲染它
 *   等于往屏上放一个「已完成」节点（见上面的纪律 ②）。
 */
function runRowLabel(r: {
  kind?: string
  agent_id?: string
  run_id: string
  state?: string
  started_at?: string
}): string {
  const who = r.kind || r.agent_id || r.run_id
  return `${who} · ${runStateLabel(r.state)} · ${formatRunTime(r.started_at)}`
}

/** 一行工具调用的标题。同样是单一插值。 */
function toolRowLabel(a: { tool_title?: string; tool_kind?: string }, i: number): string {
  const title = a.tool_title || a.tool_kind || '工具调用'
  return `${i + 1}. ${title}`
}

/** 把 RFC3339 时间压成「MM-DD HH:mm」。非法输入返回空串。 */
function formatRunTime(ts?: string): string {
  if (!ts) return ''
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 展开/收起一条 run 的产出；第一次展开时才去读。 */
async function toggleRunDetail(runId: string) {
  if (!runId) return
  if (expandedRunId.value === runId) {
    expandedRunId.value = null
    return
  }
  expandedRunId.value = runId
  if (!accStore.runDetails[runId]) {
    await accStore.loadRunDetail(runId)
  }
}

function openAccDelegate() {
  accDraft.value = { title: '', description: '', agentId: '' }
  accStore.reset()
  showAccModal.value = true
  // 拉 ACC 的智能体清单，让用户能选「派给谁」。失败不阻断（后端会自己选）。
  void accStore.loadAccAgents()
}

function closeAccDelegate() {
  showAccModal.value = false
}

async function submitAccDelegate() {
  const title = accDraft.value.title.trim()
  if (!title) return
  const created = await accStore.createTask({
    title,
    description: accDraft.value.description.trim() || undefined,
    agentId: accDraft.value.agentId || undefined,
  })
  if (created) {
    // 追加到本地任务列表，不重新拉取
    const accTask: Task = {
      id: created.id || `acc-${Date.now()}`,
      title: created.title,
      description: created.description,
      status: 'active',
      priority: 'medium',
      source: 'acc',
      createdAt: created.createdAt || new Date().toISOString(),
      updatedAt: created.updatedAt || new Date().toISOString(),
      sessionCount: 0,
      instanceName: currentInstance.value?.displayName || currentInstance.value?.name || 'ACC',
    }
    tasks.value.unshift(accTask)
    closeAccDelegate()
    toast.success(`已委托给 ACC：${created.title}`)
  } else {
    toast.error(accStore.error || '委托失败，请重试')
  }
}

// ── Computed ──
const activeTasks = computed(() =>
  tasks.value
    .filter((t) => t.status === 'active')
    .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
)

const blockedTasks = computed(() =>
  tasks.value.filter((t) => t.status === 'blocked')
)

// ★ 2026-10-26：终态任务**不能只留 completed**。
//   （原来这里有个只收 completed 的 completedTasks —— failed / cancelled
//   的任务在手机上彻底消失，用户分不清「被拒/被停」和「任务不见了」。
//   那个 computed 已删除，别再加回来。）
//   ⇒ 终态三兄弟一起进「已结束」区，并逐条标出状态。
const finishedTasks = computed(() =>
  tasks.value
    .filter((t) => t.status === 'completed' || t.status === 'failed' || t.status === 'cancelled')
    .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
)

// 终态标签：与 TaskDetailView / TaskCollaborationPanel 的词汇一致
// （「已完成 / 失败 / 已取消」），别自造第四套说法。
function finishedStatusLabel(status: string): string {
  switch (status) {
    case 'completed':
      return '已完成'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已取消'
    default:
      return status
  }
}

// ── 工作=任务：类型分组 + 到期筛选（docs/学习muse/03-架构方案.md §1.2）──
//
// 分组键优先用服务端返回的 typeGroup；老数据 / ACC 与 OpenCode 投影没有这个
// 字段时回落到 type 的前缀表，再回落到 'other'。这样老任务不会因为缺字段
// 消失，只是没有自己的分类标签。

const TYPE_GROUP_OF: Record<string, TaskTypeGroup> = {
  dev: 'work', ops: 'work', project: 'work', meeting: 'work',
  doc: 'work', comms: 'work', admin: 'work',
  errand: 'life', family: 'life', finance: 'life', health: 'life',
  study: 'learning', research: 'learning', review: 'learning',
  other: 'other',
}

const GROUP_ORDER: TaskTypeGroup[] = ['work', 'life', 'learning', 'other']
const GROUP_LABEL: Record<TaskTypeGroup, string> = {
  work: '工作',
  life: '生活',
  learning: '学习',
  other: '未分类',
}

const TYPE_LABEL: Record<string, string> = {
  dev: '开发', ops: '运维', project: '项目', meeting: '会议',
  doc: '文档', comms: '沟通', admin: '行政',
  errand: '杂事', family: '家庭', finance: '财务', health: '健康',
  study: '学习', research: '研究', review: '复盘',
  other: '未分类',
}

function groupOf(task: Task): TaskTypeGroup {
  if (task.typeGroup && task.typeGroup in GROUP_LABEL) return task.typeGroup
  const byType = task.type ? TYPE_GROUP_OF[task.type] : undefined
  return byType ?? 'other'
}

function typeLabel(type: string): string {
  return TYPE_LABEL[type] ?? type
}

const typeGroupFilter = ref<TaskTypeGroup | ''>('')
const dueFilter = ref<'' | 'overdue' | 'today' | 'week'>('')
/** 筛选面板收起时仍要让用户知道「有筛选在生效」。 */
const filtersActive = computed(() => typeGroupFilter.value !== '' || dueFilter.value !== '')

function isOverdue(task: Task, nowSec: number): boolean {
  return (task.dueAt ?? 0) > 0 && task.dueAt! < nowSec
}

function endOfToday(nowSec: number): number {
  const d = new Date(nowSec * 1000)
  d.setHours(23, 59, 59, 999)
  return Math.floor(d.getTime() / 1000)
}

function matchesDueFilter(task: Task, nowSec: number): boolean {
  if (dueFilter.value === '') return true
  const due = task.dueAt ?? 0
  // 没有截止时间的任务在"逾期/今天/本周"下不显示：按到期筛选时，
  // 把无期限任务混进来会让筛选结果看不出意义。
  if (due <= 0) return false
  if (dueFilter.value === 'overdue') return due < nowSec
  if (dueFilter.value === 'today') return due <= endOfToday(nowSec)
  return due <= nowSec + 7 * 86400
}

const visibleActiveTasks = computed(() => {
  const nowSec = Math.floor(Date.now() / 1000)
  return activeTasks.value.filter(
    (t) =>
      (typeGroupFilter.value === '' || groupOf(t) === typeGroupFilter.value) &&
      matchesDueFilter(t, nowSec),
  )
})

const GROUP_CHIPS = computed(() => [
  { key: '' as TaskTypeGroup | '', label: '全部', count: activeTasks.value.length },
  ...GROUP_ORDER.map((g) => ({
    key: g,
    label: GROUP_LABEL[g],
    count: activeTasks.value.filter((t) => groupOf(t) === g).length,
  })),
])

const DUE_CHIPS: Array<{ key: '' | 'overdue' | 'today' | 'week'; label: string }> = [
  { key: '', label: '全部期限' },
  { key: 'overdue', label: '已逾期' },
  { key: 'today', label: '今天' },
  { key: 'week', label: '本周' },
]

/**
 * 分组后的运行中任务。只保留非空组；当用户已经选了某个分组时不再重复
 * 显示组标题（chip 已经说明了当前在看哪一组）。
 */
const groupedActiveTasks = computed(() => {
  const list = visibleActiveTasks.value
  if (typeGroupFilter.value !== '') {
    return [{ key: typeGroupFilter.value as string, label: '', tasks: list }]
  }
  return GROUP_ORDER.map((g) => ({
    key: g,
    label: GROUP_LABEL[g],
    tasks: list
      .filter((t) => groupOf(t) === g)
      .sort((a, b) => {
        // 有截止时间的排前面且按时间升序；都没有时沿用 updatedAt 倒序。
        const da = a.dueAt ?? 0
        const db = b.dueAt ?? 0
        if (da && db) return da - db
        if (da) return -1
        if (db) return 1
        return (b.updatedAt || '').localeCompare(a.updatedAt || '')
      }),
  })).filter((g) => g.tasks.length > 0)
})

/** 到期小标签：逾期 / 今天 HH:MM / MM-DD。返回 null 表示不显示。 */
function dueChip(task: Task): { text: string; tone: 'overdue' | 'today' | 'later' } | null {
  const due = task.dueAt ?? 0
  if (due <= 0) return null
  const nowSec = Math.floor(Date.now() / 1000)
  if (due < nowSec) {
    return { text: `逾期 ${formatDue(due, nowSec)}`, tone: 'overdue' }
  }
  if (due <= endOfToday(nowSec)) {
    return { text: `今天 ${formatClock(due)}`, tone: 'today' }
  }
  return { text: formatDue(due, nowSec), tone: 'later' }
}

function formatClock(unixSec: number): string {
  const d = new Date(unixSec * 1000)
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

function formatDue(unixSec: number, nowSec: number): string {
  const d = new Date(unixSec * 1000)
  const today = new Date(nowSec * 1000)
  const sameYear = d.getFullYear() === today.getFullYear()
  const md = `${d.getMonth() + 1}-${String(d.getDate()).padStart(2, '0')}`
  return sameYear ? md : `${d.getFullYear()}-${md}`
}

// ── Pull-down close (BottomSheet 已具备内建下拉关闭，无需再外挂) ──

/** 状态从无变有"需要你"时自动展开折叠区（业界即时提醒惯例）。
 *  注意必须放在 triage/activeTasks 等全部依赖声明之后：watch 注册时会
 *  立即求值 getter，提前声明会触发 TDZ ReferenceError（ISSUES #20 排查
 *  中发现：原位置在 const triage 之前，该 watcher 因 TDZ 从未生效）。 */
watch(
  () => triage.value.hasAttention,
  (has) => {
    if (has && !showTriage.value) showTriage.value = true
  },
)

// ── Lifecycle ──
// 本视图在 App.vue 的 KeepAlive include 名单里（LIST_CACHE_NAMES 有 'TasksView'），
// 进 /tasks/:id 只是被**失活**、不会卸载，所以 onMounted 不会重跑。
// 之前没有任何 onActivated / useListScene，返回时列表保持进入详情前的样子。
// WS 只覆盖 task_created / task_updated / session_attached，**没有删除事件**，
// 于是「在详情页删掉任务 → 返回」列表里那条还在。
// 详情页三处写操作已改为 markListDirty('tasks')，这里按脏标记刷新。
useListScene('tasks', handleRefresh)

onMounted(() => {
  currentInstance.value = readSelectedInstance()
  loadTasks()
  loadSessions()
  // L0/L1 数据源：实例级待审批实时流（WS 事件驱动 + 首拉）。
  approvals.startLive()
  // ACC 派单的待批项：另一个数据源（agent-companion 的干预队列），没有 WS
  // 事件可挂 ⇒ 轮询。5s 一跳：待批窗口（daemon 侧 120s）本来就短，
  // 拉得太慢会让人来不及答。
  accApprovals.loadApprovals()
  accApprovalTimer = setInterval(() => { accApprovals.loadApprovals() }, 5_000)
  nowTimer = setInterval(() => { nowTick.value = Date.now() }, 30_000)
  wsClient.on('task_created', handleTaskUpdate)
  wsClient.on('task_updated', handleTaskUpdate)
  wsClient.on('session_attached', handleSessionAttached)
})

// ★ 任务历史卡片的展开态在**视图重新激活**时复位。
//
// 本视图在 KeepAlive 名单里（进 /tasks/:id 只是失活，不会卸载）⇒ 复位点
// 必须挂在 onActivated 上，不是 onMounted。
//
// 为什么必须复位：展开后的详情里会出现产出文件的内容和工具标题，而
// Maestro 的判据是**整屏**的无障碍文本匹配 ⇒ 上一条流展开后留下的文本
// 会让下一条流的 `notVisible: "已完成|已取消|已失败"` 永远为假。
//
// 只复位展开态，不清列表：折叠态的行文本是「智能体类型 · 状态 · 时间」，
// 不可能是那三个词，也不可能是任务标题 ⇒ 不会污染判据，而用户从详情页
// 回来还能看到历史。
onActivated(() => {
  expandedRunId.value = null
})

onUnmounted(() => {
  expandedRunId.value = null
  approvals.stopLive()
  if (accApprovalTimer !== null) {
    clearInterval(accApprovalTimer)
    accApprovalTimer = null
  }
  if (nowTimer !== null) {
    clearInterval(nowTimer)
    nowTimer = null
  }
  wsClient.off('task_created', handleTaskUpdate)
  wsClient.off('task_updated', handleTaskUpdate)
  wsClient.off('session_attached', handleSessionAttached)
  voiceBarRO?.disconnect()
  if (chromeCtx) chromeCtx.bottomInsetHeight.value = 0
})

// ── Data Loading ──
async function handleRefresh() {
  await Promise.all([loadTasks(), loadSessions(), approvals.refresh(), accApprovals.loadApprovals()])
}

async function loadTasks() {
  loading.value = true
  tasksError.value = null
  try {
    // BUG-AL：这里原本传 `{ source: 'opencode' }`，但 handleCreate 建出来的任务
    // 硬编码 `source: 'local'`（同文件 ~1059 行）。两个值永远不相交，于是
    // **通过这个 UI 创建的任务，在自己的列表里永远看不见**——实测
    // `GET /api/tasks` 返回 5 条（全是 local），`?source=opencode` 返回 0 条。
    //
    // 本视图是任务聚合看板（active/blocked/completed 三段都由 tasks.value 驱动），
    // 且 ACC 委托产出的是 source='acc'，同样会被这个过滤吃掉。
    // stores/opencode.ts 调 getTasks(instanceId) 本就不带 source 过滤，两处口径必须一致，
    // 所以这里去掉 source 过滤，按 workspace 返回全部任务。
    const instanceTasks = await api.getTasks(undefined)
    tasks.value = (instanceTasks || []).map((t: any) => ({
      ...t,
      instanceName: t.instanceName || currentInstance.value?.displayName || currentInstance.value?.name || '',
    }))
  } catch (e) {
    // ⚠️ 2026-10-18（§843）：原来这里是 `tasks.value = []` —— 不是「忘了显示错误」，
    // 而是**主动把已加载的行清空**。后果：
    //   ① 用户已有 N 个任务时，一次刷新失败 ⇒ 整屏任务从视野里消失，
    //      而后端数据一直都在 —— 这正是 `list-error-failpath` 为 UI-07e
    //      （实机读数：失败前 4 行 → 失败后 0 行）建立的那道契约要防的形态；
    //   ② 落进 `v-else` 的「暂无运行中的任务」+「点击「+ 新任务」创建」
    //      ⇒ 谎报 + **引导用户去建重复任务**。
    // ⇒ 改为 fail-open：保留已加载行，只挂一条非破坏性提示（仓库既有契约，
    //   见 `continuousList.ts` refresh 注释与 UI规范 07 §2「失败保留旧内容及筛选」）。
    console.error('Failed to load tasks:', e)
    tasksError.value = listReadFailureNotice('任务', { hasRows: tasks.value.length > 0 })
  } finally {
    loading.value = false
  }
}

async function loadSessions() {
  sessionsLoading.value = true
  sessionsError.value = null
  try {
    const data = await api.getAllSessions(undefined, 10, 0)
    sessions.value = (data.sessions || []).map((s: any) => ({
      id: s.id || s.ID || '',
      title: s.title || s.Title || '',
      status: s.status || s.Status || 'idle',
      instanceId: s.instanceId || s.InstanceId || '',
      instanceName: s.instanceName || s.InstanceName || '',
      updatedAt: s.updatedAt || s.UpdatedAt || '',
    }))
    loadArchivedSets()
  } catch (e) {
    // ⚠️ §843：同 `loadTasks()` —— 原来是 `sessions.value = []`（主动清空）
    // ⇒ 一次失败就把整屏会话清掉，并显示「暂无会话」+「点这里提问，开始新对话」。
    console.error('Failed to load sessions:', e)
    sessionsError.value = listReadFailureNotice('会话', { hasRows: sessions.value.length > 0 })
  } finally {
    sessionsLoading.value = false
  }
}

// ── Handlers ──
function handleTaskUpdate(task: Task) {
  const idx = tasks.value.findIndex((t) => t.id === task.id)
  if (idx >= 0) tasks.value[idx] = { ...tasks.value[idx], ...task }
  else tasks.value.unshift({ ...task, instanceName: currentInstance.value?.displayName || '' })
}

function handleSessionAttached(link: any) {
  const task = tasks.value.find((t) => t.id === link.taskId)
  if (task) task.sessionCount = (task.sessionCount || 0) + 1
}

async function handleCreate() {
  // ⚠§855/D13：原来只有 `if (!newTask.value.title) return`。
  //   但「清空 newTask.title」与「按钮 `:disabled="!newTask.title"`」都排在
  //   **await api.createTask 之后** ⇒ 按钮要等一次网络往返才变灰，
  //   **往返窗口内的双击会真的创建两条任务**（id 是本地 `task-${Date.now()}`）。
  //   ⛔ 这一点**推不出「点一下就行」**：移动端触摸重复上报与 WebView 的事件合并
  //   都可能让 handler 在同一个手势里跑两次；守卫必须是函数体里的，不是模板里的。
  //   一致性对照：同仓 4 处同类动作**都有**重入守卫 ——
  //   `NoteEditView::onSave`（`saving`）、`NoteDetailView::summarize`（`summarizing`）、
  //   以及 FlashcardListView / FlashcardEditView / StudyHubView 三个 `submitCreateDeck`
  //   （`deckCreating`）⇒ 这里缺的是**一致性**，不是能力。
  if (!newTask.value.title || creating.value) return
  creating.value = true
  try {
    const dueAt = parseDueDate(newTask.value.dueDate)
    // 提醒时间不能晚于截止时间；选了「提前 N」但没填截止日时按无提醒处理，
    // 否则后端会 400（remindAt must not be after dueAt）。
    const remindAt =
      dueAt > 0 && newTask.value.remindOffset > 0 && dueAt - newTask.value.remindOffset > 0
        ? dueAt - newTask.value.remindOffset
        : 0
    const task: Task = {
      id: `task-${Date.now()}`,
      title: newTask.value.title,
      description: newTask.value.description,
      status: newTask.value.status as any,
      priority: newTask.value.priority as any,
      type: newTask.value.type,
      typeGroup: TYPE_GROUP_OF[newTask.value.type] as TaskTypeGroup,
      dueAt: dueAt || undefined,
      remindAt: remindAt || undefined,
      workstreamId: currentInstance.value?.id,
      source: 'local',
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
      sessionCount: 0,
    }
    await api.createTask(task)
    newTask.value = {
      title: '',
      description: '',
      priority: 'medium',
      status: 'active',
      type: 'other',
      dueDate: '',
      remindOffset: 0,
    }
    showCreateModal.value = false
    loadTasks()
  } catch (e) {
    // ⚠§855/D13：原来只有 `console.error` ⇒ 创建失败时弹窗仍开着、
    //   表单原样保留，但**零用户可见提示**，用户只会当成没点到。
    console.error('Failed to create task:', e)
    toast.error(apiError(e, 'errors.operateFailed'))
  } finally {
    creating.value = false
  }
}

function viewTask(taskId: string) {
  router.push({ path: `/tasks/${taskId}` })
}

function onTaskClick(taskId: string) {
  if (suppressClick) return
  viewTask(taskId)
}

/** 通用长按：500ms 无移动触发 onFire（振动反馈 + 抑制后续 click）。 */
function startLongPress(e: TouchEvent, onFire: () => void) {
  const t = e.touches[0]
  if (!t) return
  pressStart = { x: t.clientX, y: t.clientY }
  longPressTimer = setTimeout(() => {
    onFire()
    suppressClick = true
    if (typeof navigator !== 'undefined' && navigator.vibrate) navigator.vibrate(12)
    setTimeout(() => { suppressClick = false }, 400)
  }, 500)
}

function onTouchMove(e: TouchEvent) {
  if (!longPressTimer) return
  const t = e.touches[0]
  if (!t) return
  if (Math.abs(t.clientX - pressStart.x) > 8 || Math.abs(t.clientY - pressStart.y) > 8) {
    clearTimeout(longPressTimer)
    longPressTimer = null
  }
}

function onTouchEnd() {
  if (longPressTimer) {
    clearTimeout(longPressTimer)
    longPressTimer = null
  }
}

/**
 * touchcancel：系统接管手势时 WebView 派发的事件（不是 touchend）。
 *
 * ★ 2026-10-26：长按**文本**时 Android WebView 会先起文本选择
 *   ⇒ 派发 touchcancel（并伴随一次 touchmove）⇒ 原实现只听 touchend，
 *   计时器既没被清掉、也可能被 touchmove 误清 ⇒ 长按菜单不可靠。
 *   ⇒ 显式处理 touchcancel：清掉计时器（用户已把手移开 / 系统接管了）。
 */
function onTouchCancel() {
  if (longPressTimer) {
    clearTimeout(longPressTimer)
    longPressTimer = null
  }
}

function onTaskTouchStart(task: Task, e: TouchEvent) {
  startLongPress(e, () => {
    contextTask.value = task
    showContextMenu.value = true
  })
}

// ── 会话长按菜单：停止 / 归档 ──
const showSessionMenu = ref(false)
const contextSession = ref<any | null>(null)

function onSessionTouchStart(s: any, e: TouchEvent) {
  startLongPress(e, () => {
    contextSession.value = s
    showSessionMenu.value = true
  })
}

function closeSessionMenu() {
  showSessionMenu.value = false
  contextSession.value = null
}

async function ctxStopSession() {
  const s = contextSession.value
  if (!s) return
  closeSessionMenu()
  try {
    await api.interruptSession(s.id, s.instanceId || currentInstance.value?.id || '')
    toast.success('已发送停止指令')
    loadSessions()
  } catch (e) {
    console.error('Failed to interrupt session:', e)
    toast.error('停止失败，请重试')
  }
}

function ctxArchiveSession() {
  const s = contextSession.value
  if (!s) return
  const iid = s.instanceId || 'all'
  const next = setSessionArchived(
    localStorage,
    archiveScopeFor(iid === 'all' ? undefined : iid),
    s.id,
    true,
  )
  archivedSets.value = new Map(archivedSets.value).set(iid, next)
  closeSessionMenu()
  toast.success('已归档（本地隐藏，可在会话列表管理）')
}

function closeContextMenu() {
  showContextMenu.value = false
  contextTask.value = null
}

function ctxViewDetail() {
  if (contextTask.value) viewTask(contextTask.value.id)
  closeContextMenu()
}

async function ctxUpdateStatus(status: string) {
  if (!contextTask.value) return
  const task = contextTask.value
  const old = task.status
  task.status = status
  try {
    await api.updateTask(task.id, { status })
    closeContextMenu()
  } catch (e) {
    task.status = old
    console.error('Failed to update task:', e)
    toast.error('操作失败，请重试')
  }
}

async function ctxDelete() {
  if (!contextTask.value || !(await confirm({ title: '删除任务', message: `确定删除「${contextTask.value.title}」？此操作不可撤销。`, confirmText: '删除', danger: true }))) return
  const id = contextTask.value.id
  try {
    await api.deleteTask(id)
    tasks.value = tasks.value.filter((t) => t.id !== id)
    closeContextMenu()
  } catch (e) {
    console.error('Failed to delete task:', e)
    toast.error('删除失败，请重试')
  }
}

/**
 * 停止任务关联的全部会话（POST /api/mobile/sessions/:id/interrupt，服务端经
 * opencode adapter 调上游 /session/:id/abort —— 设计方案 v2 §4.2-4 的 P0
 * 落地通道；plugin_hub 的 session.stop 命令信封存在协议缺口且无调用方，
 * 见 STATUS-MATRIX 备注）。
 */
async function stopTaskSessions(task: Task): Promise<void> {
  if (!(await confirm({ title: '停止会话', message: `停止「${task.title}」关联的会话？进行中的 agent 循环将被中断。`, confirmText: '停止', danger: true }))) return
  try {
    const links = await api.getTaskSessions(task.id)
    if (links.length === 0) {
      toast.error('该任务没有关联会话')
      return
    }
    let stopped = 0
    let failed = 0
    for (const link of links) {
      try {
        await api.interruptSession(link.sessionId, link.instanceId || currentInstance.value?.id || '')
        stopped++
      } catch {
        failed++
      }
    }
    if (stopped > 0) toast.success(`已停止 ${stopped} 个会话${failed ? `，${failed} 个失败` : ''}`)
    else toast.error('停止失败，请重试')
    loadSessions()
  } catch (e) {
    console.error('Failed to stop task sessions:', e)
    toast.error('停止失败，请重试')
  }
}

function ctxStopSessions() {
  const task = contextTask.value
  if (!task) return
  closeContextMenu()
  void stopTaskSessions(task)
}

/**
 * 停止任务（POST /api/tasks/{id}/cancel）。
 *
 * ★ 2026-10-25（审计轮）：这是**唯一**能把「停」送到 ACC 的通道 ——
 * 对经 ACC 委派的任务，后端会取当前 fencing token 去取消那条派单。
 * 此前 App 没有任何调用方（任务菜单只有「完成/删除」，会话级才有「停止」），
 * 于是在手机上「停」这个动作根本不存在。
 *
 * 失败时把后端给的错误原样带出来：ACC 拒绝（502 acc_cancel_unavailable /
 * 409 lease_fenced）与本地 404 是两回事，不能都显示成「失败，请重试」。
 */
const stoppingTaskId = ref<string | null>(null)

async function stopTask(task: Task): Promise<void> {
  if (!(await confirm({
    title: '停止任务',
    message: `停止「${task.title}」？如果它已派给 ACC，智能体会被真正叫停。`,
    confirmText: '停止',
    danger: true,
  }))) return
  stoppingTaskId.value = task.id
  try {
    await api.cancelTask(task.id, 'user_stopped')
    const local = tasks.value.find((t) => t.id === task.id)
    if (local) {
      local.status = 'cancelled'
      local.updatedAt = new Date().toISOString()
    }
    toast.success('已停止')
    // 用本视图自己的刷新（useListScene('tasks', handleRefresh)），别引别处的脏标记
    void handleRefresh()
  } catch (e: any) {
    console.error('Failed to cancel task:', e)
    // 原始错误不许直接上屏（前端门禁 check:raw-error）：走已有的映射。
    toast.error(apiError(e, 'errors.operateFailed'))
  } finally {
    stoppingTaskId.value = null
  }
}

function ctxStopTask() {
  const task = contextTask.value
  if (!task) return
  closeContextMenu()
  void stopTask(task)
}

/**
 * 移效（移交）：ACC 绑定任务转派到另一个 runtime/agent。
 * 见 task_transfer.go —— 后端组合事务（取消旧派单 → 同一 ACC 任务重派 →
 * 换绑 → activity 记录），前端只收集目标。502 = fail-closed（旧派单没取消
 * 成），与本地 404 是不同的故障。
 */
const showTransferSheet = ref(false)
const transferTaskRef = ref<Task | null>(null)
const transferRuntimeId = ref('runtime-211-docker')
const transferAgentId = ref('opencode')
const transferringTaskId = ref<string | null>(null)

function ctxOpenTransfer() {
  const task = contextTask.value
  if (!task) return
  closeContextMenu()
  transferTaskRef.value = task
  transferRuntimeId.value = 'runtime-211-docker'
  transferAgentId.value = 'opencode'
  showTransferSheet.value = true
}

function closeTransferSheet() {
  showTransferSheet.value = false
  transferTaskRef.value = null
}

async function submitTransfer(): Promise<void> {
  const task = transferTaskRef.value
  if (!task || transferringTaskId.value === task.id) return
  const runtimeId = transferRuntimeId.value.trim()
  if (!runtimeId) return
  transferringTaskId.value = task.id
  try {
    const res = await api.transferTask(task.id, runtimeId, transferAgentId.value.trim() || undefined, 'user_transfer')
    toast.success(`已移交到 ${res.runtimeId || runtimeId}/${res.agentId || transferAgentId.value || '默认'}`)
    closeTransferSheet()
    void handleRefresh()
  } catch (e: any) {
    console.error('Failed to transfer task:', e)
    toast.error(apiError(e, 'errors.operateFailed'))
  } finally {
    transferringTaskId.value = null
  }
}

/** 继续跟进：跳到任务最近的关联会话并预填「继续」草稿（可编辑再发送）。 */
async function ctxResume() {
  const task = contextTask.value
  if (!task) return
  closeContextMenu()
  try {
    const links = await api.getTaskSessions(task.id)
    // ★ 2026-10-27：ACC 派单出来的会话是 **companion 原生会话**（没有 instance）。
    //   它**不能**走 /sessions/:id —— App 的全局会话视图发消息要求 instance_id，
    //   跳过去只会看到一个发不出消息的空会话。
    //   ⇒ 原生会话走任务域的会话抽屉（那里有任务域的 message 端点）。
    const native = links.find((l) => l.native === true)
    if (native) {
      openResumeSheet(task.id, native)
      return
    }
    if (links.length > 0) {
      const link = links[0]
      router.push({
        path: `/sessions/${link.sessionId}`,
        query: {
          instance_id: link.instanceId || currentInstance.value?.id || '',
          prompt: '继续',
        },
      })
    } else {
      viewTask(task.id)
    }
  } catch (e) {
    console.error('Failed to resume task:', e)
    viewTask(task.id)
  }
}

/** 打开原生会话抽屉（继续 / 改提示词）。 */
function openResumeSheet(taskId: string, link: SessionLink) {
  resumeSheetTaskId.value = taskId
  resumePrompt.value = '继续'
  resumeSheetRow.value = {
    id: link.sessionId,
    title: link.sessionId,
    lane: 'current',
    agentKind: link.kind || '',
    agentSessionId: link.sessionId,
    instanceId: link.instanceId || '',
    role: link.role,
    tokensIn: 0,
    tokensOut: 0,
    tokensCache: null,
    native: true,
  }
}

function closeResumeSheet() {
  resumeSheetRow.value = null
  resumeSheetTaskId.value = ''
}

function openSession(s: any) {
  const instId = s.instanceId || currentInstance.value?.id || ''
  router.push({
    path: `/sessions/${s.id}`,
    query: { instance_id: instId, title: s.title },
  })
}

// ── Voice（语音输入已由 UnifiedComposer 内置；输入框按需展开） ──

function bindVoiceBarChrome() {
  voiceBarRO?.disconnect()
  voiceBarRO = null
  const vb = voiceBarEl.value
  if (!vb || !chromeCtx) {
    if (chromeCtx) chromeCtx.bottomInsetHeight.value = 0
    return
  }
  const measure = () => {
    chromeCtx.bottomInsetHeight.value = quickPromptInset(
      quickPromptState.value,
      vb.offsetHeight,
    )
  }
  measure()
  voiceBarRO = new ResizeObserver(measure)
  voiceBarRO.observe(vb)
  vb.querySelector<HTMLTextAreaElement>('textarea')?.focus()
}

function onToggleQuickPrompt() {
  quickPromptState.value = toggleQuickPrompt(quickPromptState.value)
}

function onCloseQuickPrompt() {
  quickPromptState.value = closeQuickPrompt(quickPromptState.value)
}

watch(quickPromptOpen, async (open) => {
  if (!open) {
    voiceBarRO?.disconnect()
    voiceBarRO = null
    if (chromeCtx) chromeCtx.bottomInsetHeight.value = 0
    return
  }
  await nextTick()
  bindVoiceBarChrome()
})

function sendQuickPrompt(payload: { text: string }) {
  const text = payload.text.trim()
  if (!text) return
  // Find the most recent active session, or navigate to sessions
  const activeSession = sessions.value.find((s) => s.status === 'active') || sessions.value[0]
  if (activeSession) {
    router.push({
      path: `/sessions/${activeSession.id}`,
      query: {
        instance_id: activeSession.instanceId,
        title: activeSession.title,
        prompt: text,
        ...(quickAgentId.value ? { agent_id: quickAgentId.value } : {}),
      },
    })
  } else {
    // 无任何会话时不能丢掉用户输入：跳 AI 聊天页新建对话并预填草稿。
    // 旧实现 router.push('/sessions') 会静默丢弃文本，导致「提问」无任何响应。
    router.push({
      path: '/ai-chat',
      query: {
        prompt: text,
        ...(quickAgentId.value ? { agent_id: quickAgentId.value } : {}),
      },
    })
  }
  quickPrompt.value = ''
  onCloseQuickPrompt()
}

// ── Utils ──
function timeAgo(dateStr?: string): string {
  if (!dateStr) return ''
  const diff = Date.now() - new Date(dateStr).getTime()
  const mins = Math.floor(diff / 60000)
  if (mins < 1) return '刚刚'
  if (mins < 60) return `${mins}分钟前`
  const hrs = Math.floor(mins / 60)
  if (hrs < 24) return `${hrs}小时前`
  const days = Math.floor(hrs / 24)
  return `${days}天前`
}
</script>

<style scoped>
/* flex 根：滚动区占满剩余高度，快速提问框作为停靠 footer 落在内容盒底
   （= tabbar 上沿；键盘弹出时根布局收缩，自动改 dock 键盘）。 */
.ai-view {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.ai-hub-scroll {
  flex: 1 1 auto;
  min-height: 0;
  /* 覆盖 PullToRefresh 自带的 height:100%（flex 子项高度由 flex 决定） */
  height: auto;
}
.ai-hub {
  background: var(--bg-base);
  display: flex;
  flex-direction: column;
  gap: 2px;
  /* tabbar 已在滚动区之外（.content 槽位 + footer），列表末尾仅留呼吸间距 */
  padding-bottom: var(--space-3);
}

/* ── 状态徽章（注入 AppLayout 标题栏右侧）+ 内联 triage 卡 ── */
/* 顶栏 pill：44px 触摸热区，与 AppLayout header-actions 通用风格一致 */
.triage-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 44px;
  height: 36px;
  padding: 0 12px;
  border-radius: 999px;
  border: 1px solid var(--border);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  white-space: nowrap;
  transition: background var(--duration-fast) var(--ease-out);
}
.triage-pill:active { background: var(--bg-subtle); }
.triage-pill.allclear {
  border-color: color-mix(in srgb, var(--success) 25%, var(--border));
  background: color-mix(in srgb, var(--success) 8%, var(--bg-card));
}
.triage-pill.attention {
  border-color: color-mix(in srgb, var(--danger) 35%, var(--border));
  background: color-mix(in srgb, var(--danger) 8%, var(--bg-card));
}
.triage-dot { font-size: var(--text-xs); line-height: 1; }
.triage-text {
  font-size: var(--text-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 14ch;
}
.triage-text strong { font-weight: 700; }
.triage-sub { color: var(--warning); font-weight: 600; }

/* 窄屏 pill 收紧（<380px 只保留点+数字，去掉"全部正常"等文字）。 */
@media (max-width: 380px) {
  .triage-pill { padding: 0 8px; }
  /* 窄屏只保留 点+数字：整体隐藏"全部正常 ·"文字标签，避免半截截断 */
  .triage-label { display: none; }
  .triage-text { max-width: 6ch; }
}

/* 内联 triage 折叠卡（在 main 内容区最顶部，不是 sticky） */
.triage-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0 0 var(--space-3);
  padding: 10px 12px;
  border: 1px solid color-mix(in srgb, var(--danger) 25%, var(--border));
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--danger) 4%, var(--bg-card));
}
.triage-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--text-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--danger);
}
/* ACC 待批区块空的时候：section **常驻 DOM**（无障碍树的要求，见模板注释），
   但屏幕上不能留下一个空边框框 ⇒ 只去掉外观。
   ⚠ 不用 display:none —— 那会把节点从无障碍树里也摘掉，
   等于把「v-if 卸载重建」那个老问题换个写法再犯一遍。 */
.acc-approval-card.is-empty {
  margin: 0;
  padding: 0;
  border: none;
  border-radius: 0;
  background: none;
}
.triage-card-head .link-btn { font-size: var(--text-2xs); }
.triage-empty {
  font-size: var(--text-sm);
  color: var(--text-muted);
  text-align: center;
  padding: 8px 0;
}
.attention-card {
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-left: 3px solid var(--danger);
  border-radius: 8px;
  padding: 8px 10px;
}
.attention-card.stalled {
  border-left-color: var(--warning);
}
.attn-head {
  display: flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
}
.attn-kind {
  flex-shrink: 0;
  font-size: var(--text-xs);
  font-weight: 700;
  padding: 1px 6px;
  border-radius: 4px;
  line-height: 15px;
  background: var(--danger-bg, rgba(239, 68, 68, 0.1));
  color: var(--danger);
}
.attn-kind.question,
.attn-kind.stalled {
  background: var(--warning-bg, rgba(245, 158, 11, 0.12));
  color: var(--warning);
}
.attn-title {
  flex: 1;
  min-width: 0;
  font-size: var(--text-smd);
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.attn-wait {
  flex-shrink: 0;
  font-size: var(--text-2xs);
  color: var(--text-muted);
}
.attn-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.attn-btn {
  min-height: 36px;
  padding: 6px 14px;
  font-size: var(--text-smd);
  font-weight: 600;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-elevated);
  color: var(--text-primary);
  cursor: pointer;
}
.attn-btn:active {
  transform: scale(0.97);
}
.attn-btn:disabled {
  opacity: 0.5;
}
.attn-btn.primary {
  background: var(--brand-primary);
  border-color: var(--brand-primary);
  color: var(--text-inverse);
}
.attn-btn.ghost {
  color: var(--text-secondary);
}
.attn-btn.ghost-danger {
  color: var(--danger);
  border-color: var(--danger-bg, rgba(239, 68, 68, 0.2));
}
.attn-btn.chip {
  background: var(--brand-bg);
  border-color: color-mix(in srgb, var(--brand-primary) 25%, var(--border));
  color: var(--brand-primary);
}

/* ── Section ── */
.section {
  padding: 10px var(--space-3) 6px;
}
.section-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
  padding: 0 2px;
}
.section-header h2 {
  font-size: var(--text-smd);
  font-weight: 600;
  color: var(--text-secondary);
  margin: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  letter-spacing: 0.3px;
}
.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  display: inline-block;
  flex-shrink: 0;
}
.dot.pulse {
  background: var(--success);
  animation: pulse 2s infinite;
}
.dot.blocked { background: var(--warning); }
.dot.session { background: var(--brand-primary); }
.dot.done { background: var(--text-muted); }

@keyframes pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.4; }
}

.badge {
  font-size: var(--text-xs);
  font-weight: 700;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--bg-subtle);
  color: var(--text-secondary);
  line-height: 16px;
}
.badge.warn {
  background: var(--warning-bg);
  color: var(--warning);
}
.badge.muted {
  background: var(--bg-subtle);
  color: var(--text-muted);
}

.link-btn {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--brand-primary);
  background: none;
  border: none;
  cursor: pointer;
  padding: 4px 8px;
}

/* ── Delegate to ACC ── */
.acc-eco-block {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 8px;
  background: var(--surface-2);
}
.acc-eco-title {
  /* 字号走 token（门禁 check:font-size-token-equal）：12px 与 --text-sm
     同值 ⇒ 换 token 是**零视觉变化**。本轮顺手把这一块也换掉
     （它是既有的违规点，门禁因此本来就红）。 */
  font-size: var(--text-sm);
  color: var(--text-secondary);
  margin-bottom: 4px;
}
.acc-eco-row {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--text-smd);
  padding: 2px 0;
}
.acc-eco-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.acc-eco-status {
  color: var(--text-secondary);
  font-size: var(--text-sm);
  flex-shrink: 0;
}
/* ── 任务历史与产出（2026-10-27） ── */
.acc-run-item {
  display: block;
  flex-direction: column;
  align-items: stretch;
}
.acc-run-open {
  display: block;
  width: 100%;
  text-align: left;
  background: none;
  border: none;
  padding: 2px 0;
  color: inherit;
  font: inherit;
  cursor: pointer;
}
.acc-run-detail {
  padding: 4px 0 6px 10px;
  border-left: 2px solid var(--surface-2);
  margin: 2px 0 6px;
}
.acc-eco-sub {
  font-size: var(--text-sm);
  color: var(--text-secondary);
  margin: 4px 0 2px;
}
.acc-eco-time {
  color: var(--text-secondary);
  font-size: var(--text-sm);
  flex-shrink: 0;
}
.acc-file-row {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px;
  font-size: var(--text-smd);
  padding: 2px 0;
}
.acc-file-name {
  font-size: var(--text-smd);
}
.acc-file-content {
  flex-basis: 100%;
  margin: 4px 0 0;
  padding: 6px 8px;
  border-radius: 6px;
  background: var(--surface-2);
  font-size: var(--text-sm);
  line-height: 1.4;
  max-height: 220px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
}

.section-header .acc-delegate-btn {
  margin-left: 8px;
}
.acc-hint {
  font-size: var(--text-sm);
  color: var(--text-muted);
  margin: -8px 0 14px;
}
.char-counter {
  text-align: right;
  font-size: var(--text-2xs);
  color: var(--text-muted);
  margin-top: 4px;
}
.acc-error {
  font-size: var(--text-sm);
  color: var(--danger);
  background: var(--danger-bg, rgba(239, 68, 68, 0.08));
  padding: 6px 10px;
  border-radius: 6px;
  margin: 4px 0 8px;
}

/* §843：与 SessionListView / EmailInboxView / EmailFolderListView 的 .list-error-banner
   同源，四处可对照。本文件是 scoped 样式，不复制一份就没有任何视觉。 */
.list-error-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  background: var(--danger-bg, rgba(239, 68, 68, 0.08));
  color: var(--danger);
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-sm);
  border-radius: var(--radius-sm);
  margin-bottom: var(--space-2);
}
.banner-retry {
  flex: 0 0 auto;
  background: transparent;
  color: inherit;
  border: 1px solid currentColor;
  border-radius: var(--radius-sm);
  padding: 2px var(--space-2);
  font-size: var(--text-sm);
  cursor: pointer;
}

/* ── Task Cards (Codex compact) ── */
.task-scroll {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.task-card.compact {
  display: flex;
  align-items: center;
  gap: 10px;
  background: var(--bg-elevated);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 8px 10px;
  cursor: pointer;
  transition: background 120ms;
  /* ★ 2026-10-26：必须禁掉文本选择，否则 Android WebView 的长按**文本**
     会先弹系统的文本选择菜单（Copy / Share / Select all / Read aloud），
     把长按事件吃掉 ⇒ 本卡片的长按菜单（⏹ 停止任务 / ✅ 完成 / 🗑 删除）
     在真机上**根本弹不出来**。
     实测（emulator-5556，2026-10-26 12:30）：长按「maestro-acc-stop」
     弹出来的是系统文本菜单，失败现场的无障碍树里只有
     Copy | Share | Select all | Read aloud，没有「停止任务」。
     ⚠ 桌面端/浏览器里选中标题文字是有用的，但**列表卡片上的长按菜单**
       才是这个页面的主交互 ⇒ 卡片整体禁选（移动端列表的常规做法）。 */
  -webkit-user-select: none;
  user-select: none;
  -webkit-touch-callout: none;
}
.task-card.compact:active {
  background: var(--bg-subtle);
}
.priority-bar {
  width: 2px;
  height: 28px;
  border-radius: 1px;
  flex-shrink: 0;
}
.priority-bar.high { background: var(--danger); }
.priority-bar.medium { background: var(--warning); }
.priority-bar.low { background: var(--success); }

.task-body {
  flex: 1;
  min-width: 0;
}
.task-title {
  font-size: var(--text-smd);
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  line-height: 18px;
}
.task-title.done {
  color: var(--text-muted);
  text-decoration: line-through;
}
.task-meta-row {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
  min-width: 0;
}
/* ── 健康信号行（信号即界面：色点 + 当前动作 · 距上次活动） ── */
.health-signal {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--text-2xs);
  font-weight: 600;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary);
}
.health-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--text-muted);
}
.health-signal.tone-danger { color: var(--danger); }
.health-signal.tone-danger .health-dot { background: var(--danger); animation: pulse 1.6s infinite; }
.health-signal.tone-warning { color: var(--warning); }
.health-signal.tone-warning .health-dot { background: var(--warning); }
.health-signal.tone-success { color: var(--success); }
.health-signal.tone-success .health-dot { background: var(--success); animation: pulse 2s infinite; }
.health-signal.tone-muted { color: var(--text-muted); }
.health-signal.tone-muted .health-dot { background: var(--text-muted); }

/* compact 断点（<560px，与 useBreakpoint 一致）：信号行让位，删实例标签 */
@media (max-width: 559px) {
  .task-meta-row .instance-tag {
    display: none;
  }
}
.instance-tag {
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--brand-bg);
  color: var(--brand-primary);
  line-height: 14px;
  max-width: 80px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* ── 工作=任务：分类 chip / 到期筛选（docs/学习muse/03-架构方案.md §1.2） ── */
.work-filters {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 0 var(--space-1);
}

.filter-row {
  display: flex;
  gap: 6px;
  overflow-x: auto;
  scrollbar-width: none;
}

.filter-row::-webkit-scrollbar {
  display: none;
}

.chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  /* iOS 标准按钮：矩形 + 小圆角，44px 触摸热区（过滤类按钮统一规范） */
  padding: 0 12px;
  border-radius: var(--radius-md);
  border: 1px solid var(--border);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-sm);
  font-weight: 500;
  cursor: pointer;
  min-height: 44px;
}

.chip.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: 600;
}

.chip.subtle {
  font-size: var(--text-2xs);
  padding: 0 10px;
  min-height: 44px;
}

.chip-count {
  font-size: var(--text-xs);
  font-family: var(--font-mono);
  opacity: 0.75;
}

/* 分组标题：只在"全部"视图出现，选中某个分组时 chip 已经说明看的是哪组。 */
.group-label {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: var(--space-2) var(--space-1) 0;
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-tertiary);
}

.type-tag {
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-subtle);
  color: var(--text-secondary);
  line-height: 14px;
  flex-shrink: 0;
}

.due-tag {
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  line-height: 14px;
  flex-shrink: 0;
  font-family: var(--font-mono);
}

.due-tag.overdue {
  background: rgba(220, 38, 38, 0.12);
  color: #dc2626;
}

.due-tag.today {
  background: rgba(234, 88, 12, 0.12);
  color: #ea580c;
}

.due-tag.later {
  background: var(--bg-subtle);
  color: var(--text-secondary);
}

.assignee-tag {
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--brand-bg);
  color: var(--brand-primary);
  line-height: 14px;
  flex-shrink: 0;
}

.instance-tag.sm {  font-size: 9px;
  padding: 0px 4px;
}
.meta-muted {
  font-size: var(--text-2xs);
  color: var(--text-muted);
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.meta-muted .meta-icon {
  font-size: var(--text-xs);
}
.meta-muted.time {
  font-size: var(--text-xs);
}
.chevron {
  font-size: var(--text-lg);
  color: var(--text-muted);
  flex-shrink: 0;
  opacity: 0.5;
}

.blocked-strip {
  margin-top: 8px;
}
.strip-header {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 6px;
  padding: 0 2px;
}
.blocked-card {
  border-color: color-mix(in srgb, var(--warning) 20%, var(--border));
}

/* ── Session List ── */
.session-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.session-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  background: var(--bg-elevated);
  border: 1px solid var(--border);
  border-radius: 8px;
  cursor: pointer;
  transition: background 120ms;
  /* 同 .task-card.compact：长按文本会被 Android 的文本选择菜单抢走，
     会话的长按菜单（⏹ 停止会话 / 归档）就弹不出来。 */
  -webkit-user-select: none;
  user-select: none;
  -webkit-touch-callout: none;
}
.session-item:active {
  background: var(--bg-subtle);
}
.status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--text-muted);
}
.status-dot.active,
.status-dot.streaming {
  background: var(--success);
  animation: pulse 2s infinite;
}
.status-dot.idle { background: var(--brand-primary); }
.status-dot.error { background: var(--danger); }

.session-body {
  flex: 1;
  min-width: 0;
}
.session-title {
  font-size: var(--text-smd);
  font-weight: 500;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  line-height: 18px;
}
.session-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
}

/* ── Empty State ── */
.empty-inline {
  padding: 16px 10px;
  text-align: center;
}
.empty-text {
  font-size: var(--text-sm);
  color: var(--text-muted);
}

/* ── Completed Section ── */
.completed-section .section-header {
  cursor: pointer;
}
.expand-icon {
  font-size: var(--text-lg);
  color: var(--text-muted);
  transition: transform 200ms;
}
.expand-icon.open {
  transform: rotate(90deg);
}
.completed-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.completed-card {
  opacity: 0.7;
  padding: 6px 10px;
}
.completed-card .task-body {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
/* 终态标签（已完成 / 失败 / 已取消）——
   失败与取消**必须**看得见：它们原来连卡片都不渲染（见 finishedTasks）。 */
.task-status-tag {
  flex: none;
  margin-left: 6px;
  padding: 1px 6px;
  border-radius: 999px;
  font-size: var(--text-2xs);
  border: 1px solid var(--border);
  color: var(--text-muted);
  background: var(--bg-subtle);
}
.task-status-tag.tone-failed {
  color: var(--danger);
  border-color: color-mix(in srgb, var(--danger) 40%, var(--border));
}
.task-status-tag.tone-cancelled {
  color: var(--text-muted);
}

/* ── Voice Bar：按需展开的停靠 footer（非 fixed）── */
.voice-bar-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 2px 2px 6px;
  font-size: var(--text-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
}
.voice-bar-head button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border: none;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.voice-bar-head .material-symbols-outlined { font-size: 20px; }
.voice-bar {
  flex: 0 0 auto;
  padding: 6px 12px;
  padding-bottom: calc(6px + var(--app-safe-bottom));
  background: var(--bg-card);
  border-top: 1px solid var(--border);
  /* 滚动联动：随 tabbar 一起下移（--bottom-chrome-hide 由 AppLayout 下发），
     跟手阶段纯 transform 不动布局。 */
  will-change: transform;
  transform: translate3d(0, var(--bottom-chrome-hide, 0px), 0);
}

/* 滚动吸附阶段的过渡（跟手 1:1 时无过渡） */
.voice-bar.snapping {
  transition:
    transform var(--duration-chrome) var(--ease-chrome),
    margin-bottom var(--duration-chrome) var(--ease-chrome);
}

/* 吸附落定为全隐：槽位让给滚动区（离散切换，与吸附动画同步过渡） */
.voice-bar.chrome-hidden {
  margin-bottom: calc(-1 * var(--bottom-chrome-inset, 0px));
}
.voice-input-wrap {
  display: flex;
  align-items: center;
  gap: 8px;
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: 20px;
  padding: 4px 6px 4px 14px;
}
.voice-textarea {
  flex: 1;
  border: none;
  background: transparent;
  font-size: var(--text-smd);
  color: var(--text-primary);
  resize: none;
  outline: none;
  font-family: inherit;
  line-height: 20px;
  max-height: 60px;
  padding: 4px 0;
}
.voice-textarea::placeholder {
  color: var(--text-muted);
}
.voice-btn,
.send-btn {
  width: 32px;
  height: 32px;
  border-radius: 50%;
  border: none;
  font-size: var(--text-lg);
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  flex-shrink: 0;
  transition: transform 100ms;
}
.voice-btn {
  background: var(--bg-elevated);
  color: var(--text-secondary);
}
.voice-btn.recording {
  background: var(--danger);
  color: var(--text-inverse);
  animation: pulse 1s infinite;
}
.send-btn {
  background: var(--brand-primary);
  color: var(--text-inverse);
}
.send-btn:active,
.voice-btn:active {
  transform: scale(0.9);
}

/* ── Recording indicator ── */
.recording-indicator {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-2) var(--space-1);
  font-size: var(--text-xs);
  color: var(--danger);
}
.rec-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--danger);
  animation: pulse 1s infinite;
}
.rec-bars {
  display: flex;
  align-items: center;
  gap: 2px;
  height: 14px;
}
.rec-bars i {
  display: block;
  width: 2px;
  height: 4px;
  background: var(--danger);
  border-radius: 1px;
  animation: wave 0.8s ease-in-out infinite;
}
.rec-bars i:nth-child(2) { animation-delay: 0.1s; }
.rec-bars i:nth-child(3) { animation-delay: 0.2s; }
.rec-bars i:nth-child(4) { animation-delay: 0.3s; }
.rec-bars i:nth-child(5) { animation-delay: 0.4s; }
@keyframes wave {
  0%, 100% { height: 4px; }
  50% { height: 14px; }
}
.rec-label { font-weight: var(--font-weight-medium); }
.stt-error {
  font-size: var(--text-xs);
  color: var(--danger);
  padding: 0 var(--space-2) var(--space-1);
}

/* 表单 / footer 样式（被 BottomSheet 内 slot 消费；已删自绘 modal-* 系列样式） */
.form-group {
  margin-bottom: 12px;
}
.form-group label {
  display: block;
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 4px;
}
.form-group input,
.form-group textarea,
.form-group select {
  width: 100%;
  padding: 10px;
  font-size: var(--text-base);
  background: var(--bg-subtle);
  color: var(--text-primary);
  border: 1px solid transparent;
  border-radius: 8px;
  box-sizing: border-box;
  font-family: inherit;
}
.form-group input:focus,
.form-group textarea:focus,
.form-group select:focus {
  border-color: var(--brand-primary);
  outline: none;
}
.form-row {
  display: flex;
  gap: 12px;
}
.form-group.half {
  flex: 1;
}
.btn {
  flex: 1;
  padding: 10px;
  font-size: var(--text-base);
  font-weight: 600;
  border: none;
  border-radius: 10px;
  cursor: pointer;
}
.btn.cancel {
  background: var(--bg-subtle);
  color: var(--text-primary);
}
.btn.primary {
  background: var(--brand-primary);
  color: var(--text-inverse);
}
.btn.primary:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* ── Context menu ── */
.context-actions {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.ctx-btn {
  width: 100%;
  padding: var(--space-3);
  font-size: var(--text-base);
  font-weight: var(--font-weight-medium);
  text-align: left;
  background: var(--bg-subtle);
  color: var(--text-primary);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.ctx-btn:active {
  background: var(--bg-elevated);
}
.ctx-btn.danger {
  color: var(--danger);
  border-color: var(--danger-bg);
}
/* 移效（移交）表单：BottomSheet 里的两个目标输入 + 提交。 */
.transfer-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-2) 0;
}
.transfer-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--text-sm);
  color: var(--text-secondary);
}
.transfer-field input {
  width: 100%;
  padding: var(--space-2) var(--space-3);
  font-size: var(--text-base);
  color: var(--text-primary);
  background: var(--bg-elevated);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
}
.transfer-hint {
  margin: 0;
  font-size: var(--text-xs);
  color: var(--text-secondary);
}
.ctx-btn.primary {
  background: var(--primary-bg, var(--bg-elevated));
  color: var(--text-primary);
  text-align: center;
}
/* 只给读屏/自动化看的文字节点。见模板里那段注释：aria-label 在
   aria-pressed 按钮上会被 Android 桥接丢掉，必须有一个真实的文字子节点。
   规则与 BottomNav/MessagesHubView/PromptOptimizeField 保持一致。 */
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

/* 二次展开（2026-12-23 第一波极简） */
.work-filter-toggle-row {
  display: flex;
  padding: 0 var(--space-1) var(--space-2);
}

.filter-toggle,
.acc-more-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-height: 44px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
}

.filter-toggle .material-symbols-outlined,
.acc-more-toggle .material-symbols-outlined {
  font-size: var(--text-xl);
}

.filter-active-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--brand-primary);
}

.acc-more {
  margin: 0 0 var(--space-3);
}

.acc-more-toggle {
  width: 100%;
  justify-content: flex-start;
}

.acc-more-title {
  flex: 1;
  min-width: 0;
  text-align: left;
  font-size: var(--text-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.acc-more-chevron {
  color: var(--text-muted);
  transition: transform var(--duration-fast) var(--ease-out);
}

.acc-more-chevron.open {
  transform: rotate(90deg);
}

.acc-more-body {
  margin-top: var(--space-2);
}
</style>
