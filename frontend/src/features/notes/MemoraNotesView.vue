<!--
  MemoraNotesView — 每个用户的「记忆库」视图（2026-12-22）。

  把 memora 里的笔记与记忆挂接到当前用户的笔记体系中：
    · 按结构呈现：笔记本分组 → 笔记（生命周期 / 版本 / 标签 / 来源本机笔记）
    · 全方位的检索定位：关键词 + 标签 + 笔记本 + 生命周期筛选；每条命中带
      定位面包屑（笔记本 › 生命周期 › 标签）；命中可直接定位回来源本机笔记
    · 版本管理：版本历史列表 → 预览历史版本正文 → 恢复到历史版本（新 revision）
    · 记忆分区：记忆条目列表 + 混合语义检索

  数据全部来自 /api/memora/*（pocketd 已按当前登录用户派生的 memora 项目
  隔离），本视图不需要访问本地加密库。
-->
<template>
  <div class="memora-view" data-testid="memora-view">
    <HeaderActionsPortal>
      <button
        class="hdr-action"
        type="button"
        aria-label="刷新记忆库"
        data-testid="memora-refresh"
        :disabled="loadingStructure"
        @click="refreshAll"
      >
        <span class="material-symbols-outlined" aria-hidden="true">refresh</span>
        <span class="sr-only">刷新记忆库</span>
      </button>
    </HeaderActionsPortal>

    <!-- ── 详情模式（同一页内下钻，便于真机返回与自动化断言）──────────── -->
    <template v-if="detailId">
      <div class="detail-head">
        <button class="btn-ghost" type="button" data-testid="memora-detail-back" @click="closeDetail">
          <span class="material-symbols-outlined" aria-hidden="true">arrow_back</span>
          {{ t('memoraNotes.action.back') }}
        </button>
        <span class="detail-tag">memora</span>
      </div>

      <div v-if="detailLoading" class="state" data-testid="memora-detail-loading">
        <Skeleton :count="3" />
      </div>
      <p v-else-if="detailError" class="state error" role="alert" data-testid="memora-detail-error">
        {{ detailError }}
      </p>
      <template v-else-if="shownDetail">
        <h2 class="detail-title" data-testid="memora-detail-title">{{ shownDetail.title || t('memoraNotes.detail.untitled') }}</h2>
        <p class="detail-locate" data-testid="memora-detail-locate">
          {{ t('memoraNotes.detail.locate') }}{{ locatePath(shownDetail) }}
        </p>
        <p class="detail-meta" data-testid="memora-detail-meta">
          <span class="badge">r{{ shownDetail.revision || shownDetail.current_version || 1 }}</span>
          <span class="badge">{{ lifecycleLabel(shownDetail.lifecycle) }}</span>
          <span v-if="shownDetail.updated_at">{{ t('memoraNotes.detail.updated', { time: fmtTime(shownDetail.updated_at) }) }}</span>
        </p>
        <p v-if="visibleTags(shownDetail.tags).length" class="chip-row">
          <span v-for="tg in visibleTags(shownDetail.tags)" :key="tg" class="chip static">#{{ tg }}</span>
        </p>

        <p v-if="historicalPreview" class="history-banner" data-testid="memora-history-preview">
          {{ t('memoraNotes.detail.previewBanner', { rev: historicalPreview.revision }) }}
        </p>
        <div class="detail-content" data-testid="memora-detail-content">{{ shownDetail.plain_text || t('memoraNotes.detail.noContent') }}</div>

        <div class="detail-actions">
          <button
            v-if="shownDetail.source_note_id"
            class="btn"
            type="button"
            data-testid="memora-locate-local"
            @click="locateLocal(shownDetail.source_note_id || '')"
          >
            {{ t('memoraNotes.action.locateLocal') }}
          </button>
          <button class="btn" type="button" data-testid="memora-toggle-history" @click="toggleHistory">
            {{ t('memoraNotes.action.history') }}
          </button>
        </div>

        <section v-if="historyOpen" class="history" data-testid="memora-history">
          <h3 class="section-title">{{ t('memoraNotes.detail.historyTitle') }}（{{ history.length }}）</h3>
          <p v-if="historyLoading" class="state">{{ t('memoraNotes.detail.historyLoading') }}</p>
          <p v-else-if="historyError" class="state error" role="alert">{{ historyError }}</p>
          <p v-else-if="history.length === 0" class="state">{{ t('memoraNotes.detail.historyEmpty') }}</p>
          <template v-else>
            <button
              v-for="rev in history"
              :key="rev.revision"
              type="button"
              class="history-item"
              :class="{ active: historicalPreview?.revision === rev.revision }"
              :data-testid="`memora-history-rev-${rev.revision}`"
              @click="previewRevision(rev)"
            >
              <span class="history-rev">r{{ rev.revision }}</span>
              <span class="history-main">
                <span class="history-title">{{ rev.title || detail?.title || t('memoraNotes.detail.untitled') }}</span>
                <span class="history-meta">
                  {{ rev.change_type || 'update' }}
                  <template v-if="rev.changed_at"> · {{ fmtTime(rev.changed_at) }}</template>
                  <template v-if="rev.change_reason"> · {{ rev.change_reason }}</template>
                </span>
              </span>
              <span class="history-chevron material-symbols-outlined" aria-hidden="true">chevron_right</span>
            </button>
            <button
              v-if="canRestorePreview"
              class="btn primary restore-btn"
              type="button"
              data-testid="memora-restore-btn"
              :disabled="restoring"
              @click="onRestoreClick"
            >
              {{ restoreConfirm
                ? t('memoraNotes.action.confirmRestore', { rev: historicalPreview?.revision })
                : t('memoraNotes.action.restore') }}
            </button>
          </template>
        </section>
      </template>
    </template>

    <!-- ── 列表模式 ────────────────────────────────────────────────────── -->
    <template v-else>
      <div class="tabs" role="tablist">
        <button
          class="tab"
          :class="{ active: tab === 'notes' }"
          type="button"
          role="tab"
          :aria-selected="tab === 'notes'"
          data-testid="memora-tab-notes"
          @click="switchTab('notes')"
        >{{ t('memoraNotes.tabs.notes') }}</button>
        <button
          class="tab"
          :class="{ active: tab === 'memories' }"
          type="button"
          role="tab"
          :aria-selected="tab === 'memories'"
          data-testid="memora-tab-memories"
          @click="switchTab('memories')"
        >{{ t('memoraNotes.tabs.memories') }}</button>
      </div>

      <!-- 笔记分区 -->
      <template v-if="tab === 'notes'">
        <form class="search-row" @submit.prevent="submitNoteSearch">
          <input
            v-model="q"
            class="search-input"
            type="search"
            enterkeyhint="search"
            :placeholder="t('memoraNotes.searchPlaceholder')"
            :aria-label="t('memoraNotes.searchPlaceholder')"
            data-testid="memora-note-search-input"
          />
          <button class="btn primary" type="submit" data-testid="memora-note-search-btn">
            {{ t('memoraNotes.action.search') }}
          </button>
        </form>

        <div class="chip-row" data-testid="memora-lifecycle-filters">
          <button
            v-for="lc in LIFECYCLES"
            :key="lc"
            class="chip"
            :class="{ active: lifecycleFilter === lc }"
            type="button"
            :data-testid="`memora-lifecycle-${lc}`"
            @click="setLifecycle(lc)"
          >{{ lifecycleLabel(lc) }}</button>
        </div>

        <div v-if="!searchMode && structure" class="chip-row scroll-x" data-testid="memora-notebook-filters">
          <button
            class="chip"
            :class="{ active: kbFilter === ALL }"
            type="button"
            data-testid="memora-kb-all"
            @click="setKb(ALL)"
          >{{ t('memoraNotes.filter.all') }}</button>
          <button
            v-for="g in (structure.groups || [])"
            :key="g.id || 'ungrouped'"
            class="chip"
            :class="{ active: kbFilter === g.id }"
            type="button"
            :data-testid="`memora-kb-${g.id || 'ungrouped'}`"
            @click="setKb(g.id)"
          >{{ g.name }} · {{ g.count }}</button>
        </div>

        <div v-if="structure && structure.tags && structure.tags.length" class="chip-row scroll-x" data-testid="memora-tag-filters">
          <button
            class="chip"
            :class="{ active: tagFilter === '' }"
            type="button"
            data-testid="memora-tag-all"
            @click="setTag('')"
          >{{ t('memoraNotes.filter.all') }}</button>
          <button
            v-for="tg in structure.tags"
            :key="tg.tag"
            class="chip"
            :class="{ active: tagFilter === tg.tag }"
            type="button"
            :data-testid="`memora-tag-${tg.tag}`"
            @click="setTag(tg.tag)"
          ># {{ tg.tag }} · {{ tg.count }}</button>
        </div>

        <p v-if="structure && !structureError" class="overview" data-testid="memora-stats">
          <span>{{ t('memoraNotes.stats.total', { count: structure.stats?.total ?? structure.total }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.active', { count: structure.stats?.active ?? 0 }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.archived', { count: structure.stats?.archived ?? 0 }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.notebooks', { count: structure.stats?.notebooks ?? 0 }) }}</span>
        </p>

        <p v-if="structureError" class="state error" role="alert" data-testid="memora-structure-error">
          {{ structureError }}
          <button class="btn" type="button" @click="loadStructure">{{ t('memoraNotes.action.retry') }}</button>
        </p>

        <div v-if="loadingStructure" class="state" data-testid="memora-loading">
          <Skeleton :count="3" />
        </div>

        <template v-else-if="searchMode">
          <div class="section-head">
            <p class="overview" data-testid="memora-search-count">
              {{ t('memoraNotes.search.results', { count: searchResults.length }) }}
            </p>
            <button class="btn-ghost" type="button" data-testid="memora-clear-search" @click="clearSearch">
              {{ t('memoraNotes.action.clearSearch') }}
            </button>
          </div>
          <p v-if="searchLoading" class="state">{{ t('memoraNotes.searching') }}</p>
          <p v-else-if="searchError" class="state error" role="alert">{{ searchError }}</p>
          <EmptyState
            v-else-if="filteredSearchResults.length === 0"
            icon="🔍"
            :title="t('memoraNotes.search.empty')"
            :hint="t('memoraNotes.search.emptyHint')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-search-results">
            <li v-for="n in filteredSearchResults" :key="n.id">
              <button class="note-row" type="button" :data-testid="`memora-note-${n.id}`" @click="openNote(n)">
                <span class="note-top">
                  <span class="note-title">{{ n.title || t('memoraNotes.detail.untitled') }}</span>
                  <span class="badge">r{{ n.current_version || 1 }}</span>
                </span>
                <span class="note-locate">{{ locatePath(n) }}</span>
                <span class="note-meta">
                  <span class="badge" :class="n.lifecycle || 'active'">{{ lifecycleLabel(n.lifecycle) }}</span>
                  <span v-if="n.updated_at">{{ fmtTime(n.updated_at) }}</span>
                  <span v-if="n.source_note_id" class="badge local">{{ t('memoraNotes.source.local') }}</span>
                </span>
                <span v-if="visibleTags(n.tags).length" class="note-tags">
                  <span v-for="tg in visibleTags(n.tags)" :key="tg" class="tag">#{{ tg }}</span>
                </span>
              </button>
            </li>
          </ul>
        </template>

        <template v-else>
          <EmptyState
            v-if="structure && structure.total === 0"
            icon="🗂️"
            :title="t('memoraNotes.empty.title')"
            :hint="t('memoraNotes.empty.hint')"
            size="sm"
          />
          <EmptyState
            v-else-if="visibleGroups.length === 0"
            icon="🔍"
            :title="t('memoraNotes.search.empty')"
            :hint="t('memoraNotes.search.emptyHint')"
            size="sm"
          />
          <div v-else class="tree" data-testid="memora-structure-tree">
            <section v-for="g in visibleGroups" :key="g.id || 'ungrouped'" class="group">
              <button
                class="group-head"
                type="button"
                :data-testid="`memora-group-${g.id || 'ungrouped'}`"
                @click="toggleGroup(g.id)"
              >
                <span class="material-symbols-outlined" aria-hidden="true">
                  {{ collapsedGroups[g.id] ? 'chevron_right' : 'expand_more' }}
                </span>
                <span class="group-name">{{ g.name }}</span>
                <span class="group-count">{{ g.count }}</span>
                <span class="group-life">
                  {{ t('memoraNotes.stats.active', { count: g.lifecycles?.active ?? 0 }) }}
                  <template v-if="(g.lifecycles?.archived ?? 0) > 0">
                    · {{ t('memoraNotes.stats.archived', { count: g.lifecycles.archived }) }}
                  </template>
                </span>
              </button>
              <div v-if="!collapsedGroups[g.id]" class="group-body">
                <ul class="card-list">
                  <li v-for="n in groupNotes(g)" :key="n.id">
                    <button class="note-row" type="button" :data-testid="`memora-note-${n.id}`" @click="openNote(n)">
                      <span class="note-top">
                        <span class="note-title">{{ n.title || t('memoraNotes.detail.untitled') }}</span>
                        <span class="badge">r{{ n.current_version || 1 }}</span>
                      </span>
                      <span class="note-locate">{{ locatePath(n) }}</span>
                      <span class="note-meta">
                        <span class="badge" :class="n.lifecycle || 'active'">{{ lifecycleLabel(n.lifecycle) }}</span>
                        <span v-if="n.updated_at">{{ fmtTime(n.updated_at) }}</span>
                        <span v-if="n.source_note_id" class="badge local">{{ t('memoraNotes.source.local') }}</span>
                      </span>
                      <span v-if="visibleTags(n.tags).length" class="note-tags">
                        <span v-for="tg in visibleTags(n.tags)" :key="tg" class="tag">#{{ tg }}</span>
                      </span>
                    </button>
                  </li>
                </ul>
              </div>
            </section>
          </div>
        </template>
      </template>

      <!-- 记忆分区 -->
      <template v-else>
        <form class="search-row" @submit.prevent="submitMemorySearch">
          <input
            v-model="memoryQuery"
            class="search-input"
            type="search"
            enterkeyhint="search"
            :placeholder="t('memoraNotes.memorySearchPlaceholder')"
            :aria-label="t('memoraNotes.memorySearchPlaceholder')"
            data-testid="memora-memory-search-input"
          />
          <button class="btn primary" type="submit" data-testid="memora-memory-search-btn">
            {{ t('memoraNotes.action.search') }}
          </button>
        </form>

        <template v-if="memorySearchMode">
          <div class="section-head">
            <p class="overview" data-testid="memora-memory-search-count">
              {{ t('memoraNotes.memories.hits', { count: memoryHits.length }) }}
            </p>
            <button class="btn-ghost" type="button" data-testid="memora-memory-clear-search" @click="clearMemorySearch">
              {{ t('memoraNotes.action.clearSearch') }}
            </button>
          </div>
          <p v-if="memorySearching" class="state">{{ t('memoraNotes.searching') }}</p>
          <p v-else-if="memorySearchError" class="state error" role="alert">{{ memorySearchError }}</p>
          <EmptyState
            v-else-if="memoryHits.length === 0"
            icon="🔍"
            :title="t('memoraNotes.memories.noHits')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-memory-hits">
            <li v-for="hit in memoryHits" :key="hit.id">
              <button class="memory-card" type="button" @click="toggleMemoryExpand('hit:' + hit.id)">
                <span class="memory-content" :class="{ expanded: expandedMemory === 'hit:' + hit.id }">{{ hit.memory }}</span>
                <span class="note-meta">
                  <span class="badge">score {{ fmtScore(hit.final_score ?? hit.score) }}</span>
                </span>
              </button>
            </li>
          </ul>
        </template>

        <template v-else>
          <p v-if="memoriesLoaded" class="overview" data-testid="memora-memories-stats">
            {{ t('memoraNotes.stats.memories', { count: memoriesTotal }) }}
          </p>
          <p v-if="memoriesError" class="state error" role="alert" data-testid="memora-memories-error">
            {{ memoriesError }}
            <button class="btn" type="button" @click="loadMemories()">{{ t('memoraNotes.action.retry') }}</button>
          </p>
          <div v-if="memoriesLoading && memories.length === 0" class="state">
            <Skeleton :count="3" />
          </div>
          <EmptyState
            v-else-if="memoriesLoaded && memories.length === 0"
            icon="🧠"
            :title="t('memoraNotes.memories.empty')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-memories-list">
            <li v-for="m in memories" :key="m.id">
              <button class="memory-card" type="button" @click="toggleMemoryExpand(m.id)">
                <span class="memory-top">
                  <span class="note-title">{{ m.title || memoryTitle(m) }}</span>
                  <span v-if="m.source" class="badge">{{ m.source }}</span>
                </span>
                <span class="memory-content" :class="{ expanded: expandedMemory === m.id }">{{ m.content }}</span>
                <span class="note-meta">
                  <span v-if="m.created_at">{{ fmtTime(m.created_at) }}</span>
                  <span v-if="m.layer">{{ m.layer }}</span>
                </span>
                <span v-if="visibleTags(m.tags).length" class="note-tags">
                  <span v-for="tg in visibleTags(m.tags)" :key="tg" class="tag">#{{ tg }}</span>
                </span>
              </button>
            </li>
          </ul>
          <button
            v-if="memoriesHasMore"
            class="btn load-more"
            type="button"
            data-testid="memora-memories-more"
            :disabled="memoriesLoading"
            @click="loadMoreMemories"
          >{{ t('memoraNotes.memories.loadMore') }}</button>
        </template>
      </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import HeaderActionsPortal from '../../components/layout/HeaderActionsPortal.vue'
import { EmptyState, Skeleton } from '../../components'
import { useToast } from '../../composables/useToast'
import { useApiError } from '../../composables/useApiError'
import {
  memoraNotesApi,
  type MemoraHistory,
  type MemoraMemoryHit,
  type MemoraMemoryItem,
  type MemoraNoteDetail,
  type MemoraNoteItem,
  type MemoraRevision,
  type MemoraStructure,
} from '../../api/memora-notes'

defineOptions({ name: 'MemoraNotesView' })

const { t } = useI18n()
const router = useRouter()
const toast = useToast()
const apiError = useApiError()

const ALL = '__all__'
const LIFECYCLES = ['all', 'active', 'archived', 'trash'] as const
type LifecycleFilter = (typeof LIFECYCLES)[number]

const tab = ref<'notes' | 'memories'>('notes')

// ── 笔记：结构 / 筛选 / 检索 ──────────────────────────────────────────────
const structure = ref<MemoraStructure | null>(null)
const loadingStructure = ref(false)
const structureError = ref('')
const collapsedGroups = reactive<Record<string, boolean>>({})
const lifecycleFilter = ref<LifecycleFilter>('all')
const kbFilter = ref<string>(ALL)
const tagFilter = ref('')

const q = ref('')
const searchMode = ref(false)
const searchLoading = ref(false)
const searchError = ref('')
const searchResults = ref<MemoraNoteItem[]>([])

// ── 详情 + 版本管理 ──────────────────────────────────────────────────────
const detailId = ref('')
const detail = ref<MemoraNoteDetail | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
const historyOpen = ref(false)
const historyLoading = ref(false)
const historyError = ref('')
const history = ref<MemoraRevision[]>([])
const historicalPreview = ref<MemoraNoteDetail | null>(null)
const restoreConfirm = ref(0)
const restoring = ref(false)

// ── 记忆分区 ─────────────────────────────────────────────────────────────
const memories = ref<MemoraMemoryItem[]>([])
const memoriesLoaded = ref(false)
const memoriesLoading = ref(false)
const memoriesError = ref('')
const memoriesTotal = ref(0)
const memoriesHasMore = ref(false)
const memoriesCursor = ref('')
const memoryQuery = ref('')
const memorySearchMode = ref(false)
const memorySearching = ref(false)
const memorySearchError = ref('')
const memoryHits = ref<MemoraMemoryHit[]>([])
const expandedMemory = ref('')

// ── 展示辅助 ─────────────────────────────────────────────────────────────
/** 内部同步 tag（来源标注 openpocket + 定位 openpocket-note-* / 指纹
 * openpocket-hash-*，以及旧格式 sync:openpocket:*）不展示给用户。 */
const INTERNAL_MEMORA_TAG_PREFIXES = [
  'sync:openpocket:',
  'openpocket-note-',
  'openpocket-noteh-',
  'openpocket-hash-',
]
function visibleTags(tags?: string[]): string[] {
  return (tags || []).filter(
    (tg) => tg !== 'openpocket' && !INTERNAL_MEMORA_TAG_PREFIXES.some((p) => tg.startsWith(p)),
  )
}

function lifecycleLabel(lc?: string): string {
  const key = (lc || 'active') as 'active' | 'archived' | 'trash'
  if (key === 'archived') return t('memoraNotes.lifecycle.archived')
  if (key === 'trash') return t('memoraNotes.lifecycle.trash')
  return t('memoraNotes.lifecycle.active')
}

/** ISO 时间 → 本地化的 YYYY-MM-DD HH:mm（列表与详情共用）。 */
function fmtTime(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtScore(v?: number): string {
  if (v === undefined || v === null || Number.isNaN(v)) return '-'
  return Number(v).toFixed(2)
}

function notebookName(kbId?: string): string {
  if (!kbId) return t('memoraNotes.ungrouped')
  const hit = structure.value?.groups?.find((g) => g.id === kbId)
  if (hit && hit.id) return hit.name
  return structure.value?.groups?.find((g) => g.id === kbId)?.name || kbId
}

/** 命中的定位面包屑：笔记本 › 生命周期 › 首个用户标签。 */
function locatePath(n: Pick<MemoraNoteItem, 'kb_id' | 'lifecycle' | 'tags'>): string {
  const parts = [notebookName(n.kb_id), lifecycleLabel(n.lifecycle)]
  const tg = visibleTags(n.tags)[0]
  if (tg) parts.push(`#${tg}`)
  return parts.join(' › ')
}


// ── 笔记结构加载 ─────────────────────────────────────────────────────────
async function loadStructure() {
  loadingStructure.value = true
  structureError.value = ''
  try {
    structure.value = await memoraNotesApi.structure()
  } catch (e) {
    structureError.value = apiError(e, t('memoraNotes.loadFailed'))
  } finally {
    loadingStructure.value = false
  }
}

async function refreshAll() {
  await loadStructure()
  if (tab.value === 'memories') {
    memoriesLoaded.value = false
    await loadMemories()
  }
  if (searchMode.value) await runNoteSearch()
  if (detailId.value && detail.value) await reloadDetailHead()
}

/** 结构树按当前筛选（生命周期 / 笔记本 / 标签）过滤后的分组。 */
const visibleGroups = computed(() => {
  const groups = structure.value?.groups || []
  return groups
    .filter((g) => kbFilter.value === ALL || g.id === kbFilter.value)
    .map((g) => {
      const notes = g.notes.filter((n) => noteMatchesFilters(n))
      return { ...g, notes, count: notes.length }
    })
    .filter((g) => g.notes.length > 0)
})

function noteMatchesFilters(n: MemoraNoteItem): boolean {
  if (lifecycleFilter.value !== 'all' && (n.lifecycle || 'active') !== lifecycleFilter.value) return false
  if (tagFilter.value && !visibleTags(n.tags).includes(tagFilter.value)) return false
  if (kbFilter.value !== ALL && (n.kb_id || '') !== kbFilter.value) return false
  return true
}

function groupNotes(g: { notes: MemoraNoteItem[] }): MemoraNoteItem[] {
  return g.notes
}

function toggleGroup(id: string) {
  collapsedGroups[id] = !collapsedGroups[id]
}

function setLifecycle(lc: LifecycleFilter) {
  lifecycleFilter.value = lc
  if (searchMode.value) void runNoteSearch()
}

function setKb(kb: string) {
  kbFilter.value = kb
  if (searchMode.value) void runNoteSearch()
}

function setTag(tag: string) {
  tagFilter.value = tag
  if (searchMode.value) void runNoteSearch()
}

/** 搜索结果的本地兜底过滤（未分组 kb_id='' 无法放进服务端 kb_id 参数）。 */
const filteredSearchResults = computed(() => searchResults.value.filter((n) => noteMatchesFilters(n)))

async function runNoteSearch() {
  if (searchLoading.value) return
  searchLoading.value = true
  searchError.value = ''
  try {
    const res = await memoraNotesApi.search({
      q: q.value.trim() || undefined,
      tag: tagFilter.value || undefined,
      kb_id: kbFilter.value !== ALL && kbFilter.value !== '' ? kbFilter.value : undefined,
      lifecycle: lifecycleFilter.value === 'all' ? 'all' : lifecycleFilter.value,
      limit: 100,
    })
    searchResults.value = res.items || []
  } catch (e) {
    searchError.value = apiError(e, t('memoraNotes.searchFailed'))
    searchResults.value = []
  } finally {
    searchLoading.value = false
  }
}

async function submitNoteSearch() {
  searchMode.value = true
  await runNoteSearch()
}

async function clearSearch() {
  q.value = ''
  searchMode.value = false
  searchError.value = ''
  searchResults.value = []
  lifecycleFilter.value = 'all'
  kbFilter.value = ALL
  tagFilter.value = ''
  if (!structure.value) await loadStructure()
}

// ── 详情 / 版本管理 ──────────────────────────────────────────────────────
let detailToken = 0

async function openNote(n: MemoraNoteItem) {
  await loadDetail(n.id)
}

async function loadDetail(id: string, revision?: number) {
  const my = ++detailToken
  detailId.value = id
  detailLoading.value = true
  detailError.value = ''
  historyOpen.value = false
  history.value = []
  historyError.value = ''
  historicalPreview.value = null
  restoreConfirm.value = 0
  try {
    const d = await memoraNotesApi.detail(id, revision)
    if (my !== detailToken) return
    detail.value = d
  } catch (e) {
    if (my !== detailToken) return
    detailError.value = apiError(e, t('memoraNotes.detailFailed'))
    detail.value = null
  } finally {
    if (my === detailToken) detailLoading.value = false
  }
}

function closeDetail() {
  detailToken++
  detailId.value = ''
  detail.value = null
  detailError.value = ''
  detailLoading.value = false
  historyOpen.value = false
  history.value = []
  historicalPreview.value = null
  restoreConfirm.value = 0
}

async function reloadDetailHead() {
  if (!detailId.value) return
  const id = detailId.value
  try {
    const d = await memoraNotesApi.detail(id)
    if (detailId.value === id) detail.value = d
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.detailFailed')))
  }
}

async function toggleHistory() {
  if (historyOpen.value) {
    historyOpen.value = false
    return
  }
  historyOpen.value = true
  await loadHistory()
}

async function loadHistory() {
  if (!detailId.value) return
  const id = detailId.value
  historyLoading.value = true
  historyError.value = ''
  try {
    const h: MemoraHistory = await memoraNotesApi.history(id, 50)
    if (detailId.value !== id) return
    history.value = h.items || []
  } catch (e) {
    if (detailId.value !== id) return
    historyError.value = apiError(e, t('memoraNotes.historyFailed'))
  } finally {
    if (detailId.value === id) historyLoading.value = false
  }
}

/** 预览某个历史版本的正文（GET detail?id&revision=rK）。 */
async function previewRevision(rev: MemoraRevision) {
  if (!detailId.value) return
  restoreConfirm.value = 0
  historicalPreview.value = null
  try {
    const snap = await memoraNotesApi.detail(detailId.value, rev.revision)
    // 预览只覆盖正文与版本元数据；head 的 title/lifecycle 仍保留，避免顶栏闪空。
    historicalPreview.value = snap
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.historyFailed')))
  }
}

const canRestorePreview = computed(() => {
  const snap = historicalPreview.value
  if (!snap || !snap.revision) return false
  const headRev = detail.value?.revision || detail.value?.current_version || 0
  return snap.revision !== headRev
})

/** 预览历史版本时，详情区显示的正文/标题（有预览用预览，否则用 head）。 */
const shownDetail = computed(() => historicalPreview.value || detail.value)

async function onRestoreClick() {
  const snap = historicalPreview.value
  if (!snap || !snap.revision || restoring.value) return
  if (restoreConfirm.value !== snap.revision) {
    restoreConfirm.value = snap.revision
    return
  }
  restoring.value = true
  try {
    const headRev = detail.value?.revision || detail.value?.current_version
    const res = await memoraNotesApi.restore(detailId.value, snap.revision, headRev)
    restoreConfirm.value = 0
    historicalPreview.value = null
    toast.success(t('memoraNotes.detail.restoreDone', { from: snap.revision, to: res.revision }))
    await reloadDetailHead()
    await loadHistory()
    await loadStructure()
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.restoreFailed')))
  } finally {
    restoring.value = false
  }
}

function locateLocal(noteId: string) {
  if (!noteId) return
  router.push(`/notes/${encodeURIComponent(noteId)}`)
}

// ── 记忆分区 ─────────────────────────────────────────────────────────────
function memoryTitle(m: MemoraMemoryItem): string {
  const firstLine = (m.content || '').split('\n').find((l) => l.trim()) || ''
  return firstLine.length > 28 ? `${firstLine.slice(0, 28)}…` : (firstLine || t('memoraNotes.memoryFallback'))
}

function toggleMemoryExpand(id: string) {
  expandedMemory.value = expandedMemory.value === id ? '' : id
}

async function loadMemories(more = false) {
  if (memoriesLoading.value) return
  memoriesLoading.value = true
  memoriesError.value = ''
  try {
    const res = await memoraNotesApi.memories({ limit: 50, cursor: more ? memoriesCursor.value : undefined })
    memories.value = more ? [...memories.value, ...(res.items || [])] : (res.items || [])
    memoriesTotal.value = res.total ?? memories.value.length
    memoriesHasMore.value = Boolean(res.has_more && res.next_cursor)
    memoriesCursor.value = res.next_cursor || ''
    memoriesLoaded.value = true
  } catch (e) {
    memoriesError.value = apiError(e, t('memoraNotes.memoriesFailed'))
  } finally {
    memoriesLoading.value = false
  }
}

function loadMoreMemories() {
  void loadMemories(true)
}

async function submitMemorySearch() {
  if (!memoryQuery.value.trim()) {
    await clearMemorySearch()
    return
  }
  memorySearchMode.value = true
  memorySearching.value = true
  memorySearchError.value = ''
  memoryHits.value = []
  try {
    const res = await memoraNotesApi.searchMemories(memoryQuery.value.trim(), 20)
    memoryHits.value = res.results || []
  } catch (e) {
    memorySearchError.value = apiError(e, t('memoraNotes.memorySearchFailed'))
  } finally {
    memorySearching.value = false
  }
}

async function clearMemorySearch() {
  memoryQuery.value = ''
  memorySearchMode.value = false
  memorySearchError.value = ''
  memoryHits.value = []
  if (!memoriesLoaded.value) await loadMemories()
}

function switchTab(next: 'notes' | 'memories') {
  tab.value = next
  if (next === 'memories' && !memoriesLoaded.value && !memoriesLoading.value) {
    void loadMemories()
  }
}

onMounted(async () => {
  await loadStructure()
})
</script>

<style scoped>
.memora-view {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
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
.hdr-action .material-symbols-outlined { font-size: 20px; }

.tabs {
  display: flex;
  gap: var(--space-2);
  padding: 2px;
  border-radius: var(--radius-md);
  background: var(--bg-card);
  border: 1px solid var(--border);
}
.tab {
  flex: 1;
  min-height: 38px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
}
.tab.active {
  background: var(--brand-bg);
  color: var(--brand-primary);
}

.search-row {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}
.search-input {
  flex: 1;
  min-width: 0;
  min-height: 40px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
}

.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  min-height: 38px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
}
.btn.primary {
  border-color: transparent;
  background: var(--brand-primary);
  color: #fff;
}
.btn:disabled { opacity: 0.6; }
.btn-ghost {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
  padding: 6px 4px;
}
.btn-ghost .material-symbols-outlined { font-size: 18px; }

.chip-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.chip-row.scroll-x {
  flex-wrap: nowrap;
  overflow-x: auto;
  padding-bottom: 2px;
}
.chip {
  flex-shrink: 0;
  min-height: 30px;
  padding: 0 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
  white-space: nowrap;
}
.chip.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: 600;
}
.chip.static { cursor: default; }

.overview {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  margin: 0;
  padding: 0 2px;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.dot { color: var(--text-tertiary, var(--text-muted)); }

.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}

.state {
  margin: 0;
  padding: var(--space-3) 2px;
  font-size: var(--text-sm);
  color: var(--text-muted);
}
.state.error { color: var(--danger, #d94848); }

.tree {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  flex-shrink: 0;
}
.group {
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  overflow: hidden;
}
.group-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: 44px;
  padding: 0 var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-primary);
  cursor: pointer;
  text-align: left;
}
.group-head .material-symbols-outlined { font-size: 20px; color: var(--text-muted); }
.group-name { font-weight: 700; font-size: var(--text-sm); flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.group-count {
  min-width: 22px;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 700;
  text-align: center;
}
.group-life { font-size: var(--text-xs); color: var(--text-muted); }
.group-body { border-top: 1px solid var(--border); }

.card-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.note-row, .memory-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
  padding: var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
.card-list > li + li .note-row,
.card-list > li + li .memory-card { border-top: 1px solid var(--border); }
.note-row:active, .memory-card:active { background: var(--bg-hover, rgba(0, 0, 0, 0.04)); }
.note-top, .memory-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}
.note-title { font-size: var(--text-sm); font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.note-locate { font-size: var(--text-xs); color: var(--text-muted); }
.note-meta, .note-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.tag { color: var(--brand-primary); }
.badge {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  border: 1px solid var(--border);
  font-size: var(--text-xs);
  color: var(--text-secondary);
  white-space: nowrap;
}
.badge.archived { color: var(--warning, #b07800); }
.badge.trash { color: var(--danger, #d94848); }
.badge.local { border-color: var(--brand-primary); color: var(--brand-primary); }

.memory-content {
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
  display: -webkit-box;
  -webkit-line-clamp: 4;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.memory-content.expanded {
  display: block;
  -webkit-line-clamp: unset;
  color: var(--text-primary);
}
.load-more { align-self: center; margin-top: var(--space-2); }

/* ── 详情 ── */
.detail-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-top: var(--space-1);
}
.detail-tag {
  padding: 2px 8px;
  border-radius: var(--radius-full);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 700;
}
.detail-title { margin: 0; font-size: var(--text-lg, 18px); font-weight: 700; word-break: break-word; }
.detail-locate { margin: 0; font-size: var(--text-xs); color: var(--text-muted); }
.detail-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.detail-content {
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  font-size: var(--text-sm);
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
}
.detail-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.history-banner {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 600;
}
.history {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.section-title { margin: 0; font-size: var(--text-sm); font-weight: 700; }
.history-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
.history-item.active { border-color: var(--brand-primary); background: var(--brand-bg); }
.history-rev {
  flex-shrink: 0;
  font-size: var(--text-xs);
  font-weight: 700;
  color: var(--brand-primary);
}
.history-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; }
.history-title { font-size: var(--text-sm); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.history-meta { font-size: var(--text-xs); color: var(--text-muted); }
.history-chevron { font-size: 18px; color: var(--text-muted); }
.restore-btn { align-self: flex-start; }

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
</style>
