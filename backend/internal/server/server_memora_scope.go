package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// per-user memora 作用域（2026-12-22）。
//
// 背景：openpocket 是多用户应用，而 memora 的 notebook / 记忆归属隔离维度
// 是 tenant + project（不是 JWT sub）。此前 pocketd 只有一个全局
// POCKET_MEMORA_PROJECT_ID ⇒ 任何登录用户都能搜到/读到同项目里别人的云端
// 笔记与记忆（handleMemoraNoteItem 更是直接按 id 透传）。
//
// 现在改为：每个 pocket 用户派生一个确定性 memora 项目
// `pocket-u-<sha256(uid)[:20]>`，按需 CREATE（POST /api/projects，owner =
// pocketd 服务身份；409 已存在视为成功），此后该用户的所有 memora 调用
// （notebook 的 list/search/detail/sync/history/restore 与记忆的
// search/add/list）都带 X-Project-Id = 该项目。项目隔离由 memora 侧
// scopeForRead/ProjectAuthz 强制，pocketd 自身不再需要按 id 过滤。

const memoraUserProjectPrefix = "pocket-u-"

// memoraProjectForUser 由 pocket 用户 ID 派生确定性 memora 项目 ID（幂等：
// 同一用户永远同一个项目；不同用户不同项目；字符集满足 memora
// ValidateProjectID 且长度 29 ≤ 100）。
func memoraProjectForUser(uid string) string {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		uid = "local"
	}
	sum := sha256.Sum256([]byte(uid))
	return memoraUserProjectPrefix + hex.EncodeToString(sum[:])[:20]
}

// userMemoraProject 返回该 pocket 用户的 memora 项目 ID，并确保项目存在
// （成功结果缓存于 s.memoraProjects；失败不缓存，下次重试）。
func (s *Server) userMemoraProject(ctx context.Context, uid string) (string, error) {
	pid := memoraProjectForUser(uid)
	if _, ok := s.memoraProjects.Load(pid); ok {
		return pid, nil
	}
	if s.memora == nil {
		return "", fmt.Errorf("%s", memoraDisabledMsg)
	}
	if err := s.memora.EnsureProject(ctx, pid, pid); err != nil {
		return "", fmt.Errorf("ensure memora project: %w", err)
	}
	s.memoraProjects.Store(pid, struct{}{})
	return pid, nil
}

// memoraDefaultNotebookName 是同步笔记落库的默认笔记本名（结构树分组名）。
// memora v2 创建笔记强制 kb_id 属于某个已存在笔记本：用户项目里没有同名
// 笔记本时按需创建，并缓存到 s.memoraNotebooks（key=projectID）。
const memoraDefaultNotebookName = "手记"

// userMemoraNotebook 返回该 pocket 用户在 memora 项目里的默认笔记本 id
// （kb_id）：先找名为「手记」的笔记本，没有就创建一个；结果缓存。
func (s *Server) userMemoraNotebook(ctx context.Context, pid string) (string, error) {
	if v, ok := s.memoraNotebooks.Load(pid); ok {
		if id, _ := v.(string); id != "" {
			return id, nil
		}
	}
	if s.memora == nil {
		return "", fmt.Errorf("%s", memoraDisabledMsg)
	}
	list, err := s.memora.ListNotebooks(ctx, pid)
	if err != nil {
		return "", fmt.Errorf("list memora notebooks: %w", err)
	}
	id := ""
	for _, nb := range list.Items {
		if strings.TrimSpace(nb.Name) == memoraDefaultNotebookName && strings.TrimSpace(nb.ID) != "" {
			id = nb.ID
			break
		}
	}
	if id == "" {
		nb, cerr := s.memora.CreateNotebook(ctx, pid, memoraDefaultNotebookName)
		if cerr != nil {
			return "", fmt.Errorf("create memora notebook: %w", cerr)
		}
		id = nb.ID
	}
	s.memoraNotebooks.Store(pid, id)
	return id, nil
}

// memoraBookmarksNotebookName 是浏览器收藏夹导入的默认目标笔记本名。
// 重复导入同一笔记本时 memora 按固定标题更新既有笔记（不重复创建），所以
// 名字必须稳定。
const memoraBookmarksNotebookName = "浏览器收藏夹"

// userMemoraNotebookNamed 返回该 pocket 用户在 memora 项目里指定名称的
// 笔记本 id：先找同名笔记本，没有就创建一个；按 (pid,name) 缓存。
// 默认「手记」笔记本继续走 userMemoraNotebook（缓存 key 不变）。
func (s *Server) userMemoraNotebookNamed(ctx context.Context, pid, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("memora: notebook name is required")
	}
	if name == memoraDefaultNotebookName {
		return s.userMemoraNotebook(ctx, pid)
	}
	key := pid + "\x00" + name
	if v, ok := s.memoraNotebooks.Load(key); ok {
		if id, _ := v.(string); id != "" {
			return id, nil
		}
	}
	if s.memora == nil {
		return "", fmt.Errorf("%s", memoraDisabledMsg)
	}
	list, err := s.memora.ListNotebooks(ctx, pid)
	if err != nil {
		return "", fmt.Errorf("list memora notebooks: %w", err)
	}
	id := ""
	for _, nb := range list.Items {
		if strings.TrimSpace(nb.Name) == name && strings.TrimSpace(nb.ID) != "" {
			id = nb.ID
			break
		}
	}
	if id == "" {
		nb, cerr := s.memora.CreateNotebook(ctx, pid, name)
		if cerr != nil {
			return "", fmt.Errorf("create memora notebook: %w", cerr)
		}
		id = nb.ID
	}
	s.memoraNotebooks.Store(key, id)
	return id, nil
}

// ─── memora notebook tag 字形契约（2026-12-22 生产实测修正）─────────────
//
// memora 的 notebook 面在 internal/notebook/service.go 里用 tagPattern
// `^[\p{L}\p{N} _\-]{1,50}$` 校验两处：
//   - 写入：保存/更新笔记的 tags（`invalid tag ...` → 400）
//   - 读取：GET /notes?tag=<字面量>（`invalid tag filter` → 400）
//
// 因此**冒号不允许出现在 tag 里**。早期同步用的 `sync:openpocket:note:<id>`
// 在真实 memora 上必然 400（假上游之前没校验 → 单测绿而生产红，已补校验）。
// 新定位 tag 全部落在字母/数字/`-` 里：
//
//	openpocket-note-<encoded id>    明文定位 tag（可逆，id 需编码后 ≤34 字符）
//	openpocket-noteh-<sha256[:20]>  id 编码不下时的哈希定位 tag（不可逆）
//	openpocket-hash-<sha16|len>     内容指纹 tag
const (
	memoraSyncNoteTagPrefix = "openpocket-note-"  // 明文（可逆转义）定位 tag
	memoraSyncNoteRefPrefix = "openpocket-noteh-" // 哈希定位 tag（兜底）
	memoraSyncHashTagPrefix = "openpocket-hash-"  // 内容指纹 tag
	// memoraTagMaxRunes 对齐 memora tagPattern 的 1..50 长度上限。
	memoraTagMaxRunes = 50
	// memoraTagPlainIDMax 是明文定位 tag 里编码后 id 的预算（50 - 前缀 16）。
	memoraTagPlainIDMax = memoraTagMaxRunes - len(memoraSyncNoteTagPrefix)
)

// memoraNotebookTagPattern 对齐 memora 真实校验（见上方契约说明）。
var memoraNotebookTagPattern = regexp.MustCompile(`^[\p{L}\p{N} _\-]{1,50}$`)

// memoraTagEncodeID 把任意 pocket 笔记 ID 编码成 memora tag 合法字形：
// [A-Za-z0-9-] 原样保留；其余字节（含 `_` 与 UTF-8 多字节）转 `_xx`（小写
// 十六进制）。编码可逆（见 memoraTagDecodeID），且编码结果恒满足 tagPattern。
func memoraTagEncodeID(id string) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('_')
		const hexdigits = "0123456789abcdef"
		b.WriteByte(hexdigits[c>>4])
		b.WriteByte(hexdigits[c&0x0f])
	}
	return b.String()
}

// memoraTagDecodeID 解码 memoraTagEncodeID；字形非法（悬挂 `_`/非 hex）返回空串。
func memoraTagDecodeID(enc string) string {
	if enc == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(enc); i++ {
		c := enc[i]
		if c == '_' {
			if i+2 >= len(enc) {
				return ""
			}
			v, err := strconv.ParseUint(enc[i+1:i+3], 16, 8)
			if err != nil {
				return ""
			}
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// memoraSyncNoteTag 生成一条 pocket 笔记在 memora 侧的定位 tag（幂等去重的
// 锚点，也是 source_note_id 反查来源）。必须满足 memoraNotebookTagPattern。
func memoraSyncNoteTag(noteID string) string {
	noteID = strings.TrimSpace(noteID)
	if noteID != "" {
		enc := memoraTagEncodeID(noteID)
		if len(memoraSyncNoteTagPrefix)+len(enc) <= memoraTagMaxRunes {
			return memoraSyncNoteTagPrefix + enc
		}
	}
	// id 过长/为空：退化为哈希定位（仍幂等，但无法反查 source_note_id）。
	sum := sha256.Sum256([]byte(noteID))
	return memoraSyncNoteRefPrefix + hex.EncodeToString(sum[:])[:20]
}

// isInternalMemoraTag 判断是否为 pocketd 自用的内部 tag（来源标注 / 定位 /
// 内容指纹，以及历史遗留的冒号形态）——这些不该出现在用户可读标签里。
func isInternalMemoraTag(t string) bool {
	if t == memoraSyncSourceTag {
		return true
	}
	if strings.HasPrefix(t, "sync:openpocket:") { // 兼容旧版 memora 里可能残留的 tag
		return true
	}
	return strings.HasPrefix(t, memoraSyncNoteTagPrefix) ||
		strings.HasPrefix(t, memoraSyncNoteRefPrefix) ||
		strings.HasPrefix(t, memoraSyncHashTagPrefix)
}

// memoraSourceNoteIDFromTags 从 memora 笔记 tags 中解析来源 pocket 笔记 ID；
// 没有同步来源 tag（或是哈希定位 tag，id 不可逆）时返回空串。
func memoraSourceNoteIDFromTags(tags []string) string {
	for _, t := range tags {
		if strings.HasPrefix(t, memoraSyncNoteTagPrefix) {
			if id := memoraTagDecodeID(strings.TrimPrefix(t, memoraSyncNoteTagPrefix)); id != "" {
				return id
			}
			continue
		}
		// 历史形态兼容（旧共享项目里可能残留）。
		if strings.HasPrefix(t, "sync:openpocket:note:") {
			if id := strings.TrimPrefix(t, "sync:openpocket:note:"); id != "" {
				return id
			}
		}
	}
	return ""
}

// memoraVisibleTags 过滤内部同步 tag（来源标注 openpocket、定位/指纹 tag），
// 只保留用户可读标签——结构树/标签筛选只该展示用户标签。
func memoraVisibleTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if isInternalMemoraTag(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// memoraSyncTags 组装推给 memora 的完整 tag 列表：内部三个 + 用户标签
// （按 memora tagPattern 过滤非法字形、去重、封顶 MaxTags=50）。用户笔记的
// 标签可能含冒号/emoji/超长——原样推送会让整条笔记 400，这里逐条丢弃。
func memoraSyncTags(noteTagsJSON, noteTag, hashTag string) []string {
	out := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] || len(out) >= 50 || !memoraNotebookTagPattern.MatchString(t) {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	add(memoraSyncSourceTag)
	add(noteTag)
	add(hashTag)
	for _, t := range parseNoteTags(noteTagsJSON) {
		if isInternalMemoraTag(strings.TrimSpace(t)) {
			continue
		}
		add(t)
	}
	return out
}
