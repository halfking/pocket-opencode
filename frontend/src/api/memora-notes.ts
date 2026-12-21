/**
 * Memora notes API — memora 记忆库「笔记本」面（/api/v2/notebook/*）经
 * pocketd 的薄转发（2026-11-13，A5 openpocket↔memora notebook 集成）。
 *
 * 与 api/notes.ts（openpocket 自有笔记的 CRUD）是**两条面**：本模块只做
 * 两件事——
 *   1. sync：把 openpocket 笔记批量推送到 memora notebook（幂等：同内容
 *      重推 skipped、内容变化就地更新，见 server_memora.go 的登记差异）；
 *   2. search/detail：云端记忆库检索 + 单条详情（列表行不含正文，
 *      展开正文走 detail）。
 *
 * 2026-12-22：按用户隔离（pocketd 为每个用户派生独立 memora 项目）+ 结构树
 * + 版本历史/恢复 + 记忆条目列表/混合检索。所有接口都只返回当前登录用户
 * 自己的数据。
 *
 * 未配置 memora（POCKET_MEMORA_BASE_URL 为空）时后端一律 503 +
 * 可读 error 字段，调用方据此提示而不是装作「搜到了 0 条」。
 */
import { http } from './http'

/** memora notebook 笔记的列表行（蛇形字段直传 memora NoteListItem）。 */
export interface MemoraNoteItem {
  id: string
  kb_id?: string
  title: string
  lifecycle?: string
  current_version?: number
  tags?: string[]
  created_at?: string
  updated_at?: string
  /** 后端固定标注 "memora"，前端据此区分来源。 */
  source?: 'memora'
  /** 来自同步 tag `sync:openpocket:note:<id>` 的来源本机笔记 ID（无则空）。 */
  source_note_id?: string
}

/** memora notebook 笔记详情（GET /api/memora/notes/{id}[?revision=N]，含正文）。 */
export interface MemoraNoteDetail extends MemoraNoteItem {
  revision?: number
  html?: string
  plain_text?: string
  change_reason?: string
  etag?: string
  removed?: boolean
  /** 请求带 revision 时为 true（正在看历史版本快照）。 */
  historical?: boolean
  requested_revision?: number
}

export type MemoraSyncNoteStatus = 'created' | 'updated' | 'skipped' | 'failed'

/** 单条笔记的同步结论（逐条返回，失败不整批报错）。 */
export interface MemoraSyncNoteResult {
  noteId: string
  title?: string
  status: MemoraSyncNoteStatus
  memoraId?: string
  error?: string
}

export interface MemoraSyncResult {
  total: number
  created: number
  updated: number
  skipped: number
  failed: number
  results: MemoraSyncNoteResult[]
}

/** GET /api/memora/status 的形状（已配置检查用）。 */
export interface MemoraStatus {
  configured: boolean
  reachable?: boolean
  error?: string
  hint?: string
  project?: string
  user_scoped?: boolean
  v2?: { ok?: boolean; error?: string; hint?: string; issuer?: string }
  stats?: Record<string, unknown>
}

export interface MemoraSearchParams {
  q?: string
  tag?: string
  lifecycle?: string
  kb_id?: string
  page?: number
  /** 服务端上限 200，超出被裁剪。 */
  limit?: number
}

export interface MemoraSyncPayload {
  /** 精确推送若干条（与 all 二选一）。 */
  noteIds?: string[]
  /** 推送当前 workspace 的全部手记（domain 可再筛）。 */
  all?: boolean
  domain?: string
  /** all=true 时的条数上限（服务端上限 100）。 */
  limit?: number
  /**
   * 本机笔记负载（移动端本地加密库里的笔记不在服务端 notesStore）。
   * 服务端能按 noteId 查到归属笔记时以服务端为准，查不到时用这里的负载兜底。
   */
  notes?: Array<{
    id: string
    title?: string | null
    content: string
    tags?: string[] | null
    domain?: string | null
    updatedAt?: number
  }>
}

/** 结构树里的标签计数。 */
export interface MemoraTagCount {
  tag: string
  count: number
}

/** 结构树的一个笔记本分组（未分组 id 为空串）。 */
export interface MemoraStructureGroup {
  id: string
  name: string
  count: number
  lifecycles: Record<string, number>
  tags: MemoraTagCount[]
  notes: MemoraNoteItem[]
}

/** GET /api/memora/notes/structure 的响应（按结构呈现用）。 */
export interface MemoraStructure {
  project?: string
  total: number
  stats: {
    total: number
    active: number
    archived: number
    trash: number
    notebooks: number
    tags: number
  }
  groups: MemoraStructureGroup[]
  tags: MemoraTagCount[]
  source?: 'memora'
}

/** 版本历史单条（GET /api/memora/notes/{id}/history）。 */
export interface MemoraRevision {
  revision: number
  previous_version?: number | null
  changelog?: string
  change_type?: string
  changed_by?: string
  changed_at?: string
  restored_from?: number
  change_reason?: string
  title?: string
}

export interface MemoraHistory {
  items: MemoraRevision[]
  total: number
  noteId?: string
}

/** 版本恢复结果（POST /api/memora/notes/{id}/restore）。 */
export interface MemoraRestoreResult {
  id: string
  title?: string
  revision: number
  etag?: string
  restored_from?: number
  source?: 'memora'
}

/** 记忆条目（GET /api/memora/memories）。 */
export interface MemoraMemoryItem {
  id: string
  content: string
  layer?: string
  tags?: string[]
  metadata?: Record<string, unknown>
  title?: string
  source?: string
  note_id?: string
  created_at?: string
  updated_at?: string
  project_id?: string
}

export interface MemoraMemoryList {
  items: MemoraMemoryItem[]
  total: number
  limit?: number
  has_more?: boolean
  next_cursor?: string
  project?: string
}

/** 混合检索单条命中（POST /api/memora/search）。 */
export interface MemoraMemoryHit {
  id: string
  memory: string
  score?: number
  bm25_score?: number
  rrf_score?: number
  final_score?: number
}

export interface MemoraHybridResponse {
  ok?: boolean
  results: MemoraMemoryHit[]
  strategy?: string
  total: number
}

export const memoraNotesApi = {
  /** 连通性/已配置探针（设置页与同步入口的已配置检查）。 */
  status(): Promise<MemoraStatus> {
    return http('/api/memora/status')
  },

  /** 云端记忆库检索（转发 memora GET /api/v2/notebook/notes）。 */
  search(params: MemoraSearchParams): Promise<{ items: MemoraNoteItem[]; total: number }> {
    const qs = new URLSearchParams()
    if (params.q) qs.set('q', params.q)
    if (params.tag) qs.set('tag', params.tag)
    if (params.lifecycle) qs.set('lifecycle', params.lifecycle)
    if (params.kb_id) qs.set('kb_id', params.kb_id)
    if (params.page && params.page > 0) qs.set('page', String(params.page))
    if (params.limit && params.limit > 0) qs.set('limit', String(params.limit))
    const enc = qs.toString()
    return http(`/api/memora/notes/search${enc ? `?${enc}` : ''}`)
  },

  /** 结构树：笔记本分组 + 生命周期/标签计数（按结构呈现的主入口）。 */
  structure(): Promise<MemoraStructure> {
    return http('/api/memora/notes/structure')
  },

  /** 单条详情（正文 plain_text 供展开展示）；revision>0 读历史版本快照。 */
  detail(id: string, revision?: number): Promise<MemoraNoteDetail> {
    const suffix = revision && revision > 0 ? `?revision=${revision}` : ''
    return http(`/api/memora/notes/${encodeURIComponent(id)}${suffix}`)
  },

  /** 版本历史列表（新→旧）。 */
  history(id: string, limit?: number): Promise<MemoraHistory> {
    const qs = limit && limit > 0 ? `?limit=${limit}` : ''
    return http(`/api/memora/notes/${encodeURIComponent(id)}/history${qs}`)
  },

  /** 恢复到指定历史版本（memora 会生成一个递增的新 revision）。 */
  restore(id: string, targetRevision: number, baseVersion?: number): Promise<MemoraRestoreResult> {
    return http(`/api/memora/notes/${encodeURIComponent(id)}/restore`, {
      method: 'POST',
      body: JSON.stringify({ targetRevision, baseVersion }),
    })
  },

  /** 记忆条目列表（按时间倒序，可游标翻页）。 */
  memories(params?: { limit?: number; cursor?: string }): Promise<MemoraMemoryList> {
    const qs = new URLSearchParams()
    if (params?.limit && params.limit > 0) qs.set('limit', String(params.limit))
    if (params?.cursor) qs.set('cursor', params.cursor)
    const enc = qs.toString()
    return http(`/api/memora/memories${enc ? `?${enc}` : ''}`)
  },

  /** 混合检索记忆（BM25 + 向量 RRF/MMR）。 */
  searchMemories(query: string, topK = 10, tags?: string[]): Promise<MemoraHybridResponse> {
    const body: Record<string, unknown> = { query, topK }
    if (tags && tags.length > 0) body.tags = tags
    return http('/api/memora/search', {
      method: 'POST',
      body: JSON.stringify(body),
    })
  },

  /**
   * 批量推送到 memora notebook。幂等：服务端按
   * sync:openpocket:note:<id> 定位旧推送 + 内容哈希比对，同内容 skipped、
   * 变化 updated、新笔记 created；单条失败只记在 results 里。
   */
  sync(payload: MemoraSyncPayload): Promise<MemoraSyncResult> {
    return http('/api/memora/notes/sync', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
}
