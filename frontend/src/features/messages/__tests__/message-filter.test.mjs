import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  matchMessageCategory,
  matchMessageQuery,
  filterMessages,
  countMessageCategories,
} from '../message-filter.ts'

const rows = [
  { kind: 'email', title: '每日信用管家', subtitle: '来自 招商银行', preview: '额度与积分', action: '', unread: true, urgent: false, important: true },
  { kind: 'rss', title: 'OpenRouter weekly', subtitle: 'OpenRouter Team', preview: 'Models ranked', action: '', unread: true, urgent: false, important: false },
  { kind: 'task', title: '任务提醒', subtitle: '闪卡', preview: '今天有 12 张待复习', action: '', unread: false, urgent: true, important: true },
]

test('分类匹配：全部/未读/重要/来源', () => {
  assert.equal(rows.filter((r) => matchMessageCategory(r, 'all')).length, 3)
  assert.deepEqual(rows.filter((r) => matchMessageCategory(r, 'unread')).map((r) => r.kind), ['email', 'rss'])
  assert.deepEqual(rows.filter((r) => matchMessageCategory(r, 'important')).map((r) => r.kind), ['email', 'task'])
  assert.deepEqual(rows.filter((r) => matchMessageCategory(r, 'email')).map((r) => r.kind), ['email'])
})

test('快速检索：大小写不敏感、多词 AND、跨标题/副标题/摘要', () => {
  assert.equal(matchMessageQuery(rows[0], '信用 招行'), false)
  assert.equal(matchMessageQuery(rows[0], '信用 招商'), true)
  assert.equal(matchMessageQuery(rows[1], 'openrouter'), true)
  assert.equal(matchMessageQuery(rows[2], '闪卡 12'), true)
  assert.equal(matchMessageQuery(rows[0], ''), true)
  assert.equal(matchMessageQuery(rows[0], '   '), true)
})

test('filterMessages 分类 + 检索组合，并保持原顺序', () => {
  const got = filterMessages(rows, 'unread', 'openrouter')
  assert.deepEqual(got.map((r) => r.kind), ['rss'])
  assert.deepEqual(filterMessages(rows, 'all', '积分').map((r) => r.kind), ['email'])
  assert.deepEqual(filterMessages(rows, 'email', 'openrouter'), [])
})

test('countMessageCategories 计数与行数据一致', () => {
  assert.deepEqual(countMessageCategories(rows), {
    all: 3,
    unread: 2,
    important: 2,
    email: 1,
    rss: 1,
    task: 1,
  })
})
