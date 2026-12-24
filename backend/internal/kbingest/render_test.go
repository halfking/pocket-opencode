package kbingest

import (
	"strings"
	"testing"
	"time"
)

func TestDefaultSettingsMatchAgreedDefaults(t *testing.T) {
	st := DefaultSettings()
	if !st.Enabled || !st.EmailEnabled || !st.RSSEnabled || !st.NotificationEnabled {
		t.Fatalf("defaults must enable all sources, got %+v", st)
	}
	if st.EmailBody != EmailBodyCachedBody {
		t.Fatalf("default email_body = %q, want %q", st.EmailBody, EmailBodyCachedBody)
	}
	if st.BackfillDays != 90 {
		t.Fatalf("default backfill_days = %d, want 90", st.BackfillDays)
	}
	if !st.SensitiveFilter {
		t.Fatal("default sensitive_filter must be on")
	}
	if err := ValidateSettings(st); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
}

func TestValidateSettings(t *testing.T) {
	base := DefaultSettings()
	cases := []struct {
		name    string
		mutate  func(*Settings)
		wantErr bool
	}{
		{"metadata ok", func(s *Settings) { s.EmailBody = EmailBodyMetadata }, false},
		{"bad body policy", func(s *Settings) { s.EmailBody = "imap" }, true},
		{"zero backfill (all)", func(s *Settings) { s.BackfillDays = 0 }, false},
		{"max backfill", func(s *Settings) { s.BackfillDays = maxBackfillDays }, false},
		{"negative backfill", func(s *Settings) { s.BackfillDays = -1 }, true},
		{"too large backfill", func(s *Settings) { s.BackfillDays = maxBackfillDays + 1 }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := base
			tc.mutate(&st)
			err := ValidateSettings(st)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestSanitizeTag(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"msg-email", "msg-email"},
		{"ws-default", "ws-default"},
		{"folder-工作 目录", "folder-工作 目录"},
		{"folder:a/b", "folder a b"},
		{"  :::  ", ""},
		{"", ""},
		{"a" + strings.Repeat("b", 80), "a" + strings.Repeat("b", 49)},
	}
	for _, tc := range cases {
		got := sanitizeTag(tc.in)
		if got != tc.want {
			t.Fatalf("sanitizeTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got != "" && !tagPattern.MatchString(got) {
			t.Fatalf("sanitizeTag(%q) = %q violates memora tag pattern", tc.in, got)
		}
	}
}

func TestNoteTagsAlwaysValid(t *testing.T) {
	tags := noteTags(TagEmail, "team:alpha", "folder-收件箱/重要")
	for _, tg := range tags {
		if !tagPattern.MatchString(tg) {
			t.Fatalf("tag %q violates memora pattern", tg)
		}
	}
	joined := strings.Join(tags, ",")
	if !strings.Contains(joined, "msg-email") {
		t.Fatalf("missing msg-email tag: %v", tags)
	}
	if !strings.Contains(joined, "ws-team alpha") {
		t.Fatalf("workspace tag should sanitize illegal chars, got %v", tags)
	}
}

func TestIsSensitive(t *testing.T) {
	hit := []string{
		"Your verification code is 123456",
		"Here is your one-time password: 987654",
		"Password reset requested for your account",
		"【某银行】您的验证码是 445566，5 分钟内有效",
		"请点击链接重置密码",
		"Security code: 778899",
		"2FA verification required",
	}
	for _, s := range hit {
		if !IsSensitive(s) {
			t.Errorf("IsSensitive(%q) = false, want true", s)
		}
	}
	miss := []string{
		"Monthly newsletter: product updates",
		"Order #12345 has shipped",
		"",
		"会议纪要：讨论了下季度计划",
	}
	for _, s := range miss {
		if IsSensitive(s) {
			t.Errorf("IsSensitive(%q) = true, want false", s)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	long := strings.Repeat("长", 600)
	got := truncateRunes(long, maxTitleRunes)
	if n := len([]rune(got)); n > maxTitleRunes {
		t.Fatalf("truncated title has %d runes, want <= %d", n, maxTitleRunes)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated title should end with ellipsis: %q", got[len(got)-3:])
	}
	if truncateRunes("  短标题  ", 10) != "短标题" {
		t.Fatal("short title should be trimmed only")
	}
}

func TestPlainTextToHTML(t *testing.T) {
	htmlOut := plainTextToHTML("line1 <b>x</b> & y\nline2\r\n\r\nsecond para")
	if strings.Contains(htmlOut, "<b>") {
		t.Fatalf("raw HTML must be escaped: %s", htmlOut)
	}
	if !strings.Contains(htmlOut, "line1 &lt;b&gt;x&lt;/b&gt; &amp; y<br>line2") {
		t.Fatalf("unexpected escaping/line break: %s", htmlOut)
	}
	if !strings.Contains(htmlOut, "<p>second para</p>") {
		t.Fatalf("blank line should split paragraphs: %s", htmlOut)
	}
	if plainTextToHTML("   \n\n  ") != "" {
		t.Fatal("blank text should render empty")
	}
}

func TestEmailDraftCachedBodyAndMeta(t *testing.T) {
	d := BuildEmailDraft(EmailDraftInput{
		Subject:         "Quarterly report",
		FromAddress:     "a@example.com",
		FromName:        "Alice",
		ToAddresses:     "me@example.com",
		Snippet:         "summary line",
		AISummary:       "AI says hi",
		FolderName:      "INBOX",
		WorkspaceID:     "ws-1",
		Date:            1700000000,
		Body:            "Body <b>raw</b>\n\nSecond body paragraph",
		BodyPolicy:      EmailBodyCachedBody,
		SensitiveFilter: true,
	})
	if d.Sensitive {
		t.Fatal("normal email must not be sensitive")
	}
	if d.Title != "[邮件] Quarterly report" {
		t.Fatalf("title = %q", d.Title)
	}
	for _, want := range []string{
		"邮件（pocket 消息沉淀）", "Alice &lt;a@example.com&gt;", "me@example.com",
		"AI says hi", "summary line", "Body &lt;b&gt;raw&lt;/b&gt;",
		"Second body paragraph", "ws-1", "INBOX",
	} {
		if !strings.Contains(d.HTML, want) {
			t.Errorf("email HTML missing %q:\n%s", want, d.HTML)
		}
	}
	if strings.Contains(d.HTML, "<b>raw</b>") {
		t.Fatal("email body HTML must be escaped")
	}
	if got := strings.Join(d.Tags, ","); !strings.Contains(got, "msg-email") || !strings.Contains(got, "ws-ws-1") {
		t.Fatalf("tags = %v", d.Tags)
	}
}

func TestEmailDraftSensitiveOmitsContent(t *testing.T) {
	d := BuildEmailDraft(EmailDraftInput{
		Subject:         "您的验证码 482913",
		FromAddress:     "noreply@bank.example",
		Snippet:         "验证码 482913 将在 10 分钟内失效",
		AISummary:       "验证码通知",
		WorkspaceID:     "default",
		Date:            1700000000,
		Body:            "这是正文里的验证码 482913",
		BodyPolicy:      EmailBodyCachedBody,
		SensitiveFilter: true,
	})
	if !d.Sensitive {
		t.Fatal("OTP email must be flagged sensitive")
	}
	if !strings.Contains(d.HTML, sensitivePlaceholder) {
		t.Fatalf("expected placeholder in HTML: %s", d.HTML)
	}
	for _, forbidden := range []string{"482913", "AISummary", "验证码通知", "这是正文"} {
		if strings.Contains(d.HTML, forbidden) {
			t.Errorf("sensitive note HTML must not contain %q:\n%s", forbidden, d.HTML)
		}
	}
	// 标题按方案保留（只写标题 + 来源 + 敏感占位）。
	if !strings.Contains(d.Title, "您的验证码") {
		t.Fatalf("title should keep subject: %q", d.Title)
	}
}

func TestEmailDraftSensitiveFilterOffKeepsBody(t *testing.T) {
	d := BuildEmailDraft(EmailDraftInput{
		Subject:         "Your verification code 123456",
		WorkspaceID:     "default",
		Body:            "verification code 123456",
		BodyPolicy:      EmailBodyCachedBody,
		SensitiveFilter: false,
	})
	if d.Sensitive {
		t.Fatal("sensitive filter off must not flag")
	}
	if !strings.Contains(d.HTML, "verification code 123456") {
		t.Fatalf("body should be written when filter off: %s", d.HTML)
	}
}

func TestEmailDraftMetadataPolicyAndUncachedBody(t *testing.T) {
	meta := BuildEmailDraft(EmailDraftInput{
		Subject: "Newsletter", WorkspaceID: "default",
		BodyPolicy: EmailBodyMetadata, SensitiveFilter: true,
		Body: "should not appear",
	})
	if !strings.Contains(meta.HTML, "仅元数据模式") {
		t.Fatalf("metadata policy placeholder missing: %s", meta.HTML)
	}
	if strings.Contains(meta.HTML, "should not appear") {
		t.Fatal("metadata policy must not embed body")
	}
	uncached := BuildEmailDraft(EmailDraftInput{
		Subject: "Newsletter", WorkspaceID: "default",
		BodyPolicy: EmailBodyCachedBody, SensitiveFilter: true,
	})
	if !strings.Contains(uncached.HTML, "正文未缓存") {
		t.Fatalf("uncached placeholder missing: %s", uncached.HTML)
	}
}

func TestRSSDraftStripsHTMLAndInvalidLinks(t *testing.T) {
	pub := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	d := BuildRSSDraft(RSSDraftInput{
		Title:           "Big News",
		URL:             "https://example.com/post",
		Author:          "Bob",
		Summary:         "short summary",
		Content:         `<p>Hello <b>world</b></p><script>alert(1)</script><style>p{}</style><p>Second</p>`,
		SourceTitle:     "Example Feed",
		SourceURL:       "javascript:alert(2)",
		WorkspaceID:     "team-a",
		PublishedAt:     &pub,
		SensitiveFilter: true,
	})
	if d.Sensitive {
		t.Fatal("normal RSS item must not be sensitive")
	}
	if d.Title != "[RSS] Big News" {
		t.Fatalf("title = %q", d.Title)
	}
	for _, want := range []string{"Example Feed", "short summary", "Hello world", "Second", "https://example.com/post", "2026-12-20T10:00:00Z", "team-a"} {
		if !strings.Contains(d.HTML, want) {
			t.Errorf("RSS HTML missing %q:\n%s", want, d.HTML)
		}
	}
	for _, forbidden := range []string{"<script", "alert(1)", "p{}", "javascript:", "<b>world</b>"} {
		if strings.Contains(d.HTML, forbidden) {
			t.Errorf("RSS HTML must not contain %q:\n%s", forbidden, d.HTML)
		}
	}
	tags := strings.Join(d.Tags, ",")
	if !strings.Contains(tags, "msg-rss") || !strings.Contains(tags, "ws-team-a") {
		t.Fatalf("tags = %v", d.Tags)
	}
}

func TestRSSDraftSensitive(t *testing.T) {
	d := BuildRSSDraft(RSSDraftInput{
		Title:           "Account alert",
		URL:             "https://example.com/a",
		Content:         "<p>重置密码链接如下</p>",
		WorkspaceID:     "default",
		SensitiveFilter: true,
	})
	if !d.Sensitive || !strings.Contains(d.HTML, sensitivePlaceholder) || strings.Contains(d.HTML, "重置密码链接如下") {
		t.Fatalf("sensitive RSS draft wrong: %+v", d)
	}
}

func TestNotificationDraft(t *testing.T) {
	d := BuildNotificationDraft(NotificationDraftInput{
		Source:          "task",
		Kind:            "task.completed",
		Title:           "任务完成",
		Body:            "第一行\n第二行",
		Payload:         `{"taskId":"t1"}`,
		Priority:        "high",
		WorkspaceID:     "default",
		CreatedAt:       1700000000,
		SensitiveFilter: true,
	})
	if d.Sensitive {
		t.Fatal("normal notification must not be sensitive")
	}
	if d.Title != "[通知] 任务完成" {
		t.Fatalf("title = %q", d.Title)
	}
	for _, want := range []string{"task", "task.completed", "high", "第一行<br>第二行", "2023-11-14T22:13:20Z"} {
		if !strings.Contains(d.HTML, want) {
			t.Errorf("notification HTML missing %q:\n%s", want, d.HTML)
		}
	}
	if strings.Contains(d.HTML, `{"taskId":"t1"}`) {
		t.Fatal("payload should be HTML-escaped")
	}
	if !strings.Contains(d.HTML, "&#34;taskId&#34;") {
		t.Fatalf("expected escaped payload, got %s", d.HTML)
	}
	tags := strings.Join(d.Tags, ",")
	if !strings.Contains(tags, "msg-notification") || !strings.Contains(tags, "ws-default") {
		t.Fatalf("tags = %v", d.Tags)
	}
}

func TestNotificationDraftSensitive(t *testing.T) {
	d := BuildNotificationDraft(NotificationDraftInput{
		Title:           "安全提醒",
		Body:            "您的验证码是 998877",
		WorkspaceID:     "default",
		SensitiveFilter: true,
	})
	if !d.Sensitive || strings.Contains(d.HTML, "998877") || !strings.Contains(d.HTML, sensitivePlaceholder) {
		t.Fatalf("sensitive notification draft wrong: %+v", d)
	}
}

func TestDraftHTMLStaysUnderMemoraLimit(t *testing.T) {
	// 最坏情况：大量 & 字符（转义膨胀 5 倍）+ 长正文。
	body := strings.Repeat("&", maxBodyTextBytes)
	d := BuildEmailDraft(EmailDraftInput{
		Subject: "Huge", WorkspaceID: "default",
		Body: body, BodyPolicy: EmailBodyCachedBody, SensitiveFilter: true,
	})
	if len(d.HTML) >= 2*1024*1024 {
		t.Fatalf("rendered HTML %d bytes exceeds memora 2MiB limit", len(d.HTML))
	}
}
