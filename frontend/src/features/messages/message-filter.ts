/**
 * 消息分类与快速检索（2026-12-23）——纯函数，MessagesHubView 与单测共用。
 *
 * 分类是**单一维度**（不与来源筛选叠加），避免用户要同时理解两层过滤：
 *   all（全部）/ unread（未读）/ important（重要）/ email / rss / task（来源）
 * 检索是跨三个来源的本地全文匹配：query 按空白拆词，每个词都要命中
 * 标题 / 副标题 / 摘要 / 建议动作任一字段（AND 语义，大小写不敏感）。
 */

export type MessageCategory = 'all' | 'unread' | 'important' | 'email' | 'rss' | 'task'

export const MESSAGE_CATEGORIES: MessageCategory[] = ['all', 'unread', 'important', 'email', 'rss', 'task']

export interface MessageFilterableRow {
  kind: 'email' | 'rss' | 'task'
  title: string
  subtitle: string
  preview: string
  action?: string
  unread: boolean
  urgent: boolean
  important: boolean
}

export function matchMessageCategory(row: MessageFilterableRow, category: MessageCategory): boolean {
  switch (category) {
    case 'all':
      return true
    case 'unread':
      return row.unread
    case 'important':
      return row.important || row.urgent
    case 'email':
    case 'rss':
    case 'task':
      return row.kind === category
  }
}

export function messageSearchTokens(query: string): string[] {
  return (query || '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
}

export function matchMessageQuery(row: MessageFilterableRow, query: string): boolean {
  const tokens = messageSearchTokens(query)
  if (tokens.length === 0) return true
  const haystack = [row.title, row.subtitle, row.preview, row.action || ''].join(' ').toLowerCase()
  return tokens.every((token) => haystack.includes(token))
}

/** 分类 + 检索一次完成；顺序无关，结果保持传入顺序（已按时间倒序）。 */
export function filterMessages<T extends MessageFilterableRow>(
  rows: T[],
  category: MessageCategory,
  query: string,
): T[] {
  return rows.filter((row) => matchMessageCategory(row, category) && matchMessageQuery(row, query))
}

/** 各分类的计数（用于分类 chips 上的数字）。 */
export function countMessageCategories(rows: MessageFilterableRow[]): Record<MessageCategory, number> {
  const counts: Record<MessageCategory, number> = {
    all: rows.length,
    unread: 0,
    important: 0,
    email: 0,
    rss: 0,
    task: 0,
  }
  for (const row of rows) {
    if (row.unread) counts.unread++
    if (row.important || row.urgent) counts.important++
    counts[row.kind]++
  }
  return counts
}
