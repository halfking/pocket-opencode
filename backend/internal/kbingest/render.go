package kbingest

import (
	"fmt"
	stdhtml "html"
	"regexp"
	"strings"
	"time"
	"unicode"

	nethtml "golang.org/x/net/html"
)

// 笔记渲染的硬边界（与 memora 侧契约对齐）：
//   - 标题 ≤ 500 runes（memora maxTitleRunes）；
//   - tag 字形 ^[\p{L}\p{N} _\-]{1,50}$（memora tagPattern，冒号非法）；
//   - HTML ≤ 2 MiB（memora MaxHTMLInputBytes），正文先截断到 180 KiB
//     文本（最坏情况全转义成 &amp; 也约 1.1 MiB，留足元数据余量）。
const (
	maxTitleRunes     = 500
	memoraTagMaxRunes = 50
	maxBodyTextBytes  = 180 * 1024
	maxPayloadBytes   = 8 * 1024

	TagEmail        = "msg-email"
	TagRSS          = "msg-rss"
	TagNotification = "msg-notification"

	sensitivePlaceholder = "敏感内容未入库（命中敏感过滤，未写入摘要与正文）"
)

// tagPattern 与 memora internal/notebook/service.go 的 tagPattern 逐字一致。
var tagPattern = regexp.MustCompile(`^[\p{L}\p{N} _\-]{1,50}$`)

// sensitivePatterns 是默认敏感过滤：验证码 / OTP / 密码重置 / 支付或身份
// 校验类。命中后笔记只保留元数据（标题 + 来源 + 时间），不写摘要与正文。
// 日志永不打印正文（本包只打消息 ID 与错误摘要）。
var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:one[- ]time\s+(?:password|passcode|code)|otp|passcode|verification\s+code|verify\s+code|security\s+code|login\s+code|sign[- ]in\s+code|confirmation\s+code)\b`),
	regexp.MustCompile(`(?i)\b(?:password\s+reset|reset\s+(?:your\s+)?password|forgot\s+(?:your\s+)?password|recover\s+(?:your\s+)?password|change\s+(?:your\s+)?password)\b`),
	regexp.MustCompile(`验证码|校验码|动态码|动态密码|短信验证|短信密码|重置密码|找回密码|密码重置|重设密码|修改密码`),
	regexp.MustCompile(`(?i)\b(?:bank|card|payment|identity|two[- ]factor|2fa)\s*verification\b|银行.{0,4}验证|支付.{0,4}验证|身份验证`),
}

// IsSensitive 判断文本是否命中默认敏感过滤（验证码 / 密码重置 / 支付校验）。
func IsSensitive(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, re := range sensitivePatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// truncateRunes 按 rune 截断，超长时以「…」收尾（总长不超过 max）。
func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func truncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}

// sanitizeTag 把任意文本清洗成 memora 合法 tag：仅保留字母/数字/`_`/`-`，
// 其余字符折叠为单个空格，首尾空格去掉，按 rune 截断到 50。
// 清洗后不满足 tagPattern（空串等）返回空串，调用方丢弃。
func sanitizeTag(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	n := 0
	pendingSpace := false
	for _, r := range raw {
		ok := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
		if ok {
			if pendingSpace && n > 0 {
				if n >= memoraTagMaxRunes {
					break
				}
				b.WriteByte(' ')
				n++
			}
			pendingSpace = false
			if n >= memoraTagMaxRunes {
				break
			}
			b.WriteRune(r)
			n++
			continue
		}
		pendingSpace = true
	}
	out := strings.TrimSpace(b.String())
	if out == "" || !tagPattern.MatchString(out) {
		return ""
	}
	return out
}

func workspaceTag(ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		ws = "default"
	}
	return sanitizeTag("ws-" + ws)
}

// noteTags 组装一条沉淀笔记的 tag 列表（来源 + workspace 元数据 + 附加）。
func noteTags(sourceTag, workspaceID string, extra ...string) []string {
	out := make([]string, 0, 2+len(extra))
	seen := map[string]bool{}
	add := func(t string) {
		t = sanitizeTag(t)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	add(sourceTag)
	add(workspaceTag(workspaceID))
	for _, t := range extra {
		add(t)
	}
	return out
}

// plainTextToHTML 把纯文本渲染成 memora 白名单内的 HTML（只有 p/br；
// 全量转义 & < > " '）。空行分段、段内换行用 <br>。
func plainTextToHTML(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ToValidUTF8(text, "")
	text = truncateBytes(text, maxBodyTextBytes)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	var b strings.Builder
	para := make([]string, 0, 16)
	flush := func() {
		if len(para) == 0 {
			return
		}
		b.WriteString("<p>")
		for i, line := range para {
			if i > 0 {
				b.WriteString("<br>")
			}
			b.WriteString(stdhtml.EscapeString(line))
		}
		b.WriteString("</p>")
		para = para[:0]
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		para = append(para, line)
		if b.Len() > maxBodyTextBytes*4 {
			break
		}
	}
	flush()
	return b.String()
}

// stripHTML 把 RSS 的 HTML 正文剥成纯文本（丢弃 script/style/head，
// 块级标签处换行）。不保留任何原 HTML 标签——写进 memora 的 HTML 只由
// 本包用转义后的纯文本重建。
func stripHTML(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	z := nethtml.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	skip := 0
	block := map[string]bool{
		"p": true, "div": true, "br": true, "li": true, "ul": true, "ol": true,
		"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"tr": true, "blockquote": true, "pre": true, "hr": true, "table": true,
	}
	for {
		tt := z.Next()
		if tt == nethtml.ErrorToken {
			break
		}
		switch tt {
		case nethtml.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		case nethtml.StartTagToken, nethtml.EndTagToken, nethtml.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if tt == nethtml.StartTagToken {
				if tag == "script" || tag == "style" || tag == "noscript" || tag == "head" {
					skip++
				}
			}
			if tt == nethtml.EndTagToken {
				if (tag == "script" || tag == "style" || tag == "noscript" || tag == "head") && skip > 0 {
					skip--
				}
			}
			if block[tag] {
				b.WriteByte('\n')
			}
		}
	}
	// 压缩连续空行
	lines := strings.Split(b.String(), "\n")
	out := make([]string, 0, len(lines))
	prevBlank := false
	for _, ln := range lines {
		ln = strings.TrimRight(ln, " \t")
		blank := strings.TrimSpace(ln) == ""
		if blank {
			if prevBlank {
				continue
			}
			out = append(out, "")
		} else {
			out = append(out, ln)
		}
		prevBlank = blank
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// escapeURL 只放行 http/https 链接（其他协议不写进 href，免得 javascript: 等）。
func safeHTTPURL(raw string) string {
	u := strings.TrimSpace(raw)
	l := strings.ToLower(u)
	if strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
		return u
	}
	return ""
}

func linkHTML(url, label string) string {
	u := safeHTTPURL(url)
	if u == "" {
		return stdhtml.EscapeString(label)
	}
	if strings.TrimSpace(label) == "" {
		label = u
	}
	return fmt.Sprintf(`<a href="%s">%s</a>`, stdhtml.EscapeString(u), stdhtml.EscapeString(label))
}

// metaLine 输出一行元数据段落 `<p><strong>标签：</strong>值</p>`。
func metaLine(b *strings.Builder, label, value string) {
	value = strings.TrimSpace(value)
	if value == "" || value == "-" {
		return
	}
	b.WriteString("<p><strong>")
	b.WriteString(stdhtml.EscapeString(label))
	b.WriteString("：</strong>")
	b.WriteString(stdhtml.EscapeString(value))
	b.WriteString("</p>")
}

// ─── 三类来源的笔记草稿 ──────────────────────────────────────────────────

// NoteDraft 是一条待写入 memora 的笔记草稿。
type NoteDraft struct {
	Title     string
	HTML      string
	Tags      []string
	Sensitive bool
}

// EmailDraftInput 是构建邮件沉淀笔记的输入。
type EmailDraftInput struct {
	Subject     string
	FromAddress string
	FromName    string
	ToAddresses string
	Snippet     string
	AISummary   string
	FolderName  string
	WorkspaceID string
	Date        int64
	// Body 是已解密缓存的正文展示文本；空 = 未缓存/未读取。
	Body string
	// BodyPolicy 为 EmailBodyCachedBody 或 EmailBodyMetadata。
	BodyPolicy string
	// SensitiveFilter 为 false 时跳过敏感过滤（用户显式关闭）。
	SensitiveFilter bool
}

func formatUnixTime(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func formatTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// BuildEmailDraft 构建一封邮件的沉淀笔记。
func BuildEmailDraft(in EmailDraftInput) NoteDraft {
	subject := strings.TrimSpace(in.Subject)
	from := strings.TrimSpace(in.FromName)
	addr := strings.TrimSpace(in.FromAddress)
	if from != "" && addr != "" && !strings.Contains(from, addr) {
		from = from + " <" + addr + ">"
	} else if from == "" {
		from = addr
	}
	fallback := from
	if fallback == "" {
		fallback = "未知发件人"
	}
	if ts := formatUnixTime(in.Date); ts != "" {
		fallback = fallback + " · " + ts
	}
	rawTitle := subject
	if rawTitle == "" {
		rawTitle = fallback
	}
	title := truncateRunes("[邮件] "+rawTitle, maxTitleRunes)

	allText := strings.Join([]string{in.Subject, in.Snippet, in.AISummary, in.Body}, "\n")
	sensitive := in.SensitiveFilter && IsSensitive(allText)

	var b strings.Builder
	b.WriteString("<p><strong>来源：</strong>邮件（pocket 消息沉淀）</p>")
	metaLine(&b, "发件人", from)
	metaLine(&b, "收件人", in.ToAddresses)
	metaLine(&b, "时间", formatUnixTime(in.Date))
	metaLine(&b, "目录", in.FolderName)
	metaLine(&b, "工作区", in.WorkspaceID)

	if sensitive {
		b.WriteString("<hr/><p>")
		b.WriteString(sensitivePlaceholder)
		b.WriteString("</p>")
	} else {
		metaLine(&b, "AI 摘要", in.AISummary)
		metaLine(&b, "摘要", in.Snippet)
		b.WriteString("<hr/>")
		body := strings.TrimSpace(in.Body)
		switch {
		case strings.TrimSpace(in.BodyPolicy) == EmailBodyMetadata:
			b.WriteString("<p>（仅元数据模式：正文未入库）</p>")
		case body != "":
			b.WriteString(plainTextToHTML(body))
		default:
			b.WriteString("<p>（正文未缓存/已清空：仅沉淀元数据与摘要）</p>")
		}
	}

	extra := make([]string, 0, 1)
	if f := sanitizeTag("folder-" + in.FolderName); f != "" && strings.TrimSpace(in.FolderName) != "" {
		extra = append(extra, f)
	}
	return NoteDraft{
		Title:     title,
		HTML:      b.String(),
		Tags:      noteTags(TagEmail, in.WorkspaceID, extra...),
		Sensitive: sensitive,
	}
}

// RSSDraftInput 是构建 RSS 条目沉淀笔记的输入。
type RSSDraftInput struct {
	Title       string
	URL         string
	Author      string
	Summary     string
	Content     string // RSS 原文 HTML，会先剥成纯文本
	SourceTitle string
	SourceURL   string
	WorkspaceID string
	PublishedAt *time.Time
	// SensitiveFilter 为 false 时跳过敏感过滤。
	SensitiveFilter bool
}

// BuildRSSDraft 构建一条 RSS 条目的沉淀笔记。
func BuildRSSDraft(in RSSDraftInput) NoteDraft {
	link := safeHTTPURL(in.URL)
	titleText := strings.TrimSpace(in.Title)
	if titleText == "" {
		titleText = link
	}
	if titleText == "" {
		titleText = "无标题条目"
	}
	title := truncateRunes("[RSS] "+titleText, maxTitleRunes)

	contentText := stripHTML(in.Content)
	allText := strings.Join([]string{in.Title, in.Summary, contentText}, "\n")
	sensitive := in.SensitiveFilter && IsSensitive(allText)

	var b strings.Builder
	src := strings.TrimSpace(in.SourceTitle)
	if src == "" {
		src = "RSS"
	}
	b.WriteString("<p><strong>来源：</strong>RSS · ")
	b.WriteString(stdhtml.EscapeString(src))
	b.WriteString("</p>")
	metaLine(&b, "作者", in.Author)
	metaLine(&b, "发布时间", formatTimePtr(in.PublishedAt))
	if s := safeHTTPURL(in.SourceURL); s != "" && s != link {
		b.WriteString("<p><strong>站点：</strong>")
		b.WriteString(linkHTML(s, s))
		b.WriteString("</p>")
	}
	metaLine(&b, "工作区", in.WorkspaceID)
	b.WriteString("<hr/>")
	if link != "" {
		b.WriteString("<p><strong>原文：</strong>")
		b.WriteString(linkHTML(link, link))
		b.WriteString("</p>")
	}

	if sensitive {
		b.WriteString("<p>")
		b.WriteString(sensitivePlaceholder)
		b.WriteString("</p>")
	} else {
		if s := strings.TrimSpace(in.Summary); s != "" {
			metaLine(&b, "摘要", s)
		}
		if strings.TrimSpace(contentText) != "" {
			b.WriteString(plainTextToHTML(contentText))
		}
	}
	return NoteDraft{
		Title:     title,
		HTML:      b.String(),
		Tags:      noteTags(TagRSS, in.WorkspaceID),
		Sensitive: sensitive,
	}
}

// NotificationDraftInput 是构建通知沉淀笔记的输入。
type NotificationDraftInput struct {
	Source      string
	Kind        string
	Title       string
	Body        string
	Payload     string
	Priority    string
	WorkspaceID string
	CreatedAt   int64
	// SensitiveFilter 为 false 时跳过敏感过滤。
	SensitiveFilter bool
}

// BuildNotificationDraft 构建一条系统通知的沉淀笔记。
func BuildNotificationDraft(in NotificationDraftInput) NoteDraft {
	titleText := strings.TrimSpace(in.Title)
	if titleText == "" {
		titleText = strings.TrimSpace(in.Kind)
	}
	if titleText == "" {
		titleText = strings.TrimSpace(in.Source)
	}
	if titleText == "" {
		titleText = "系统通知"
	}
	title := truncateRunes("[通知] "+titleText, maxTitleRunes)

	sensitive := in.SensitiveFilter && IsSensitive(strings.Join([]string{in.Title, in.Body, in.Payload}, "\n"))

	var b strings.Builder
	b.WriteString("<p><strong>来源：</strong>通知")
	if s := strings.TrimSpace(in.Source); s != "" {
		b.WriteString(" · ")
		b.WriteString(stdhtml.EscapeString(s))
	}
	if k := strings.TrimSpace(in.Kind); k != "" {
		b.WriteString(" / ")
		b.WriteString(stdhtml.EscapeString(k))
	}
	b.WriteString("</p>")
	metaLine(&b, "优先级", in.Priority)
	metaLine(&b, "时间", formatUnixTime(in.CreatedAt))
	metaLine(&b, "工作区", in.WorkspaceID)
	if payload := strings.TrimSpace(in.Payload); payload != "" && payload != "null" {
		payload = truncateBytes(payload, maxPayloadBytes)
		b.WriteString("<p><strong>载荷：</strong><code>")
		b.WriteString(stdhtml.EscapeString(payload))
		b.WriteString("</code></p>")
	}
	b.WriteString("<hr/>")
	if sensitive {
		b.WriteString("<p>")
		b.WriteString(sensitivePlaceholder)
		b.WriteString("</p>")
	} else if body := strings.TrimSpace(in.Body); body != "" {
		b.WriteString(plainTextToHTML(body))
	} else {
		b.WriteString("<p>（无正文）</p>")
	}
	return NoteDraft{
		Title:     title,
		HTML:      b.String(),
		Tags:      noteTags(TagNotification, in.WorkspaceID),
		Sensitive: sensitive,
	}
}
