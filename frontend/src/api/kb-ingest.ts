/**
 * 消息沉淀 API — 邮件 / RSS / 通知内容在后台沉淀到 memora 个人知识库
 * （/api/kb-ingest/*，pocketd 按 JWT 用户收口）。
 *
 *   GET  /api/kb-ingest/settings  读取设置（无行返回推荐默认）
 *   PUT  /api/kb-ingest/settings  部分更新（只传变更字段）
 *   GET  /api/kb-ingest/status    设置 + 任务计数 + 游标 + 最近错误
 *   POST /api/kb-ingest/clear     清空我的消息沉淀（trash 笔记 + 删任务/游标 + 推进水位）
 */
import { http } from './http'

export type KBIngestEmailBody = 'cached_body' | 'metadata'

export interface KBIngestSettings {
  user_id: string
  enabled: boolean
  email_enabled: boolean
  rss_enabled: boolean
  notification_enabled: boolean
  /** cached_body = 本地已缓存正文（不回源 IMAP）；metadata = 只沉淀元数据。 */
  email_body: KBIngestEmailBody
  /** 首次沉淀回溯天数（1..3650）。 */
  backfill_days: number
  /** 验证码/密码重置/支付等敏感消息只留占位元数据。 */
  sensitive_filter: boolean
  /** 清空水位（Unix 微秒），0 表示未清空过。 */
  cleared_at?: number
  updated_at?: number
}

export interface KBIngestJobCounts {
  total: number
  pending: number
  fetching: number
  done: number
  failed: number
  skipped: number
}

export interface KBIngestCursor {
  workspace_id: string
  source: string
  cursor_ts?: string
  cursor_id?: string
  last_run_at?: string
  last_error?: string
}

export interface KBIngestStatus {
  settings: KBIngestSettings
  jobs: KBIngestJobCounts
  cursors: KBIngestCursor[]
  last_error?: string
  memora_configured: boolean
}

export interface KBIngestClearResult {
  trashed_notes: number
  failed_notes: number
  deleted_jobs: number
  deleted_cursors: number
  cleared_at: number
  settings?: KBIngestSettings
}

export type KBIngestSettingsPatch = Partial<Pick<KBIngestSettings,
  'enabled' | 'email_enabled' | 'rss_enabled' | 'notification_enabled' |
  'email_body' | 'backfill_days' | 'sensitive_filter'>>

export const kbIngestApi = {
  getSettings(): Promise<{ settings: KBIngestSettings }> {
    return http('/api/kb-ingest/settings')
  },

  putSettings(patch: KBIngestSettingsPatch): Promise<{ settings: KBIngestSettings }> {
    return http('/api/kb-ingest/settings', {
      method: 'PUT',
      body: JSON.stringify(patch),
    })
  },

  status(): Promise<KBIngestStatus> {
    return http('/api/kb-ingest/status')
  },

  clear(): Promise<KBIngestClearResult> {
    return http('/api/kb-ingest/clear', {
      method: 'POST',
      timeoutMs: 60_000,
    })
  },
}
