<!--
  TaskDetailView — Codex-style compact detail with operation buttons
-->
<template>
  <div class="task-detail">
    <!-- Header: priority + title + status on one line -->
    <div class="header">
      <span class="priority-chip" :class="task?.priority">
        {{ priorityText(task?.priority) }}
      </span>
      <h1 class="title">{{ task?.title || (loadError ? '任务不可用' : '加载中...') }}</h1>
      <span class="status-chip" :class="task?.status">
        {{ statusText(task?.status) }}
      </span>
    </div>

    <!-- 加载失败必须看得见。少了这一块，失败会伪装成一个正常的任务页。 -->
    <p v-if="loadError" class="load-error" role="alert">{{ loadError }}</p>

    <!-- Description -->
    <p v-if="task?.description" class="desc">{{ task.description }}</p>

    <!-- Stats strip -->
    <div v-if="task" class="stats-strip">
      <div class="stat">
        <span class="stat-icon">💬</span>
        <span class="stat-val">{{ task?.sessionCount || 0 }}</span>
        <span class="stat-lbl">会话</span>
      </div>
      <div class="stat">
        <span class="stat-icon">📅</span>
        <span class="stat-val">{{ formatDate(task?.createdAt) }}</span>
        <span class="stat-lbl">创建</span>
      </div>
      <div v-if="task?.workstreamId" class="stat">
        <span class="stat-icon">💻</span>
        <span class="stat-val">{{ task?.workstreamId?.slice(0, 8) }}</span>
        <span class="stat-lbl">实例</span>
      </div>
    </div>

    <!-- Action Bar -->
    <!-- 整条都用 v-if="task" 兜住：task 为 null 时 task?.status 的比较结果
         （undefined !== 'active'）为真，按钮会渲染出来却什么都不做。
         失败态由上面的 loadError 承担，这里不该再摆一排假控件。 -->
    <div v-if="task" class="action-bar">
      <button
        v-if="task?.status !== 'active'"
        class="action-btn resume"
        @click="updateStatus('active')"
      >
        ▶ 恢复
      </button>
      <button
        v-if="task?.status === 'active'"
        class="action-btn pause"
        @click="updateStatus('blocked')"
      >
        ⏸ 暂停
      </button>
      <button
        v-if="task?.status !== 'completed'"
        class="action-btn complete"
        @click="updateStatus('completed')"
      >
        ✅ 完成
      </button>
      <button class="action-btn attach" @click="showAttachModal = true">
        📎 附加
      </button>
      <button class="action-btn delete" @click="confirmDelete">
        🗑
      </button>
    </div>

    <TaskCollaborationPanel v-if="task?.id" :task-id="task.id" />

    <TaskSessionPanel
      v-if="task"
      :current="bundle.current"
      :historical="bundle.historical"
      :local-only="bundle.localOnly"
      :usage="bundle.usageTotals"
      @open="openRow = $event"
      @attach="showAttachModal = true"
    />
    <TaskSessionSheet :task-id="task?.id || ''" :row="openRow" @close="openRow = null" />

    <!-- Attach Modal -->
    <BottomSheet
      :model-value="showAttachModal"
      title="附加会话"
      close-on-overlay
      @update:model-value="(v) => { showAttachModal = v }"
    >
      <div class="form-group">
        <label>会话 ID *</label>
        <input v-model="newSession.sessionId" type="text" placeholder="ses_..." />
      </div>
      <div class="form-group">
        <label>实例 ID *</label>
        <input v-model="newSession.instanceId" type="text" placeholder="local-dev" />
      </div>
      <div class="form-group">
        <label>角色</label>
        <select v-model="newSession.role">
          <option value="primary">主要</option>
          <option value="supporting">支持</option>
          <option value="exploratory">探索</option>
        </select>
      </div>
      <template #footer>
        <button class="btn cancel" @click="showAttachModal = false">取消</button>
        <button
          class="btn primary"
          :disabled="!newSession.sessionId || !newSession.instanceId"
          @click="handleAttach"
        >附加</button>
      </template>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { api, type Task, type TaskSessionBundle, type TaskSessionBundleRow } from '../../api/client'
import { useConfirm } from '../../composables/useConfirm'
import { useToast } from '../../composables/useToast'
import { markListDirty } from '../../composables/list-scene-store'
import BottomSheet from '../../components/base/BottomSheet.vue'
import TaskSessionPanel from './TaskSessionPanel.vue'
import TaskSessionSheet from './TaskSessionSheet.vue'
import TaskCollaborationPanel from './TaskCollaborationPanel.vue'

const router = useRouter()
const route = useRoute()
const { confirm } = useConfirm()
const toast = useToast()

const task = ref<Task | null>(null)
// loadError 必须与 task 分开，不能靠 task === null 兼表「加载中」和「加载失败」。
//
// 实测（2026-10-03 真机，GET /api/tasks/:id 返回 404）：原来这两种情况渲染
// **完全一样** —— 标题都是「加载中...」，统计条都是 0 / 「-」。
// 更糟的是 v-if="task?.status !== 'active'" 在 task 为 null 时求值为 true
// （undefined !== 'active'），于是 ▶恢复 / ✅完成 连同无条件的 📎附加 / 🗑
// 四个按钮照常渲染；点下去却被 confirmDelete / updateStatus 开头的
// if (!task.value) return 静默吞掉。
//
// 结果是：一条**不存在**的任务，呈现为一个看起来完全正常、按钮齐全、
// 但按什么都没反应的详情页。对照 /gateway/:nodeId 加载失败会明确显示
// 「加载网关信息失败」——所以这是这一处漏了，不是全局约定。
const loadError = ref('')
const bundle = ref<TaskSessionBundle>({
  current: [],
  historical: [],
  localOnly: [],
  usageTotals: { input: 0, output: 0, cache: null },
})
const showAttachModal = ref(false)
const openRow = ref<TaskSessionBundleRow | null>(null)
const newSession = ref({ sessionId: '', instanceId: '', role: 'primary' })

async function loadBundle(taskId: string) {
  try {
    bundle.value = await api.getTaskSessionBundle(taskId)
  } catch (e) {
    console.error('Failed to load session bundle:', e)
    const sessions = await api.getTaskSessions(taskId)
    bundle.value = {
      current: [],
      historical: [],
      localOnly: sessions.map((s) => ({
        id: s.sessionId,
        title: s.sessionId,
        lane: 'local' as const,
        agentSessionId: s.sessionId,
        instanceId: s.instanceId,
        role: s.role,
        tokensIn: 0,
        tokensOut: 0,
        tokensCache: null,
      })),
      usageTotals: { input: 0, output: 0, cache: null },
    }
  }
}

async function loadTask() {
  const taskId = route.params.id as string
  loadError.value = ''
  // 原来这里是 `if (!taskId) return` —— 早退后没有任何状态变化，标题会永远
  // 停在「加载中...」，和「加载失败」长得一模一样。缺 id 也是一种要说出口的状态。
  if (!taskId) {
    task.value = null
    loadError.value = '缺少任务 ID'
    return
  }
  try {
    task.value = await api.getTask(taskId)
    await loadBundle(taskId)
  } catch (e) {
    console.error('Failed to load task:', e)
    task.value = null
    // 404 与其它失败对用户是两件事：一个是「没了」，一个是「再试试」。
    // 不区分就会把网络抖动也说成任务被删，反过来也一样误导。
    const status = (e as { status?: number })?.status
    loadError.value = status === 404 ? '任务不存在或已被删除' : '任务加载失败，请重试'
  }
}

onMounted(loadTask)
watch(() => route.params.id, loadTask)

async function updateStatus(status: string) {
  if (!task.value) return
  const old = task.value.status
  task.value.status = status as Task['status']
  try {
    await api.updateTask(task.value.id, { status })
    // 列表页 TasksView 在 KeepAlive 名单里，返回时不会重新 onMounted。
    // 状态是列表直接展示的列，不登记脏标记就会看到旧状态。
    markListDirty('tasks')
  } catch (e) {
    task.value.status = old
    console.error('Failed to update status:', e)
    toast.error('状态更新失败，请重试')
  }
}

async function confirmDelete() {
  if (!task.value || !(await confirm({ title: '删除任务', message: `确定删除任务「${task.value.title}」？此操作不可撤销。`, confirmText: '删除', danger: true }))) return
  const deleted = task.value
  try {
    await api.deleteTask(deleted.id)
    // 必须在 push 之前登记：push 之后列表页立刻被激活，
    // 顺序反了 consumeListDirty 会读到还没置位的状态。
    markListDirty('tasks')
    router.push('/tasks')
  } catch (e) {
    console.error('Failed to delete task:', e)
    toast.error('删除失败，请重试')
  }
}

async function handleAttach() {
  if (!task.value || !newSession.value.sessionId || !newSession.value.instanceId) return
  try {
    await api.attachSession(
      task.value.id,
      newSession.value.instanceId,
      newSession.value.sessionId,
      newSession.value.role,
    )
    await loadBundle(task.value.id)
    newSession.value = { sessionId: '', instanceId: '', role: 'primary' }
    showAttachModal.value = false
    markListDirty('tasks')
  } catch (e) {
    console.error('Failed to attach session:', e)
  }
}

function priorityText(p?: string): string {
  return { high: '高', medium: '中', low: '低' }[p ?? ''] ?? ''
}

function statusText(s?: string): string {
  return { active: '进行中', blocked: '已阻塞', completed: '已完成', cancelled: '已取消', failed: '失败' }[s ?? ''] ?? s ?? ''
}

function formatDate(d?: string): string {
  if (!d) return '-'
  return new Date(d).toLocaleDateString('zh-CN', { month: 'short', day: 'numeric' })
}
</script>

<style scoped>
.task-detail {
  min-height: 100%;
  background: var(--bg-base);
  padding: 12px var(--space-3);
  padding-bottom: 80px;
}

/* ── Header ── */
.header {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 8px;
}
.priority-chip {
  font-size: var(--text-xs);
  font-weight: 700;
  padding: 2px 8px;
  border-radius: 4px;
  text-transform: uppercase;
  letter-spacing: 0.3px;
}
.priority-chip.high { background: var(--danger-bg); color: var(--danger); }
.priority-chip.medium { background: var(--warning-bg); color: var(--warning); }
.priority-chip.low { background: var(--success-bg); color: var(--success); }

.title {
  font-size: 17px;
  font-weight: 700;
  color: var(--text-primary);
  margin: 0;
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.status-chip {
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 2px 8px;
  border-radius: 999px;
}
.status-chip.active { background: var(--success-bg); color: var(--success); }
.status-chip.blocked { background: var(--warning-bg); color: var(--warning); }
.status-chip.completed { background: var(--brand-bg); color: var(--brand-primary); }
.status-chip.cancelled { background: var(--surface-2); color: var(--text-secondary); }
.status-chip.failed { background: var(--danger-bg); color: var(--danger); }

.desc {
  font-size: var(--text-smd);
  color: var(--text-secondary);
  margin: 0 0 12px;
  line-height: 1.5;
}

.load-error {
  font-size: var(--text-smd);
  color: var(--danger, #d93025);
  background: var(--danger-bg, rgba(217, 48, 37, 0.08));
  border-radius: var(--radius-sm, 6px);
  padding: 10px 12px;
  margin: 0 0 12px;
  line-height: 1.5;
}

/* ── Stats Strip ── */
.stats-strip {
  display: flex;
  gap: 4px;
  margin-bottom: 12px;
  background: var(--bg-elevated);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 8px 4px;
}
.stat {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
}
.stat-icon { font-size: var(--text-base); }
.stat-val {
  font-size: var(--text-smd);
  font-weight: 700;
  color: var(--text-primary);
}
.stat-lbl {
  font-size: var(--text-xs);
  color: var(--text-muted);
}

/* ── Action Bar ── */
.action-bar {
  display: flex;
  gap: 6px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}
.action-btn {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 12px;
  font-size: var(--text-sm);
  font-weight: 600;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--bg-elevated);
  color: var(--text-primary);
  cursor: pointer;
  transition: background 120ms;
}
.action-btn:active {
  background: var(--bg-subtle);
}
.action-btn.resume { border-color: var(--success); color: var(--success); }
.action-btn.complete { border-color: var(--brand-primary); color: var(--brand-primary); }
.action-btn.delete {
  border-color: transparent;
  background: transparent;
  color: var(--text-muted);
  padding: 6px 8px;
}

/* ── Sessions ── */
.sessions-section {
  background: var(--bg-elevated);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 12px;
}
.section-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}
.section-header h3 {
  font-size: var(--text-base);
  font-weight: 600;
  color: var(--text-primary);
  margin: 0;
  display: flex;
  align-items: center;
  gap: 6px;
}
.badge {
  font-size: var(--text-xs);
  font-weight: 700;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--bg-subtle);
  color: var(--text-secondary);
}
.link-btn {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--brand-primary);
  background: none;
  border: none;
  cursor: pointer;
}
.session-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.session-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px;
  border-radius: 6px;
  cursor: pointer;
  transition: background 120ms;
}
.session-row:active { background: var(--bg-subtle); }
.status-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--brand-primary);
  flex-shrink: 0;
}
.session-info { flex: 1; min-width: 0; }
.session-id {
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-primary);
  font-family: var(--font-mono);
}
.session-tags {
  display: flex;
  gap: 4px;
  margin-top: 2px;
}
.tag {
  font-size: 9px;
  padding: 1px 5px;
  border-radius: 3px;
  background: var(--bg-subtle);
  color: var(--text-muted);
}
.chevron {
  font-size: var(--text-base);
  color: var(--text-muted);
  opacity: 0.5;
}
.empty-sessions {
  text-align: center;
  padding: 24px 0;
}
.empty-text {
  font-size: var(--text-sm);
  color: var(--text-muted);
}

/* 表单 / footer 样式（被 BottomSheet 内 slot 消费；自绘 modal-* 已删） */
.form-group {
  margin-bottom: 10px;
}
.form-group label {
  display: block;
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 4px;
}
.form-group input,
.form-group select {
  width: 100%;
  padding: 10px;
  font-size: var(--text-base);
  background: var(--bg-subtle);
  color: var(--text-primary);
  border: 1px solid transparent;
  border-radius: 8px;
  box-sizing: border-box;
}
.form-group input:focus,
.form-group select:focus {
  border-color: var(--brand-primary);
  outline: none;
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
.btn.cancel { background: var(--bg-subtle); color: var(--text-primary); }
.btn.primary { background: var(--brand-primary); color: var(--text-inverse); }
.btn.primary:disabled { opacity: 0.4; cursor: not-allowed; }
</style>
