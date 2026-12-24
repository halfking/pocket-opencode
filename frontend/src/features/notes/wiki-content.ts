/**
 * WIKI 内容渲染与版本对比（2026-12-23，2026-12-24 补充表格/容器块/标题去重）。
 *
 * 目标：把 memora 笔记的 `html` / `plain_text` 变成移动端可读的 WIKI 排版，
 * 同时保证 XSS 安全（不直接 v-html 不可信字符串）：
 *
 *  - `renderWikiContent` 走**白名单**标签（p/br/strong/b/em/i/u/s/ul/ol/li/
 *    h1-h6/a/code/pre/blockquote/hr/table/thead/tbody/tfoot/tr/th/td/caption/
 *    dl/dt/dd/sup/sub），丢弃 script/style 等危险元素及其内容；
 *    表格包一层 `.wiki-table-wrap` 横向滚动（memora 收藏夹报告的「指标/数值」
 *    表格此前会被整段剥掉标签、粘成读不通的一串）；
 *    语义容器（div/section/article/figure…）压平为块级 div，避免块间文字粘连；
 *    标题自动生成锚点 id 并产出目录（TOC），供移动端「目录」面板定位跳转；
 *  - 传入 `opts.title` 时，若首个标题与页面标题一致则从正文与目录中去掉，
 *    避免详情页「大标题 + 正文 H1」重复；
 *  - 非 http(s)/mailto 链接不保留 href（javascript: 等被剥成无链接文本）；
 *  - 没有 HTML 时把纯文本按段落渲染（支持 `# 标题` 行生成目录）；
 *  - `diffWikiText` 给出旧版本 → 当前版本的行级差异（LCS），用于「同一知识的
 *    新旧管理」：预览历史版本时一眼看出改了什么；
 *  - `wikiExcerpt` 给列表/搜索摘要用（去标签、压空白、截断）。
 *
 * 纯函数、零 DOM 依赖，可在 Node 单测里直接跑。
 */

export interface WikiTocItem {
  id: string
  text: string
  level: number
}

export interface WikiRendered {
  html: string
  toc: WikiTocItem[]
}

export interface WikiRenderOptions {
  /** 详情页标题：与正文首个标题一致时去掉正文里的重复标题。 */
  title?: string | null
}

export type WikiDiffType = 'same' | 'added' | 'removed'

export interface WikiDiffLine {
  type: WikiDiffType
  text: string
}

const ALLOWED_TAGS = new Set([
  'p', 'br', 'strong', 'b', 'em', 'i', 'u', 's', 'ul', 'ol', 'li',
  'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'a', 'code', 'pre', 'blockquote', 'hr',
  'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td', 'caption',
  'dl', 'dt', 'dd', 'sup', 'sub', 'div',
])
// 语义容器压平为块级 div（div 默认 block，块与块之间天然分行，不会把文字粘在一起）。
const CONTAINER_BLOCK_TAGS = new Set([
  'section', 'article', 'header', 'footer', 'main', 'aside', 'nav',
  'figure', 'figcaption', 'address', 'center', 'form', 'fieldset',
  'details', 'summary',
])
const DROP_CONTENT_TAGS = new Set(['script', 'style', 'template', 'iframe', 'object', 'embed', 'noscript', 'svg', 'math'])
const HEADING_RE = /^h([1-6])$/
const VOID_TAGS = new Set(['br', 'hr'])

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

function escapeAttr(s: string): string {
  return escapeHtml(s).replace(/'/g, '&#39;')
}

function decodeBasicEntities(s: string): string {
  return s
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
}

/** 只允许 http(s)/mailto 绝对链接；其余（javascript:、data:、相对协议）一律剥掉。 */
export function safeWikiHref(raw: string): string {
  const href = decodeBasicEntities(raw || '').trim()
  if (!href) return ''
  const lower = href.toLowerCase()
  if (lower.startsWith('http://') || lower.startsWith('https://') || lower.startsWith('mailto:')) {
    return href
  }
  return ''
}

/** 从属性串取 href（支持双引号/单引号/无引号）。 */
function extractHref(attrs: string): string {
  const m = /\bhref\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/i.exec(attrs)
  if (!m) return ''
  return m[1] ?? m[2] ?? m[3] ?? ''
}

/**
 * 把 memora 的 HTML（或纯文本）渲染为安全的 WIKI HTML + 目录。
 * 标题 id 固定为 `wiki-h-<n>`（按出现顺序），目录与正文一一对应。
 */
export function renderWikiContent(
  html?: string | null,
  plainFallback?: string | null,
  opts?: WikiRenderOptions,
): WikiRendered {
  const raw = (html || '').trim()
  const hasMarkup = /<[a-zA-Z][^>]*>/.test(raw)
  const rendered = raw && hasMarkup ? renderHtml(raw) : renderPlain(raw || plainFallback || '')
  return dedupeTitleHeading(rendered, opts?.title)
}

/** 关闭标签输出：table 需要一并收掉外层横向滚动容器。 */
function closeTagOut(tag: string): string {
  return tag === 'table' ? '</table></div>' : `</${tag}>`
}

function normalizeHeadingText(s: string): string {
  return decodeBasicEntities(s || '')
    .replace(/<[^>]*>/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase()
}

/**
 * 正文首个标题与详情页标题重复时去掉正文标题（保留其余标题的锚点 id 不变），
 * 避免「大标题 + 正文 H1」重复且目录首项无意义。
 */
function dedupeTitleHeading(res: WikiRendered, title?: string | null): WikiRendered {
  const target = normalizeHeadingText(title || '')
  if (!target || res.toc.length === 0) return res
  // 允许「A · B」这类分段标题：正文 H1 等于最后一段（如「收藏夹分类 · 未分类」→「未分类」）也算重复。
  const parts = target.split(/\s*[·•|/—–:：]\s*|\s+-\s+/).map((s) => s.trim()).filter(Boolean)
  const matchesTitle = (heading: string) => heading === target || (parts.length > 1 && heading === parts[parts.length - 1])
  const first = res.toc[0]
  if (!matchesTitle(normalizeHeadingText(first.text))) return res
  const re = new RegExp(`<h${first.level} id="${first.id}" class="wiki-heading">[\\s\\S]*?</h${first.level}>`)
  const html = res.html.replace(re, '')
  if (html === res.html) return res
  return { html, toc: res.toc.slice(1) }
}

function renderHtml(raw: string): WikiRendered {
  const toc: WikiTocItem[] = []
  let out = ''
  let headingSeq = 0
  let currentHeading: { id: string; level: number; text: string } | null = null
  const dropStack: string[] = []
  const openTags: string[] = []
  const tokenRe = /(<!--[\s\S]*?-->)|<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([^>]*?)(\/?)>|([^<]+)|(<)/g
  let m: RegExpExecArray | null

  const flushHeading = () => {
    if (currentHeading && currentHeading.text.trim()) {
      toc.push({ id: currentHeading.id, level: currentHeading.level, text: currentHeading.text.trim() })
    }
    currentHeading = null
  }

  while ((m = tokenRe.exec(raw)) !== null) {
    // 注释整段跳过；落在 script/style 等危险元素内容里的 token 一律丢弃，
    // 直到遇到对应的闭合标签。
    if (m[1]) continue
    const closing = m[2] === '/'
    const tag = (m[3] || '').toLowerCase()
    const attrs = m[4] || ''
    const selfClose = m[5] === '/'
    const text = m[6]
    const strayLt = m[7]

    if (dropStack.length > 0) {
      if (closing && tag === dropStack[dropStack.length - 1]) dropStack.pop()
      continue
    }

    if (text !== undefined) {
      if (currentHeading) currentHeading.text += decodeBasicEntities(text)
      out += text
      continue
    }
    if (strayLt !== undefined) {
      if (currentHeading) currentHeading.text += '<'
      out += '&lt;'
      continue
    }
    if (!tag) continue

    if (!closing && DROP_CONTENT_TAGS.has(tag)) {
      if (!selfClose) dropStack.push(tag)
      continue
    }
    // 语义容器（section/article/figure…）统一压平为块级 div，保证块间分行。
    const renderTag = CONTAINER_BLOCK_TAGS.has(tag) ? 'div' : tag
    if (!ALLOWED_TAGS.has(renderTag)) continue

    if (closing) {
      if (VOID_TAGS.has(renderTag)) continue
      const hm = HEADING_RE.exec(renderTag)
      if (hm) {
        flushHeading()
      }
      // 容忍不配对的闭合标签：只在栈里确实存在该标签时才输出，并顺带补齐其上方未闭合的标签。
      const idx = openTags.lastIndexOf(renderTag)
      if (idx >= 0) {
        for (let i = openTags.length - 1; i > idx; i--) out += closeTagOut(openTags[i])
        out += closeTagOut(renderTag)
        openTags.length = idx
      }
      continue
    }

    if (VOID_TAGS.has(renderTag)) {
      out += `<${renderTag}>`
      continue
    }
    if (selfClose) {
      out += `<${renderTag}></${renderTag}>`
      continue
    }

    const hm = HEADING_RE.exec(renderTag)
    if (hm) {
      flushHeading()
      const id = `wiki-h-${++headingSeq}`
      currentHeading = { id, level: Number(hm[1]), text: '' }
      out += `<${renderTag} id="${id}" class="wiki-heading">`
      openTags.push(renderTag)
      continue
    }

    if (renderTag === 'table') {
      out += '<div class="wiki-table-wrap"><table>'
      openTags.push('table')
      continue
    }

    if (renderTag === 'a') {
      const href = safeWikiHref(extractHref(attrs))
      if (href) {
        out += `<a href="${escapeAttr(href)}" target="_blank" rel="noopener noreferrer">`
      } else {
        out += '<a class="wiki-link-plain">'
      }
    } else {
      out += `<${renderTag}>`
    }
    openTags.push(renderTag)
  }
  flushHeading()
  // 收尾补齐未闭合的标签，避免浏览器把后续 UI 吞进当前块。
  for (let i = openTags.length - 1; i >= 0; i--) {
    out += closeTagOut(openTags[i])
  }
  return { html: out, toc }
}

function renderPlain(plain: string): WikiRendered {
  const toc: WikiTocItem[] = []
  const text = (plain || '').replace(/\r\n?/g, '\n').trim()
  if (!text) return { html: '', toc }
  const blocks: string[] = []
  let headingSeq = 0
  let paragraph: string[] = []

  const flushParagraph = () => {
    if (paragraph.length === 0) return
    blocks.push(`<p>${paragraph.map(escapeHtml).join('<br>')}</p>`)
    paragraph = []
  }

  for (const line of text.split('\n')) {
    const hm = /^(#{1,4})\s+(.+?)\s*#*\s*$/.exec(line)
    if (hm) {
      flushParagraph()
      const level = hm[1].length
      const id = `wiki-h-${++headingSeq}`
      const title = hm[2].trim()
      toc.push({ id, level, text: title })
      blocks.push(`<h${level} id="${id}" class="wiki-heading">${escapeHtml(title)}</h${level}>`)
      continue
    }
    if (line.trim() === '') {
      flushParagraph()
      continue
    }
    paragraph.push(line)
  }
  flushParagraph()
  if (blocks.length === 0 && text) blocks.push(`<p>${escapeHtml(text)}</p>`)
  return { html: blocks.join(''), toc }
}

/** 去标签摘要（列表/搜索/版本对比共用的可读文本）。 */
export function wikiExcerpt(raw?: string | null, max = 140): string {
  const text = decodeBasicEntities(
    (raw || '')
      .replace(/<!--[\s\S]*?-->/g, ' ')
      .replace(/<[^>]*>/g, ' ')
      .replace(/[#*_>`~\[\]()]/g, ' ')
      .replace(/\s+/g, ' ')
      .trim(),
  )
  return text.length > max ? `${text.slice(0, max)}…` : text
}

function splitDiffLines(text: string): string[] {
  const normalized = (text || '').replace(/\r\n?/g, '\n').replace(/\s+$/, '')
  if (!normalized) return []
  return normalized.split('\n')
}

/**
 * 旧 → 新 的行级差异（LCS）。用于预览历史版本时回答「和当前版本差在哪」。
 * 超大文本（任一侧 > 400 行）退化为按行集合的增删，避免 O(n·m) 内存爆炸。
 */
export function diffWikiText(oldText: string, newText: string): WikiDiffLine[] {
  const a = splitDiffLines(oldText)
  const b = splitDiffLines(newText)
  const MAX = 400
  if (a.length > MAX || b.length > MAX) {
    const oldSet = new Set(a)
    const newSet = new Set(b)
    const out: WikiDiffLine[] = []
    for (const line of a) if (!newSet.has(line)) out.push({ type: 'removed', text: line })
    for (const line of b) if (!oldSet.has(line)) out.push({ type: 'added', text: line })
    return out
  }
  const n = a.length
  const m = b.length
  const dp: Uint32Array[] = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1))
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const out: WikiDiffLine[] = []
  let i = 0
  let j = 0
  while (i < n && j < m) {
    if (a[i] === b[j]) {
      out.push({ type: 'same', text: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ type: 'removed', text: a[i] })
      i++
    } else {
      out.push({ type: 'added', text: b[j] })
      j++
    }
  }
  while (i < n) out.push({ type: 'removed', text: a[i++] })
  while (j < m) out.push({ type: 'added', text: b[j++] })
  return out
}

/** 版本差异统计：变化行数（新增/删除），用于标题处的「共 N 处变化」。 */
export function diffWikiStats(lines: WikiDiffLine[]): { added: number; removed: number } {
  let added = 0
  let removed = 0
  for (const l of lines) {
    if (l.type === 'added') added++
    else if (l.type === 'removed') removed++
  }
  return { added, removed }
}
