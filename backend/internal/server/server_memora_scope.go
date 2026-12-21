package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// memoraSourceNoteTagPrefix 是同步时打在 memora 笔记上的定位 tag 前缀
// （见 memoraSyncNoteTag）。从 tag 可反查来源 pocket 笔记 ID，供前端
// 「定位到本机笔记」与跨端跳转使用。
const memoraSourceNoteTagPrefix = "sync:openpocket:note:"

// memoraSourceNoteIDFromTags 从 memora 笔记 tags 中解析来源 pocket 笔记 ID；
// 没有同步来源 tag 时返回空串（纯云端笔记或他处导入的笔记）。
func memoraSourceNoteIDFromTags(tags []string) string {
	for _, t := range tags {
		if strings.HasPrefix(t, memoraSourceNoteTagPrefix) {
			if id := strings.TrimPrefix(t, memoraSourceNoteTagPrefix); id != "" {
				return id
			}
		}
	}
	return ""
}

// memoraVisibleTags 过滤内部同步 tag（sync:openpocket:* 与来源标注
// openpocket），只保留用户可读标签——结构树/标签筛选只该展示用户标签。
func memoraVisibleTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if t == memoraSyncSourceTag || strings.HasPrefix(t, "sync:openpocket:") {
			continue
		}
		out = append(out, t)
	}
	return out
}
