import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  renderWikiContent,
  safeWikiHref,
  wikiExcerpt,
  diffWikiText,
  diffWikiStats,
} from '../wiki-content.ts'

test('WIKI 渲染：白名单标签保留、标题生成锚点与目录', () => {
  const r = renderWikiContent(
    '<h1>总览</h1><p>正文 <strong>加粗</strong></p><h2>细节</h2><ul><li>一</li><li>二</li></ul>',
  )
  assert.deepEqual(r.toc, [
    { id: 'wiki-h-1', level: 1, text: '总览' },
    { id: 'wiki-h-2', level: 2, text: '细节' },
  ])
  assert.match(r.html, /<h1 id="wiki-h-1" class="wiki-heading">总览<\/h1>/)
  assert.match(r.html, /<h2 id="wiki-h-2" class="wiki-heading">细节<\/h2>/)
  assert.match(r.html, /<strong>加粗<\/strong>/)
  assert.match(r.html, /<ul><li>一<\/li><li>二<\/li><\/ul>/)
})

test('WIKI 渲染：script/style 内容整体丢弃；危险链接剥掉 href', () => {
  const r = renderWikiContent(
    '<p>安全</p><script>alert(1)</script><style>p{color:red}</style>' +
      '<a href="javascript:alert(2)">点我</a><a href="https://example.com/x" onclick="evil()">链接</a>',
  )
  assert.doesNotMatch(r.html, /script|alert|style/i)
  assert.doesNotMatch(r.html, /javascript:|onclick/i)
  assert.match(r.html, /<a class="wiki-link-plain">点我<\/a>/)
  assert.match(r.html, /<a href="https:\/\/example.com\/x" target="_blank" rel="noopener noreferrer">链接<\/a>/)
})

test('WIKI 渲染：没有 HTML 时纯文本按段落渲染并识别 # 标题', () => {
  const r = renderWikiContent('', '# 标题一\n第一段\n第二行\n\n## 标题二\n内容')
  assert.deepEqual(r.toc.map((x) => [x.level, x.text]), [[1, '标题一'], [2, '标题二']])
  assert.match(r.html, /<h1 id="wiki-h-1" class="wiki-heading">标题一<\/h1>/)
  assert.match(r.html, /<p>第一段<br>第二行<\/p>/)
})

test('WIKI 渲染：表格保留结构并包一层横向滚动容器', () => {
  const r = renderWikiContent(
    '<h2>一、总体概览</h2><table><thead><tr><th>指标</th><th>数值</th></tr></thead>' +
      '<tbody><tr><td>书签总数</td><td>1 条</td></tr></tbody></table>',
  )
  assert.match(
    r.html,
    /<div class="wiki-table-wrap"><table><thead><tr><th>指标<\/th><th>数值<\/th><\/tr><\/thead>/,
  )
  assert.match(r.html, /<tr><td>书签总数<\/td><td>1 条<\/td><\/tr><\/tbody><\/table><\/div>/)
  assert.doesNotMatch(r.html, /<\/th>数值|指标数值/)
  assert.deepEqual(r.toc.map((x) => x.text), ['一、总体概览'])
})

test('WIKI 渲染：未闭合表格在收尾处补齐滚动容器关闭标签', () => {
  const r = renderWikiContent('<table><tr><td>A</td></tr>')
  assert.match(
    r.html,
    /^<div class="wiki-table-wrap"><table><tr><td>A<\/td><\/tr><\/table><\/div>$/,
  )
})

test('WIKI 渲染：语义容器压平为 div，块之间不粘连', () => {
  const r = renderWikiContent(
    '<section><p>第一段</p></section><article><p>第二段</p></article><figure><figcaption>图注</figcaption></figure>',
  )
  assert.match(r.html, /<div><p>第一段<\/p><\/div><div><p>第二段<\/p><\/div>/)
  assert.match(r.html, /<div><div>图注<\/div><\/div>/)
  assert.doesNotMatch(r.html, /section|article|figure|figcaption/i)
})

test('WIKI 渲染：正文首个标题与详情页标题一致时去重，其余锚点不变', () => {
  const r = renderWikiContent(
    '<h1>浏览器收藏夹分析报告</h1><p>来源：书签导出</p><h2>一、总体概览</h2><p>x</p>',
    null,
    { title: '浏览器收藏夹分析报告' },
  )
  assert.doesNotMatch(r.html, /<h1/)
  assert.match(r.html, /<p>来源：书签导出<\/p>/)
  assert.match(r.html, /<h2 id="wiki-h-2" class="wiki-heading">一、总体概览<\/h2>/)
  assert.deepEqual(r.toc, [{ id: 'wiki-h-2', level: 2, text: '一、总体概览' }])
})

test('WIKI 渲染：标题不一致或含实体时按规范化文本比较', () => {
  const keep = renderWikiContent('<h1>另一个标题</h1><p>x</p>', null, { title: '报告' })
  assert.match(keep.html, /<h1 id="wiki-h-1"/)
  assert.equal(keep.toc.length, 1)

  const strip = renderWikiContent('<h1>A &amp; B</h1><h2>细节</h2>', null, { title: 'A & B' })
  assert.doesNotMatch(strip.html, /<h1/)
  assert.deepEqual(strip.toc, [{ id: 'wiki-h-2', level: 2, text: '细节' }])

  const segment = renderWikiContent('<h1>未分类</h1><p>x</p><h2>分类分析</h2>', null, { title: '收藏夹分类 · 未分类' })
  assert.doesNotMatch(segment.html, /<h1/)
  assert.deepEqual(segment.toc, [{ id: 'wiki-h-2', level: 2, text: '分类分析' }])
})

test('WIKI 渲染：纯文本回退同样支持标题去重', () => {
  const r = renderWikiContent('', '# 报告\n正文\n\n## 细节\n内容', { title: '报告' })
  assert.doesNotMatch(r.html, /<h1/)
  assert.deepEqual(r.toc, [{ id: 'wiki-h-2', level: 2, text: '细节' }])
})

test('safeWikiHref 只放行 http/https/mailto', () => {
  assert.equal(safeWikiHref('https://a.b/c'), 'https://a.b/c')
  assert.equal(safeWikiHref('mailto:a@b.c'), 'mailto:a@b.c')
  assert.equal(safeWikiHref(' javascript:alert(1)'), '')
  assert.equal(safeWikiHref('data:text/html,hi'), '')
  assert.equal(safeWikiHref('/relative'), '')
})

test('wikiExcerpt 去标签压空白并截断', () => {
  assert.equal(wikiExcerpt('<p>Hello   <b>world</b></p>'), 'Hello world')
  assert.equal(wikiExcerpt('a'.repeat(20), 10), 'aaaaaaaaaa…')
})

test('diffWikiText 给出旧→新的增删行', () => {
  const lines = diffWikiText('第一行\n旧内容\n第三行', '第一行\n新内容\n第三行\n追加')
  assert.deepEqual(lines, [
    { type: 'same', text: '第一行' },
    { type: 'removed', text: '旧内容' },
    { type: 'added', text: '新内容' },
    { type: 'same', text: '第三行' },
    { type: 'added', text: '追加' },
  ])
  assert.deepEqual(diffWikiStats(lines), { added: 2, removed: 1 })
})

test('diffWikiText 相同文本全为 same；超大文本退化仍能给出增删', () => {
  assert.deepEqual(diffWikiText('a\nb', 'a\nb'), [
    { type: 'same', text: 'a' },
    { type: 'same', text: 'b' },
  ])
  const bigOld = Array.from({ length: 401 }, (_, i) => `old-${i}`).join('\n')
  const bigNew = Array.from({ length: 401 }, (_, i) => `new-${i}`).join('\n')
  const diff = diffWikiText(bigOld, bigNew)
  assert.equal(diff.filter((l) => l.type === 'removed').length, 401)
  assert.equal(diff.filter((l) => l.type === 'added').length, 401)
})
