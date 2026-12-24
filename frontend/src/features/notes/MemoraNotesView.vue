<!--
  MemoraNotesView — 每个用户的「记忆库」视图（2026-12-22）。

  把 memora 里的笔记与记忆挂接到当前用户的笔记体系中：
    · 按结构呈现：笔记本分组 → 笔记（生命周期 / 版本 / 标签 / 来源本机笔记）
    · 全方位的检索定位：关键词 + 标签 + 笔记本 + 生命周期筛选；每条命中带
      定位面包屑（笔记本 › 生命周期 › 标签）；命中可直接定位回来源本机笔记
    · 版本管理：版本历史列表 → 预览历史版本正文 → 恢复到历史版本（新 revision）
    · 记忆分区：记忆条目列表 + 混合语义检索

  数据全部来自 /api/memora/*（pocketd 已按当前登录用户派生的 memora 项目
  隔离），本视图不需要访问本地加密库。
-->
<template>
  <div class="memora-view" data-testid="memora-view">
    <HeaderActionsPortal>
      <button
        class="hdr-action"
        type="button"
        aria-label="刷新记忆库"
        data-testid="memora-refresh"
        :disabled="loadingStructure"
        @click="refreshAll"
      >
        <span class="material-symbols-outlined" aria-hidden="true">refresh</span>
        <span class="sr-only">刷新记忆库</span>
      </button>
    </HeaderActionsPortal>

    <!-- ── 详情模式（同一页内下钻，便于真机返回与自动化断言）──────────── -->
    <template v-if="detailId">
      <div class="detail-head">
        <button class="btn-ghost" type="button" data-testid="memora-detail-back" @click="closeDetail">
          <span class="material-symbols-outlined" aria-hidden="true">arrow_back</span>
          {{ t('memoraNotes.action.back') }}
        </button>
        <div class="detail-head-right">
          <button
            v-if="detailWiki.toc.length > 1"
            class="btn-ghost"
            type="button"
            data-testid="memora-toc-open"
            @click="tocOpen = true"
          >
            <span class="material-symbols-outlined" aria-hidden="true">toc</span>
            {{ t('memoraNotes.action.toc') }}
          </button>
          <span class="detail-tag">memora</span>
        </div>
      </div>

      <div v-if="detailLoading" class="state" data-testid="memora-detail-loading">
        <Skeleton :count="3" />
      </div>
      <p v-else-if="detailError" class="state error" role="alert" data-testid="memora-detail-error">
        {{ detailError }}
      </p>
      <template v-else-if="shownDetail">
        <h2 class="detail-title" data-testid="memora-detail-title">{{ shownDetail.title || t('memoraNotes.detail.untitled') }}</h2>
        <p class="detail-locate" data-testid="memora-detail-locate">
          {{ t('memoraNotes.detail.locate') }}{{ locatePath(shownDetail) }}
        </p>
        <p class="detail-meta" data-testid="memora-detail-meta">
          <span class="badge">r{{ shownDetail.revision || shownDetail.current_version || 1 }}</span>
          <span class="badge">{{ lifecycleLabel(shownDetail.lifecycle) }}</span>
          <span v-if="shownDetail.updated_at">{{ t('memoraNotes.detail.updated', { time: fmtTime(shownDetail.updated_at) }) }}</span>
          <span v-if="readingChars > 0" data-testid="memora-detail-reading">
            {{ t('memoraNotes.detail.readingMeta', { chars: readingChars, minutes: readingMinutes }) }}
          </span>
        </p>
        <p v-if="visibleTags(shownDetail.tags).length" class="chip-row">
          <span v-for="tg in visibleTags(shownDetail.tags)" :key="tg" class="chip static">#{{ tg }}</span>
        </p>

        <p v-if="historicalPreview" class="history-banner" data-testid="memora-history-preview">
          {{ t('memoraNotes.detail.previewBanner', { rev: historicalPreview.revision }) }}
        </p>

        <!-- 新旧对比：预览历史版本时给出「（历史）→ 当前」的行级差异 -->
        <section v-if="historicalPreview" class="diff-card" data-testid="memora-history-diff">
          <div class="diff-head">
            <span class="diff-title">{{ t('memoraNotes.detail.diffTitle', { rev: currentRevision }) }}</span>
            <span v-if="visibleDiffLines.length" class="diff-stats">
              <span class="diff-stat added">{{ t('memoraNotes.detail.diffAdded', { count: diffStats.added }) }}</span>
              <span class="diff-stat removed">{{ t('memoraNotes.detail.diffRemoved', { count: diffStats.removed }) }}</span>
            </span>
          </div>
          <p v-if="!visibleDiffLines.length" class="diff-same">{{ t('memoraNotes.detail.diffSame') }}</p>
          <div v-else class="diff-lines">
            <p v-for="(line, i) in visibleDiffLines" :key="i" class="diff-line" :class="line.type">
              <span class="diff-mark" aria-hidden="true">{{ line.type === 'added' ? '+' : '−' }}</span>
              <span class="diff-text">{{ line.text }}</span>
            </p>
          </div>
        </section>

        <!-- WIKI 阅读排版：白名单清洗后的 HTML，标题自带锚点供目录跳转 -->
        <article v-if="detailWiki.html" class="wiki-content" data-testid="memora-detail-content" v-html="detailWiki.html" />
        <p v-else class="state" data-testid="memora-detail-content">{{ t('memoraNotes.detail.noContent') }}</p>

        <div class="detail-actions">
          <button
            v-if="shownDetail.source_note_id"
            class="btn"
            type="button"
            data-testid="memora-locate-local"
            @click="locateLocal(shownDetail.source_note_id || '')"
          >
            {{ t('memoraNotes.action.locateLocal') }}
          </button>
          <button class="btn" type="button" data-testid="memora-toggle-history" @click="toggleHistory">
            {{ t('memoraNotes.action.history') }}
          </button>
        </div>

        <section v-if="historyOpen" class="history" data-testid="memora-history">
          <h3 class="section-title">{{ t('memoraNotes.detail.historyTitle') }}（{{ history.length }}）</h3>
          <p v-if="historyLoading" class="state">{{ t('memoraNotes.detail.historyLoading') }}</p>
          <p v-else-if="historyError" class="state error" role="alert">{{ historyError }}</p>
          <p v-else-if="history.length === 0" class="state">{{ t('memoraNotes.detail.historyEmpty') }}</p>
          <template v-else>
            <button
              v-for="rev in history"
              :key="rev.revision"
              type="button"
              class="history-item"
              :class="{ active: historicalPreview?.revision === rev.revision }"
              :data-testid="`memora-history-rev-${rev.revision}`"
              @click="previewRevision(rev)"
            >
              <span class="history-rev">r{{ rev.revision }}</span>
              <span class="history-main">
                <span class="history-title">{{ rev.title || detail?.title || t('memoraNotes.detail.untitled') }}</span>
                <span class="history-meta">
                  {{ rev.change_type || 'update' }}
                  <template v-if="rev.changed_at"> · {{ fmtTime(rev.changed_at) }}</template>
                  <template v-if="rev.change_reason"> · {{ rev.change_reason }}</template>
                </span>
              </span>
              <span v-if="rev.revision === currentRevision" class="history-current">{{ t('memoraNotes.detail.historyCurrent') }}</span>
              <span class="history-chevron material-symbols-outlined" aria-hidden="true">chevron_right</span>
            </button>
            <button
              v-if="canRestorePreview"
              class="btn primary restore-btn"
              type="button"
              data-testid="memora-restore-btn"
              :disabled="restoring"
              @click="onRestoreClick"
            >
              {{ restoreConfirm
                ? t('memoraNotes.action.confirmRestore', { rev: historicalPreview?.revision })
                : t('memoraNotes.action.restore') }}
            </button>
          </template>
        </section>
      </template>
    </template>

    <!-- ── 列表模式 ────────────────────────────────────────────────────── -->
    <template v-else>
      <div class="tabs" role="tablist">
        <button
          class="tab"
          :class="{ active: tab === 'notes' }"
          type="button"
          role="tab"
          :aria-selected="tab === 'notes'"
          data-testid="memora-tab-notes"
          @click="switchTab('notes')"
        >{{ t('memoraNotes.tabs.notes') }}</button>
        <button
          class="tab"
          :class="{ active: tab === 'memories' }"
          type="button"
          role="tab"
          :aria-selected="tab === 'memories'"
          data-testid="memora-tab-memories"
          @click="switchTab('memories')"
        >{{ t('memoraNotes.tabs.memories') }}</button>
      </div>

      <!-- 笔记分区 -->
      <template v-if="tab === 'notes'">
        <form class="search-row" @submit.prevent="submitNoteSearch">
          <input
            v-model="q"
            class="search-input"
            type="search"
            enterkeyhint="search"
            :placeholder="t('memoraNotes.searchPlaceholder')"
            :aria-label="t('memoraNotes.searchPlaceholder')"
            data-testid="memora-note-search-input"
          />
          <button class="btn primary" type="submit" data-testid="memora-note-search-btn">
            {{ t('memoraNotes.action.search') }}
          </button>
        </form>

        <!-- 笔记本常驻横排（电子笔记本式书架）：切换笔记本是主路径，不折叠。
             第一波压缩的是「生命周期/标签」筛选，不是笔记本导航。 -->
        <div
          v-if="!searchMode && structure"
          class="chip-row scroll-x nb-row"
          role="tablist"
          :aria-label="t('memoraNotes.notebook.label')"
          data-testid="memora-notebook-filters"
        >
          <button
            class="nb-chip"
            :class="{ active: kbFilter === ALL }"
            type="button"
            role="tab"
            :aria-selected="kbFilter === ALL"
            data-testid="memora-kb-all"
            @click="setKb(ALL)"
          >
            <span class="material-symbols-outlined" aria-hidden="true">folder</span>
            {{ t('memoraNotes.filter.all') }}
          </button>
          <button
            v-for="g in (structure.groups || [])"
            :key="g.id || 'ungrouped'"
            class="nb-chip"
            :class="{ active: kbFilter === g.id }"
            type="button"
            role="tab"
            :aria-selected="kbFilter === g.id"
            :data-testid="`memora-kb-${g.id || 'ungrouped'}`"
            @click="setKb(g.id)"
          >
            <span class="material-symbols-outlined" aria-hidden="true">{{ kbFilter === g.id ? 'folder_open' : 'folder' }}</span>
            <span class="nb-name">{{ g.name }}</span>
            <span class="nb-count">{{ g.count }}</span>
          </button>
        </div>

        <!-- 排序 + 收藏夹导入：一行放下，不占额外高度。 -->
        <div class="list-toolbar">
          <div class="sort-chips" role="group" :aria-label="t('memoraNotes.sort.label')">
            <button
              type="button"
              class="sort-chip"
              :class="{ active: sortMode === 'recent' }"
              :aria-pressed="sortMode === 'recent'"
              data-testid="memora-sort-recent"
              @click="sortMode = 'recent'"
            >
              <span class="material-symbols-outlined" aria-hidden="true">schedule</span>
              {{ t('memoraNotes.sort.recent') }}
            </button>
            <button
              type="button"
              class="sort-chip"
              :class="{ active: sortMode === 'title' }"
              :aria-pressed="sortMode === 'title'"
              data-testid="memora-sort-title"
              @click="sortMode = 'title'"
            >
              <span class="material-symbols-outlined" aria-hidden="true">sort</span>
              {{ t('memoraNotes.sort.title') }}
            </button>
          </div>
          <button
            type="button"
            class="btn bm-inline"
            data-testid="memora-bookmark-inline"
            @click="openBookmarkSheet"
          >
            <span class="material-symbols-outlined" aria-hidden="true">bookmarks</span>
            {{ t('memoraNotes.action.importBookmarks') }}
          </button>
          <button
            type="button"
            class="btn bm-inline"
            data-testid="memora-link-ingest-open"
            @click="openLinkIngestSheet"
          >
            <span class="material-symbols-outlined" aria-hidden="true">link</span>
            {{ t('memoraNotes.action.linkIngest') }}
          </button>
        </div>

        <!-- 二次展开：生命周期 / 标签筛选默认收起（笔记本导航已常驻在上面）。 -->
        <button
          type="button"
          class="filter-toggle"
          :aria-expanded="filtersOpen ? 'true' : 'false'"
          data-testid="memora-filters-toggle"
          @click="filtersOpen = !filtersOpen"
        >
          <span class="material-symbols-outlined" aria-hidden="true">filter_list</span>
          <span>{{ t('notesHub.action.expandFilters') }}</span>
          <span
            v-if="lifecycleFilter !== 'all' || tagFilter !== '' || kbFilter !== ALL"
            class="filter-active-dot"
            aria-hidden="true"
          />
        </button>
        <div v-if="filtersOpen" class="filter-fold" data-testid="memora-filters-panel">
        <div class="chip-row" data-testid="memora-lifecycle-filters">
          <button
            v-for="lc in LIFECYCLES"
            :key="lc"
            class="chip"
            :class="{ active: lifecycleFilter === lc }"
            type="button"
            :data-testid="`memora-lifecycle-${lc}`"
            @click="setLifecycle(lc)"
          >{{ lifecycleLabel(lc) }}</button>
        </div>

        <div v-if="structure && structure.tags && structure.tags.length" class="chip-row scroll-x" data-testid="memora-tag-filters">
          <button
            class="chip"
            :class="{ active: tagFilter === '' }"
            type="button"
            data-testid="memora-tag-all"
            @click="setTag('')"
          >{{ t('memoraNotes.filter.all') }}</button>
          <button
            v-for="tg in structure.tags"
            :key="tg.tag"
            class="chip"
            :class="{ active: tagFilter === tg.tag }"
            type="button"
            :data-testid="`memora-tag-${tg.tag}`"
            @click="setTag(tg.tag)"
          ># {{ tg.tag }} · {{ tg.count }}</button>
        </div>
        </div>

        <p v-if="structure && !structureError" class="overview" data-testid="memora-stats">
          <span>{{ t('memoraNotes.stats.total', { count: structure.stats?.total ?? structure.total }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.active', { count: structure.stats?.active ?? 0 }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.archived', { count: structure.stats?.archived ?? 0 }) }}</span>
          <span class="dot" aria-hidden="true">·</span>
          <span>{{ t('memoraNotes.stats.notebooks', { count: structure.stats?.notebooks ?? 0 }) }}</span>
        </p>

        <p v-if="structureError" class="state error" role="alert" data-testid="memora-structure-error">
          {{ structureError }}
          <button class="btn" type="button" @click="loadStructure">{{ t('memoraNotes.action.retry') }}</button>
        </p>

        <div v-if="loadingStructure" class="state" data-testid="memora-loading">
          <Skeleton :count="3" />
        </div>

        <template v-else-if="searchMode">
          <div class="section-head">
            <p class="overview" data-testid="memora-search-count">
              {{ t('memoraNotes.search.results', { count: searchResults.length }) }}
            </p>
            <button class="btn-ghost" type="button" data-testid="memora-clear-search" @click="clearSearch">
              {{ t('memoraNotes.action.clearSearch') }}
            </button>
          </div>
          <p v-if="searchLoading" class="state">{{ t('memoraNotes.searching') }}</p>
          <p v-else-if="searchError" class="state error" role="alert">{{ searchError }}</p>
          <EmptyState
            v-else-if="filteredSearchResults.length === 0"
            icon="🔍"
            :title="t('memoraNotes.search.empty')"
            :hint="t('memoraNotes.search.emptyHint')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-search-results">
            <li v-for="n in filteredSearchResults" :key="n.id">
              <button class="note-row" type="button" :data-testid="`memora-note-${n.id}`" @click="openNote(n)">
                <span class="note-top">
                  <span class="note-title">{{ n.title || t('memoraNotes.detail.untitled') }}</span>
                  <span class="badge">r{{ n.current_version || 1 }}</span>
                </span>
                <span class="note-locate">{{ locatePath(n) }}</span>
                <span class="note-meta">
                  <span class="badge" :class="n.lifecycle || 'active'">{{ lifecycleLabel(n.lifecycle) }}</span>
                  <span v-if="n.updated_at">{{ fmtTime(n.updated_at) }}</span>
                  <span v-if="n.source_note_id" class="badge local">{{ t('memoraNotes.source.local') }}</span>
                </span>
                <span v-if="visibleTags(n.tags).length" class="note-tags">
                  <span v-for="tg in visibleTags(n.tags)" :key="tg" class="tag">#{{ tg }}</span>
                </span>
              </button>
            </li>
          </ul>
        </template>

        <template v-else>
          <template v-if="structure && structure.total === 0">
            <EmptyState
              icon="🗂️"
              :title="t('memoraNotes.empty.title')"
              :hint="t('memoraNotes.empty.hint')"
              size="sm"
            />
            <button type="button" class="btn bm-empty" data-testid="memora-empty-bookmark" @click="openBookmarkSheet">
              <span class="material-symbols-outlined" aria-hidden="true">bookmarks</span>
              {{ t('memoraNotes.action.importBookmarks') }}
            </button>
          </template>
          <EmptyState
            v-else-if="visibleGroups.length === 0"
            icon="🔍"
            :title="t('memoraNotes.search.empty')"
            :hint="t('memoraNotes.search.emptyHint')"
            size="sm"
          />
          <div v-else class="tree" data-testid="memora-structure-tree">
            <section v-for="g in visibleGroups" :key="g.id || 'ungrouped'" class="group">
              <button
                class="group-head"
                type="button"
                :data-testid="`memora-group-${g.id || 'ungrouped'}`"
                @click="toggleGroup(g.id)"
              >
                <span class="material-symbols-outlined" aria-hidden="true">
                  {{ collapsedGroups[g.id] ? 'chevron_right' : 'expand_more' }}
                </span>
                <span class="group-name">{{ g.name }}</span>
                <span class="group-count">{{ g.count }}</span>
                <span class="group-life">
                  {{ t('memoraNotes.stats.active', { count: g.lifecycles?.active ?? 0 }) }}
                  <template v-if="(g.lifecycles?.archived ?? 0) > 0">
                    · {{ t('memoraNotes.stats.archived', { count: g.lifecycles.archived }) }}
                  </template>
                </span>
              </button>
              <div v-if="!collapsedGroups[g.id]" class="group-body">
                <ul class="card-list">
                  <li v-for="n in groupNotes(g)" :key="n.id">
                    <button class="note-row" type="button" :data-testid="`memora-note-${n.id}`" @click="openNote(n)">
                      <span class="note-top">
                        <span class="note-title">{{ n.title || t('memoraNotes.detail.untitled') }}</span>
                        <span class="badge">r{{ n.current_version || 1 }}</span>
                      </span>
                      <span class="note-locate">{{ locatePath(n) }}</span>
                      <span class="note-meta">
                        <span class="badge" :class="n.lifecycle || 'active'">{{ lifecycleLabel(n.lifecycle) }}</span>
                        <span v-if="n.updated_at">{{ fmtTime(n.updated_at) }}</span>
                        <span v-if="n.source_note_id" class="badge local">{{ t('memoraNotes.source.local') }}</span>
                      </span>
                      <span v-if="visibleTags(n.tags).length" class="note-tags">
                        <span v-for="tg in visibleTags(n.tags)" :key="tg" class="tag">#{{ tg }}</span>
                      </span>
                    </button>
                  </li>
                </ul>
              </div>
            </section>
          </div>
        </template>
      </template>

      <!-- 记忆分区 -->
      <template v-else>
        <form class="search-row" @submit.prevent="submitMemorySearch">
          <input
            v-model="memoryQuery"
            class="search-input"
            type="search"
            enterkeyhint="search"
            :placeholder="t('memoraNotes.memorySearchPlaceholder')"
            :aria-label="t('memoraNotes.memorySearchPlaceholder')"
            data-testid="memora-memory-search-input"
          />
          <button class="btn primary" type="submit" data-testid="memora-memory-search-btn">
            {{ t('memoraNotes.action.search') }}
          </button>
        </form>

        <template v-if="memorySearchMode">
          <div class="section-head">
            <p class="overview" data-testid="memora-memory-search-count">
              {{ t('memoraNotes.memories.hits', { count: memoryHits.length }) }}
            </p>
            <button class="btn-ghost" type="button" data-testid="memora-memory-clear-search" @click="clearMemorySearch">
              {{ t('memoraNotes.action.clearSearch') }}
            </button>
          </div>
          <p v-if="memorySearching" class="state">{{ t('memoraNotes.searching') }}</p>
          <p v-else-if="memorySearchError" class="state error" role="alert">{{ memorySearchError }}</p>
          <EmptyState
            v-else-if="memoryHits.length === 0"
            icon="🔍"
            :title="t('memoraNotes.memories.noHits')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-memory-hits">
            <li v-for="hit in memoryHits" :key="hit.id">
              <button class="memory-card" type="button" @click="toggleMemoryExpand('hit:' + hit.id)">
                <span class="memory-content" :class="{ expanded: expandedMemory === 'hit:' + hit.id }">{{ hit.memory }}</span>
                <span class="note-meta">
                  <span class="badge">score {{ fmtScore(hit.final_score ?? hit.score) }}</span>
                </span>
              </button>
            </li>
          </ul>
        </template>

        <template v-else>
          <p v-if="memoriesLoaded" class="overview" data-testid="memora-memories-stats">
            {{ t('memoraNotes.stats.memories', { count: memoriesTotal }) }}
          </p>
          <p v-if="memoriesError" class="state error" role="alert" data-testid="memora-memories-error">
            {{ memoriesError }}
            <button class="btn" type="button" @click="loadMemories()">{{ t('memoraNotes.action.retry') }}</button>
          </p>
          <div v-if="memoriesLoading && memories.length === 0" class="state">
            <Skeleton :count="3" />
          </div>
          <EmptyState
            v-else-if="memoriesLoaded && memories.length === 0"
            icon="🧠"
            :title="t('memoraNotes.memories.empty')"
            size="sm"
          />
          <ul v-else class="card-list" data-testid="memora-memories-list">
            <li v-for="m in memories" :key="m.id">
              <button class="memory-card" type="button" @click="toggleMemoryExpand(m.id)">
                <span class="memory-top">
                  <span class="note-title">{{ m.title || memoryTitle(m) }}</span>
                  <span v-if="m.source" class="badge">{{ m.source }}</span>
                </span>
                <span class="memory-content" :class="{ expanded: expandedMemory === m.id }">{{ m.content }}</span>
                <span class="note-meta">
                  <span v-if="m.created_at">{{ fmtTime(m.created_at) }}</span>
                  <span v-if="m.layer">{{ m.layer }}</span>
                </span>
                <span v-if="visibleTags(m.tags).length" class="note-tags">
                  <span v-for="tg in visibleTags(m.tags)" :key="tg" class="tag">#{{ tg }}</span>
                </span>
              </button>
            </li>
          </ul>
          <button
            v-if="memoriesHasMore"
            class="btn load-more"
            type="button"
            data-testid="memora-memories-more"
            :disabled="memoriesLoading"
            @click="loadMoreMemories"
          >{{ t('memoraNotes.memories.loadMore') }}</button>
        </template>
      </template>
    </template>

    <!-- ── 目录（WIKI 阅读定位）────────────────────────────────────── -->
    <BottomSheet v-model="tocOpen" :title="t('memoraNotes.toc.title')" height="half">
      <p v-if="!detailWiki.toc.length" class="state">{{ t('memoraNotes.toc.empty') }}</p>
      <ul v-else class="toc-list" data-testid="memora-toc-list">
        <li v-for="item in detailWiki.toc" :key="item.id" :class="`toc-l${item.level}`">
          <button
            type="button"
            class="toc-item"
            :data-testid="`memora-toc-${item.id}`"
            @click="scrollToHeading(item.id)"
          >
            <span class="toc-text">{{ item.text }}</span>
          </button>
        </li>
      </ul>
    </BottomSheet>

    <!-- ── 浏览器收藏夹导入（选择 → 分析预览 → 导入 → 查看笔记本）───── -->
    <BottomSheet
      v-model="bookmarkOpen"
      :title="t('memoraNotes.bookmark.title')"
      height="full"
      @close="onBookmarkSheetClosed"
    >
      <div class="bm-sheet" data-testid="memora-bookmark-sheet">
        <!-- 导入完成 -->
        <template v-if="bookmarkResult">
          <div class="bm-result" data-testid="memora-bookmark-result">
            <p class="bm-result-title">
              <span class="material-symbols-outlined" aria-hidden="true">task_alt</span>
              {{ t('memoraNotes.bookmark.resultTitle') }}
            </p>
            <p class="bm-result-summary">
              {{ t('memoraNotes.bookmark.resultSummary', {
                created: bookmarkResult.created || 0,
                updated: bookmarkResult.updated || 0,
                removed: bookmarkResult.removed_total || 0,
              }) }}
            </p>
            <p v-if="bookmarkLinkIngest" class="bm-link-ingest" data-testid="memora-bookmark-link-ingest">
              <template v-if="bookmarkLinkIngest.error">
                {{ t('memoraNotes.linkIngest.enqueueError', { error: bookmarkLinkIngest.error }) }}
              </template>
              <template v-else>
                {{ t('memoraNotes.linkIngest.enqueueSummary', {
                  queued: bookmarkLinkIngest.queued,
                  deduped: bookmarkLinkIngest.deduped,
                  skipped: bookmarkLinkIngest.skipped,
                  invalid: bookmarkLinkIngest.invalid,
                }) }}
              </template>
            </p>
            <ul class="bm-plan-list">
              <li v-for="n in (bookmarkResult.notes || [])" :key="n.title" class="bm-plan-row">
                <span class="bm-plan-title">{{ n.title }}</span>
                <span class="bm-plan-meta">
                  <span class="badge" :class="n.action === 'updated' ? 'archived' : 'local'">
                    {{ n.action === 'updated' ? t('memoraNotes.bookmark.resultActionUpdated') : t('memoraNotes.bookmark.resultActionCreated') }}
                  </span>
                  <span v-if="n.revision" class="badge">r{{ n.revision }}</span>
                  <span v-if="n.bookmark_count" class="bm-muted">{{ n.bookmark_count }}</span>
                </span>
              </li>
            </ul>
            <div class="bm-actions">
              <button type="button" class="btn primary" data-testid="memora-bookmark-view" @click="viewImportedNotebook">
                {{ t('memoraNotes.bookmark.resultViewNotebook') }}
              </button>
              <button type="button" class="btn" data-testid="memora-bookmark-link-progress" @click="openLinkIngestSheet">
                {{ t('memoraNotes.linkIngest.viewProgress') }}
              </button>
              <button type="button" class="btn" data-testid="memora-bookmark-done" @click="closeBookmarkSheet">
                {{ t('memoraNotes.bookmark.close') }}
              </button>
            </div>
          </div>
        </template>

        <template v-else>
          <p v-if="!bookmarkPreviewData" class="bm-intro">{{ t('memoraNotes.bookmark.intro') }}</p>

          <!-- 选择来源：文件 或 粘贴内容 -->
          <div v-if="!bookmarkPreviewData" class="bm-pick">
            <input
              ref="bookmarkFileInput"
              class="sr-only"
              type="file"
              accept=".json,.html,.htm,application/json,text/html"
              data-testid="memora-bookmark-file"
              @change="onBookmarkFileChange"
            />
            <button type="button" class="bm-drop" data-testid="memora-bookmark-pick" @click="pickBookmarkFile">
              <span class="material-symbols-outlined" aria-hidden="true">bookmarks</span>
              <span class="bm-drop-title">
                {{ bookmarkFile
                  ? t('memoraNotes.bookmark.fileSelected', { name: bookmarkFileName || bookmarkFile.name })
                  : t('memoraNotes.bookmark.pickFile') }}
              </span>
              <span class="bm-drop-hint">JSON · HTML</span>
            </button>
            <button
              type="button"
              class="link-btn bm-paste-toggle"
              data-testid="memora-bookmark-paste-toggle"
              @click="bookmarkPasteOpen = !bookmarkPasteOpen"
            >
              {{ t('memoraNotes.bookmark.pasteToggle') }}
            </button>
            <div v-if="bookmarkPasteOpen" class="bm-paste">
              <textarea
                v-model="bookmarkPasteText"
                class="bm-textarea"
                rows="5"
                :placeholder="t('memoraNotes.bookmark.pastePlaceholder')"
                :aria-label="t('memoraNotes.bookmark.pastePlaceholder')"
                data-testid="memora-bookmark-paste"
              />
              <button type="button" class="btn" data-testid="memora-bookmark-paste-apply" @click="applyBookmarkPaste">
                {{ t('memoraNotes.bookmark.pasteApply') }}
              </button>
            </div>
          </div>

          <!-- 选项 + 分析预览 -->
          <div v-if="!bookmarkPreviewData" class="bm-section">
            <h4 class="bm-section-title">{{ t('memoraNotes.bookmark.options') }}</h4>
            <p class="bm-label">{{ t('memoraNotes.bookmark.scopeLabel') }}</p>
            <div class="bm-seg">
              <button
                type="button"
                class="bm-seg-btn"
                :class="{ active: bookmarkScope === 'all' }"
                :aria-pressed="bookmarkScope === 'all'"
                data-testid="memora-bookmark-scope-all"
                @click="bookmarkScope = 'all'"
              >{{ t('memoraNotes.bookmark.scopeAll') }}</button>
              <button
                type="button"
                class="bm-seg-btn"
                :class="{ active: bookmarkScope === 'bookmark_bar' }"
                :aria-pressed="bookmarkScope === 'bookmark_bar'"
                data-testid="memora-bookmark-scope-bar"
                @click="bookmarkScope = 'bookmark_bar'"
              >{{ t('memoraNotes.bookmark.scopeBar') }}</button>
            </div>
            <p class="bm-label">{{ t('memoraNotes.bookmark.modeLabel') }}</p>
            <div class="bm-seg wrap">
              <button
                type="button"
                class="bm-seg-btn"
                :class="{ active: bookmarkMode === 'categories' }"
                :aria-pressed="bookmarkMode === 'categories'"
                data-testid="memora-bookmark-mode-categories"
                @click="bookmarkMode = 'categories'"
              >{{ t('memoraNotes.bookmark.modeCategories') }}</button>
              <button
                type="button"
                class="bm-seg-btn"
                :class="{ active: bookmarkMode === 'overview' }"
                :aria-pressed="bookmarkMode === 'overview'"
                data-testid="memora-bookmark-mode-overview"
                @click="bookmarkMode = 'overview'"
              >{{ t('memoraNotes.bookmark.modeOverview') }}</button>
              <button
                type="button"
                class="bm-seg-btn"
                :class="{ active: bookmarkMode === 'single' }"
                :aria-pressed="bookmarkMode === 'single'"
                data-testid="memora-bookmark-mode-single"
                @click="bookmarkMode = 'single'"
              >{{ t('memoraNotes.bookmark.modeSingle') }}</button>
            </div>
            <label class="bm-check">
              <input v-model="bookmarkDedupe" type="checkbox" data-testid="memora-bookmark-dedupe" />
              <span>{{ t('memoraNotes.bookmark.dedupe') }}</span>
            </label>
            <p v-if="bookmarkError" class="bm-error" role="alert" data-testid="memora-bookmark-error">{{ bookmarkError }}</p>
            <button
              type="button"
              class="btn primary bm-primary"
              data-testid="memora-bookmark-preview-btn"
              :disabled="bookmarkPreviewing"
              @click="runBookmarkPreview"
            >
              {{ bookmarkPreviewing ? t('memoraNotes.bookmark.previewing') : t('memoraNotes.bookmark.preview') }}
            </button>
          </div>

          <!-- 分析结果 -->
          <div v-if="bookmarkPreviewData" class="bm-preview" data-testid="memora-bookmark-preview">
            <h4 class="bm-section-title">{{ t('memoraNotes.bookmark.previewTitle') }}</h4>
            <div class="bm-stats">
              <div class="bm-stat">
                <span class="bm-stat-num">{{ bookmarkPreviewData.summary?.total ?? 0 }}</span>
                <span class="bm-stat-label">{{ t('memoraNotes.bookmark.statTotal') }}</span>
              </div>
              <div class="bm-stat">
                <span class="bm-stat-num">{{ bookmarkPreviewData.summary?.unique_urls ?? 0 }}</span>
                <span class="bm-stat-label">{{ t('memoraNotes.bookmark.statUnique') }}</span>
              </div>
              <div class="bm-stat">
                <span class="bm-stat-num">{{ bookmarkPreviewData.summary?.categories ?? 0 }}</span>
                <span class="bm-stat-label">{{ t('memoraNotes.bookmark.statCategories') }}</span>
              </div>
              <div class="bm-stat">
                <span class="bm-stat-num">{{ bookmarkPreviewData.summary?.domains ?? 0 }}</span>
                <span class="bm-stat-label">{{ t('memoraNotes.bookmark.statDomains') }}</span>
              </div>
              <div class="bm-stat">
                <span class="bm-stat-num">{{ bookmarkPreviewData.summary?.duplicate_entries ?? 0 }}</span>
                <span class="bm-stat-label">{{ t('memoraNotes.bookmark.statDuplicates') }}</span>
              </div>
            </div>
            <p v-if="bookmarkPreviewData.source?.filename" class="bm-muted bm-file">
              {{ bookmarkPreviewData.source.filename }} · {{ bookmarkScopeLabel(bookmarkPreviewData.source.effective_scope) }}
            </p>

            <template v-if="bookmarkPreviewData.categories?.length">
              <p class="bm-label">{{ t('memoraNotes.bookmark.categoryList') }}</p>
              <ul class="bm-cats">
                <li v-for="c in bookmarkPreviewData.categories" :key="c.name" class="bm-cat">
                  <div class="bm-cat-top">
                    <span class="bm-cat-name">{{ c.name }}</span>
                    <span class="bm-cat-count">{{ c.count ?? 0 }}</span>
                  </div>
                  <div class="bm-cat-bar">
                    <span class="bm-cat-fill" :style="{ width: categoryShare(c) }" />
                  </div>
                </li>
              </ul>
            </template>

            <template v-if="bookmarkPreviewData.planned_notes?.length">
              <p class="bm-label">{{ t('memoraNotes.bookmark.planTitle', { count: bookmarkPreviewData.planned_notes.length }) }}</p>
              <ul class="bm-plan-list">
                <li v-for="n in bookmarkPreviewData.planned_notes" :key="n.title" class="bm-plan-row">
                  <span class="bm-plan-title">{{ n.title }}</span>
                  <span class="bm-muted">{{ n.bookmark_count ?? 0 }}</span>
                </li>
              </ul>
            </template>

            <template v-if="qualityItems.length">
              <p class="bm-label">{{ t('memoraNotes.bookmark.qualityTitle') }}</p>
              <ul class="bm-quality">
                <li v-for="q in qualityItems" :key="q.key" class="bm-quality-item">
                  <span class="material-symbols-outlined" aria-hidden="true">info</span>
                  <span>{{ q.text }}</span>
                </li>
              </ul>
            </template>

            <p v-if="bookmarkError" class="bm-error" role="alert" data-testid="memora-bookmark-error">{{ bookmarkError }}</p>
            <div class="bm-actions">
              <button
                type="button"
                class="btn primary"
                data-testid="memora-bookmark-import-btn"
                :disabled="bookmarkImporting"
                @click="runBookmarkImport"
              >
                {{ bookmarkImporting ? t('memoraNotes.bookmark.importing') : t('memoraNotes.bookmark.import') }}
              </button>
              <button
                type="button"
                class="btn"
                data-testid="memora-bookmark-reset"
                :disabled="bookmarkImporting"
                @click="resetBookmarkPreview"
              >
                {{ t('memoraNotes.bookmark.reselect') }}
              </button>
            </div>
          </div>
        </template>
      </div>
    </BottomSheet>

    <!-- ── 收藏链接逐个解析：进度 / 失败原因 / 重试 ─────────────────── -->
    <BottomSheet
      v-model="linkIngestOpen"
      :title="t('memoraNotes.linkIngest.title')"
      height="full"
      @close="onLinkIngestSheetClosed"
    >
      <div class="li-sheet" data-testid="memora-link-ingest-sheet">
        <p class="bm-intro">{{ t('memoraNotes.linkIngest.intro') }}</p>
        <div class="bm-stats li-stats" data-testid="memora-link-ingest-summary">
          <div class="bm-stat">
            <span class="bm-stat-num">{{ linkIngestSummary.total }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summaryTotal') }}</span>
          </div>
          <div class="bm-stat">
            <span class="bm-stat-num">{{ linkIngestSummary.queued }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summaryQueued') }}</span>
          </div>
          <div class="bm-stat">
            <span class="bm-stat-num">{{ linkIngestSummary.fetching }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summaryFetching') }}</span>
          </div>
          <div class="bm-stat">
            <span class="bm-stat-num">{{ linkIngestSummary.done }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summaryDone') }}</span>
          </div>
          <div class="bm-stat" :class="{ danger: linkIngestSummary.failed > 0 }">
            <span class="bm-stat-num">{{ linkIngestSummary.failed }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summaryFailed') }}</span>
          </div>
          <div class="bm-stat">
            <span class="bm-stat-num">{{ linkIngestSummary.skipped }}</span>
            <span class="bm-stat-label">{{ t('memoraNotes.linkIngest.summarySkipped') }}</span>
          </div>
        </div>
        <p v-if="linkIngestError" class="bm-error" role="alert" data-testid="memora-link-ingest-error">{{ linkIngestError }}</p>
        <div class="bm-actions">
          <button
            type="button"
            class="btn"
            data-testid="memora-link-ingest-refresh"
            :disabled="linkIngestLoading"
            @click="loadLinkIngestJobs"
          >
            {{ linkIngestLoading ? t('memoraNotes.linkIngest.loading') : t('memoraNotes.linkIngest.refresh') }}
          </button>
        </div>
        <p v-if="!linkIngestLoading && linkIngestJobs.length === 0" class="state" data-testid="memora-link-ingest-empty">
          {{ t('memoraNotes.linkIngest.empty') }}
        </p>
        <ul v-else class="li-list">
          <li v-for="job in linkIngestJobs" :key="job.id" class="li-row" data-testid="memora-link-ingest-row">
            <div class="li-row-top">
              <span class="li-title">{{ job.title || job.bookmark_title || job.url }}</span>
              <span class="badge" :class="linkStateClass(job.state)" data-testid="memora-link-ingest-state">
                {{ linkStateLabel(job.state) }}
              </span>
            </div>
            <p class="li-url">{{ job.url }}</p>
            <p v-if="job.state === 'failed' && job.last_error" class="bm-error" data-testid="memora-link-ingest-failed">
              {{ job.last_error }}
            </p>
            <div class="li-meta">
              <span v-if="job.attempts" class="bm-muted">
                {{ t('memoraNotes.linkIngest.attempts', { n: job.attempts }) }}
              </span>
              <button
                v-if="job.state === 'failed'"
                type="button"
                class="link-btn"
                :disabled="linkRetryingId === job.id"
                data-testid="memora-link-ingest-retry"
                @click="retryLinkIngest(job)"
              >
                {{ t('memoraNotes.linkIngest.retry') }}
              </button>
              <button
                v-if="job.note_id"
                type="button"
                class="link-btn"
                data-testid="memora-link-ingest-open-note"
                @click="openLinkIngestNote(job)"
              >
                {{ t('memoraNotes.linkIngest.openNote') }}
              </button>
            </div>
          </li>
        </ul>
      </div>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import HeaderActionsPortal from '../../components/layout/HeaderActionsPortal.vue'
import BottomSheet from '../../components/base/BottomSheet.vue'
import { EmptyState, Skeleton } from '../../components'
import { useToast } from '../../composables/useToast'
import { useApiError } from '../../composables/useApiError'
import { ApiError } from '../../api/http'
import {
  memoraNotesApi,
  type MemoraBookmarkImportResult,
  type MemoraBookmarkMode,
  type MemoraBookmarkPreview,
  type MemoraBookmarkScope,
  type MemoraHistory,
  type MemoraLinkIngestJob,
  type MemoraLinkIngestSummary,
  type MemoraMemoryHit,
  type MemoraMemoryItem,
  type MemoraNoteDetail,
  type MemoraNoteItem,
  type MemoraRevision,
  type MemoraStructure,
} from '../../api/memora-notes'
import { diffWikiStats, diffWikiText, renderWikiContent } from './wiki-content'

defineOptions({ name: 'MemoraNotesView' })

const { t } = useI18n()
const router = useRouter()
const toast = useToast()
const apiError = useApiError()

const ALL = '__all__'
const LIFECYCLES = ['all', 'active', 'archived', 'trash'] as const
type LifecycleFilter = (typeof LIFECYCLES)[number]

const tab = ref<'notes' | 'memories'>('notes')

// ── 笔记：结构 / 筛选 / 检索 ──────────────────────────────────────────────
const structure = ref<MemoraStructure | null>(null)
const loadingStructure = ref(false)
const structureError = ref('')
const collapsedGroups = reactive<Record<string, boolean>>({})
const lifecycleFilter = ref<LifecycleFilter>('all')
const kbFilter = ref<string>(ALL)
const tagFilter = ref('')
/** 二次展开：筛选 chips 默认收起。 */
const filtersOpen = ref(false)
/** 列表排序：最近更新（默认）/ 按标题。 */
const sortMode = ref<'recent' | 'title'>('recent')

const q = ref('')
const searchMode = ref(false)
const searchLoading = ref(false)
const searchError = ref('')
const searchResults = ref<MemoraNoteItem[]>([])

// ── 详情 + 版本管理 ──────────────────────────────────────────────────────
const detailId = ref('')
const detail = ref<MemoraNoteDetail | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
const historyOpen = ref(false)
const historyLoading = ref(false)
const historyError = ref('')
const history = ref<MemoraRevision[]>([])
const historicalPreview = ref<MemoraNoteDetail | null>(null)
const restoreConfirm = ref(0)
const restoring = ref(false)
/** WIKI 目录浮层。 */
const tocOpen = ref(false)

// ── 浏览器收藏夹导入 ─────────────────────────────────────────────────────
const bookmarkOpen = ref(false)
const bookmarkFileInput = ref<HTMLInputElement | null>(null)
const bookmarkFile = ref<File | null>(null)
const bookmarkFileName = ref('')
const bookmarkPasteOpen = ref(false)
const bookmarkPasteText = ref('')
const bookmarkScope = ref<MemoraBookmarkScope>('all')
const bookmarkMode = ref<MemoraBookmarkMode>('categories')
const bookmarkDedupe = ref(true)
const bookmarkPreviewing = ref(false)
const bookmarkPreviewData = ref<MemoraBookmarkPreview | null>(null)
const bookmarkImporting = ref(false)
const bookmarkResult = ref<MemoraBookmarkImportResult | null>(null)
const bookmarkError = ref('')

// ── 收藏链接逐个解析（进度 / 失败 / 重试）────────────────────────────────
const linkIngestOpen = ref(false)
const linkIngestLoading = ref(false)
const linkIngestError = ref('')
const linkIngestJobs = ref<MemoraLinkIngestJob[]>([])
const linkIngestSummary = ref<MemoraLinkIngestSummary>({ total: 0, queued: 0, fetching: 0, done: 0, failed: 0, skipped: 0 })
const linkRetryingId = ref('')
let linkIngestTimer: ReturnType<typeof setInterval> | null = null

// ── 记忆分区 ─────────────────────────────────────────────────────────────
const memories = ref<MemoraMemoryItem[]>([])
const memoriesLoaded = ref(false)
const memoriesLoading = ref(false)
const memoriesError = ref('')
const memoriesTotal = ref(0)
const memoriesHasMore = ref(false)
const memoriesCursor = ref('')
const memoryQuery = ref('')
const memorySearchMode = ref(false)
const memorySearching = ref(false)
const memorySearchError = ref('')
const memoryHits = ref<MemoraMemoryHit[]>([])
const expandedMemory = ref('')

// ── 展示辅助 ─────────────────────────────────────────────────────────────
/** 内部同步 tag（来源标注 openpocket + 定位 openpocket-note-* / 指纹
 * openpocket-hash-*，以及旧格式 sync:openpocket:*）不展示给用户。 */
const INTERNAL_MEMORA_TAG_PREFIXES = [
  'sync:openpocket:',
  'openpocket-note-',
  'openpocket-noteh-',
  'openpocket-hash-',
]
function visibleTags(tags?: string[]): string[] {
  return (tags || []).filter(
    (tg) => tg !== 'openpocket' && !INTERNAL_MEMORA_TAG_PREFIXES.some((p) => tg.startsWith(p)),
  )
}

function lifecycleLabel(lc?: string): string {
  const key = (lc || 'active') as 'active' | 'archived' | 'trash'
  if (key === 'archived') return t('memoraNotes.lifecycle.archived')
  if (key === 'trash') return t('memoraNotes.lifecycle.trash')
  return t('memoraNotes.lifecycle.active')
}

/** ISO 时间 → 本地化的 YYYY-MM-DD HH:mm（列表与详情共用）。 */
function fmtTime(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtScore(v?: number): string {
  if (v === undefined || v === null || Number.isNaN(v)) return '-'
  return Number(v).toFixed(2)
}

function notebookName(kbId?: string): string {
  if (!kbId) return t('memoraNotes.ungrouped')
  const hit = structure.value?.groups?.find((g) => g.id === kbId)
  if (hit && hit.id) return hit.name
  return structure.value?.groups?.find((g) => g.id === kbId)?.name || kbId
}

/** 命中的定位面包屑：笔记本 › 生命周期 › 首个用户标签。 */
function locatePath(n: Pick<MemoraNoteItem, 'kb_id' | 'lifecycle' | 'tags'>): string {
  const parts = [notebookName(n.kb_id), lifecycleLabel(n.lifecycle)]
  const tg = visibleTags(n.tags)[0]
  if (tg) parts.push(`#${tg}`)
  return parts.join(' › ')
}


// ── 笔记结构加载 ─────────────────────────────────────────────────────────
async function loadStructure() {
  loadingStructure.value = true
  structureError.value = ''
  try {
    structure.value = await memoraNotesApi.structure()
  } catch (e) {
    structureError.value = apiError(e, t('memoraNotes.loadFailed'))
  } finally {
    loadingStructure.value = false
  }
}

async function refreshAll() {
  await loadStructure()
  if (tab.value === 'memories') {
    memoriesLoaded.value = false
    await loadMemories()
  }
  if (searchMode.value) await runNoteSearch()
  if (detailId.value && detail.value) await reloadDetailHead()
}

/** 排序副本：最近更新倒序 / 标题升序。 */
function sortNotes(list: MemoraNoteItem[]): MemoraNoteItem[] {
  const arr = [...list]
  if (sortMode.value === 'title') {
    arr.sort((a, b) => (a.title || '').localeCompare(b.title || ''))
  } else {
    arr.sort((a, b) => (Date.parse(b.updated_at || '') || 0) - (Date.parse(a.updated_at || '') || 0))
  }
  return arr
}

/** 结构树按当前筛选（生命周期 / 笔记本 / 标签）过滤后的分组。 */
const visibleGroups = computed(() => {
  const groups = structure.value?.groups || []
  return groups
    .filter((g) => kbFilter.value === ALL || g.id === kbFilter.value)
    .map((g) => {
      const notes = sortNotes(g.notes.filter((n) => noteMatchesFilters(n)))
      return { ...g, notes, count: notes.length }
    })
    .filter((g) => g.notes.length > 0)
})

function noteMatchesFilters(n: MemoraNoteItem): boolean {
  if (lifecycleFilter.value !== 'all' && (n.lifecycle || 'active') !== lifecycleFilter.value) return false
  if (tagFilter.value && !visibleTags(n.tags).includes(tagFilter.value)) return false
  if (kbFilter.value !== ALL && (n.kb_id || '') !== kbFilter.value) return false
  return true
}

function groupNotes(g: { notes: MemoraNoteItem[] }): MemoraNoteItem[] {
  return g.notes
}

function toggleGroup(id: string) {
  collapsedGroups[id] = !collapsedGroups[id]
}

function setLifecycle(lc: LifecycleFilter) {
  lifecycleFilter.value = lc
  if (searchMode.value) void runNoteSearch()
}

function setKb(kb: string) {
  kbFilter.value = kb
  if (searchMode.value) void runNoteSearch()
}

function setTag(tag: string) {
  tagFilter.value = tag
  if (searchMode.value) void runNoteSearch()
}

/** 搜索结果的本地兜底过滤（未分组 kb_id='' 无法放进服务端 kb_id 参数）。 */
const filteredSearchResults = computed(() => sortNotes(searchResults.value.filter((n) => noteMatchesFilters(n))))

async function runNoteSearch() {
  if (searchLoading.value) return
  searchLoading.value = true
  searchError.value = ''
  try {
    const res = await memoraNotesApi.search({
      q: q.value.trim() || undefined,
      tag: tagFilter.value || undefined,
      kb_id: kbFilter.value !== ALL && kbFilter.value !== '' ? kbFilter.value : undefined,
      lifecycle: lifecycleFilter.value === 'all' ? 'all' : lifecycleFilter.value,
      limit: 100,
    })
    searchResults.value = res.items || []
  } catch (e) {
    searchError.value = apiError(e, t('memoraNotes.searchFailed'))
    searchResults.value = []
  } finally {
    searchLoading.value = false
  }
}

async function submitNoteSearch() {
  searchMode.value = true
  await runNoteSearch()
}

async function clearSearch() {
  q.value = ''
  searchMode.value = false
  searchError.value = ''
  searchResults.value = []
  lifecycleFilter.value = 'all'
  kbFilter.value = ALL
  tagFilter.value = ''
  if (!structure.value) await loadStructure()
}

// ── 详情 / 版本管理 ──────────────────────────────────────────────────────
let detailToken = 0

async function openNote(n: MemoraNoteItem) {
  await loadDetail(n.id)
}

async function loadDetail(id: string, revision?: number) {
  const my = ++detailToken
  detailId.value = id
  detailLoading.value = true
  detailError.value = ''
  historyOpen.value = false
  history.value = []
  historyError.value = ''
  historicalPreview.value = null
  restoreConfirm.value = 0
  try {
    const d = await memoraNotesApi.detail(id, revision)
    if (my !== detailToken) return
    detail.value = d
  } catch (e) {
    if (my !== detailToken) return
    detailError.value = apiError(e, t('memoraNotes.detailFailed'))
    detail.value = null
  } finally {
    if (my === detailToken) detailLoading.value = false
  }
}

function closeDetail() {
  detailToken++
  detailId.value = ''
  detail.value = null
  detailError.value = ''
  detailLoading.value = false
  historyOpen.value = false
  history.value = []
  historicalPreview.value = null
  restoreConfirm.value = 0
}

async function reloadDetailHead() {
  if (!detailId.value) return
  const id = detailId.value
  try {
    const d = await memoraNotesApi.detail(id)
    if (detailId.value === id) detail.value = d
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.detailFailed')))
  }
}

async function toggleHistory() {
  if (historyOpen.value) {
    historyOpen.value = false
    return
  }
  historyOpen.value = true
  await loadHistory()
}

async function loadHistory() {
  if (!detailId.value) return
  const id = detailId.value
  historyLoading.value = true
  historyError.value = ''
  try {
    const h: MemoraHistory = await memoraNotesApi.history(id, 50)
    if (detailId.value !== id) return
    history.value = h.items || []
  } catch (e) {
    if (detailId.value !== id) return
    historyError.value = apiError(e, t('memoraNotes.historyFailed'))
  } finally {
    if (detailId.value === id) historyLoading.value = false
  }
}

/** 预览某个历史版本的正文（GET detail?id&revision=rK）。 */
async function previewRevision(rev: MemoraRevision) {
  if (!detailId.value) return
  restoreConfirm.value = 0
  historicalPreview.value = null
  try {
    const snap = await memoraNotesApi.detail(detailId.value, rev.revision)
    // 预览只覆盖正文与版本元数据；head 的 title/lifecycle 仍保留，避免顶栏闪空。
    historicalPreview.value = snap
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.historyFailed')))
  }
}

const canRestorePreview = computed(() => {
  const snap = historicalPreview.value
  if (!snap || !snap.revision) return false
  const headRev = detail.value?.revision || detail.value?.current_version || 0
  return snap.revision !== headRev
})

/** 预览历史版本时，详情区显示的正文/标题（有预览用预览，否则用 head）。 */
const shownDetail = computed(() => historicalPreview.value || detail.value)

/** 当前（head）版本号：历史列表的「当前版本」标记与差异标题共用。 */
const currentRevision = computed(() => detail.value?.revision || detail.value?.current_version || 0)

/** WIKI 阅读排版：白名单清洗后的 HTML + 标题目录（无 HTML 时回退纯文本）。 */
const detailWiki = computed(() =>
  renderWikiContent(shownDetail.value?.html, shownDetail.value?.plain_text, {
    title: shownDetail.value?.title,
  }),
)

/** 阅读元信息：字数（去空白）与预计阅读时长（约 350 字/分钟，最少 1 分钟）。 */
const readingChars = computed(() => {
  const n = shownDetail.value
  if (!n) return 0
  const raw = n.plain_text || (n.html || '').replace(/<[^>]*>/g, ' ')
  return raw.replace(/\s+/g, '').length
})
const readingMinutes = computed(() => Math.max(1, Math.ceil(readingChars.value / 350)))

/** 版本差异用的纯文本：优先 plain_text，缺失时从 HTML 粗提。 */
function detailPlainText(n?: MemoraNoteDetail | null): string {
  if (!n) return ''
  if (n.plain_text) return n.plain_text
  return (n.html || '')
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/<\/(p|div|li|h[1-6]|tr|blockquote|pre)>/gi, '\n')
    .replace(/<[^>]*>/g, '')
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/\n{3,}/g, '\n\n')
    .trim()
}

/** 历史版本（旧）→ 当前版本（新）的行级差异；完全一致返回空。 */
const diffLines = computed(() => {
  if (!historicalPreview.value || !detail.value) return []
  const oldText = detailPlainText(historicalPreview.value)
  const newText = detailPlainText(detail.value)
  if (oldText === newText) return []
  return diffWikiText(oldText, newText)
})
const visibleDiffLines = computed(() => diffLines.value.filter((l) => l.type !== 'same'))
const diffStats = computed(() => diffWikiStats(diffLines.value))

/** 目录跳转：先关浮层（等过渡结束），再滚动到对应标题。 */
function scrollToHeading(id: string) {
  tocOpen.value = false
  window.setTimeout(() => {
    const el = document.getElementById(id)
    if (el) el.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }, 200)
}

async function onRestoreClick() {
  const snap = historicalPreview.value
  if (!snap || !snap.revision || restoring.value) return
  if (restoreConfirm.value !== snap.revision) {
    restoreConfirm.value = snap.revision
    return
  }
  restoring.value = true
  try {
    const headRev = detail.value?.revision || detail.value?.current_version
    const res = await memoraNotesApi.restore(detailId.value, snap.revision, headRev)
    restoreConfirm.value = 0
    historicalPreview.value = null
    toast.success(t('memoraNotes.detail.restoreDone', { from: snap.revision, to: res.revision }))
    await reloadDetailHead()
    await loadHistory()
    await loadStructure()
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.restoreFailed')))
  } finally {
    restoring.value = false
  }
}

function locateLocal(noteId: string) {
  if (!noteId) return
  router.push(`/notes/${encodeURIComponent(noteId)}`)
}

// ── 记忆分区 ─────────────────────────────────────────────────────────────
function memoryTitle(m: MemoraMemoryItem): string {
  const firstLine = (m.content || '').split('\n').find((l) => l.trim()) || ''
  return firstLine.length > 28 ? `${firstLine.slice(0, 28)}…` : (firstLine || t('memoraNotes.memoryFallback'))
}

function toggleMemoryExpand(id: string) {
  expandedMemory.value = expandedMemory.value === id ? '' : id
}

async function loadMemories(more = false) {
  if (memoriesLoading.value) return
  memoriesLoading.value = true
  memoriesError.value = ''
  try {
    const res = await memoraNotesApi.memories({ limit: 50, cursor: more ? memoriesCursor.value : undefined })
    memories.value = more ? [...memories.value, ...(res.items || [])] : (res.items || [])
    memoriesTotal.value = res.total ?? memories.value.length
    memoriesHasMore.value = Boolean(res.has_more && res.next_cursor)
    memoriesCursor.value = res.next_cursor || ''
    memoriesLoaded.value = true
  } catch (e) {
    memoriesError.value = apiError(e, t('memoraNotes.memoriesFailed'))
  } finally {
    memoriesLoading.value = false
  }
}

function loadMoreMemories() {
  void loadMemories(true)
}

async function submitMemorySearch() {
  if (!memoryQuery.value.trim()) {
    await clearMemorySearch()
    return
  }
  memorySearchMode.value = true
  memorySearching.value = true
  memorySearchError.value = ''
  memoryHits.value = []
  try {
    const res = await memoraNotesApi.searchMemories(memoryQuery.value.trim(), 20)
    memoryHits.value = res.results || []
  } catch (e) {
    memorySearchError.value = apiError(e, t('memoraNotes.memorySearchFailed'))
  } finally {
    memorySearching.value = false
  }
}

async function clearMemorySearch() {
  memoryQuery.value = ''
  memorySearchMode.value = false
  memorySearchError.value = ''
  memoryHits.value = []
  if (!memoriesLoaded.value) await loadMemories()
}

function switchTab(next: 'notes' | 'memories') {
  tab.value = next
  if (next === 'memories' && !memoriesLoaded.value && !memoriesLoading.value) {
    void loadMemories()
  }
}

// 书签导入响应里的链接解析入队摘要（成功摘要或 {error}）。
const bookmarkLinkIngest = computed(() => {
  const li = bookmarkResult.value?.link_ingest
  if (!li) return null
  if ('error' in li) return { error: li.error || '', queued: 0, deduped: 0, skipped: 0, invalid: 0 }
  return {
    error: '',
    queued: li.queued || 0,
    deduped: li.deduped || 0,
    skipped: li.skipped || 0,
    invalid: li.invalid || 0,
  }
})

// ── 浏览器收藏夹导入 ─────────────────────────────────────────────────────
function openBookmarkSheet() {
  resetBookmarkState()
  bookmarkOpen.value = true
}

function resetBookmarkState() {
  bookmarkFile.value = null
  bookmarkFileName.value = ''
  bookmarkPasteOpen.value = false
  bookmarkPasteText.value = ''
  bookmarkScope.value = 'all'
  bookmarkMode.value = 'categories'
  bookmarkDedupe.value = true
  bookmarkPreviewing.value = false
  bookmarkPreviewData.value = null
  bookmarkImporting.value = false
  bookmarkResult.value = null
  bookmarkError.value = ''
  if (bookmarkFileInput.value) bookmarkFileInput.value.value = ''
}

function closeBookmarkSheet() {
  bookmarkOpen.value = false
}

function onBookmarkSheetClosed() {
  resetBookmarkState()
}

function pickBookmarkFile() {
  bookmarkFileInput.value?.click()
}

function onBookmarkFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files && input.files[0]
  if (!file) return
  bookmarkFile.value = file
  bookmarkFileName.value = file.name || 'Bookmarks'
  bookmarkError.value = ''
  bookmarkPreviewData.value = null
  bookmarkResult.value = null
}

function applyBookmarkPaste() {
  const text = bookmarkPasteText.value.trim()
  if (!text) {
    bookmarkError.value = t('memoraNotes.bookmark.pasteEmpty')
    return
  }
  const isHtml = /<a\s|<dl\b|<!doctype/i.test(text)
  bookmarkFile.value = new File([text], isHtml ? 'Bookmarks.html' : 'Bookmarks.json', {
    type: isHtml ? 'text/html' : 'application/json',
  })
  bookmarkFileName.value = isHtml ? 'Bookmarks.html' : 'Bookmarks.json'
  bookmarkPasteOpen.value = false
  bookmarkError.value = ''
  bookmarkPreviewData.value = null
  bookmarkResult.value = null
}

function bookmarkErrorText(e: unknown, failKey: 'previewFailed' | 'importFailed'): string {
  if (e instanceof ApiError && e.status === 404) {
    return t('memoraNotes.bookmark.upstreamMissing')
  }
  return apiError(e, t(`memoraNotes.bookmark.${failKey}`))
}

async function runBookmarkPreview() {
  if (bookmarkPreviewing.value) return
  const file = bookmarkFile.value
  if (!file) {
    bookmarkError.value = t('memoraNotes.bookmark.needFile')
    return
  }
  bookmarkPreviewing.value = true
  bookmarkError.value = ''
  bookmarkPreviewData.value = null
  bookmarkResult.value = null
  try {
    bookmarkPreviewData.value = await memoraNotesApi.bookmarkPreview(file, {
      scope: bookmarkScope.value,
      mode: bookmarkMode.value,
      dedupe: bookmarkDedupe.value,
    })
  } catch (e) {
    bookmarkError.value = bookmarkErrorText(e, 'previewFailed')
  } finally {
    bookmarkPreviewing.value = false
  }
}

async function runBookmarkImport() {
  if (bookmarkImporting.value || !bookmarkPreviewData.value) return
  const file = bookmarkFile.value
  if (!file) {
    bookmarkError.value = t('memoraNotes.bookmark.needFile')
    return
  }
  bookmarkImporting.value = true
  bookmarkError.value = ''
  try {
    const res = await memoraNotesApi.bookmarkImport(file, {
      scope: bookmarkScope.value,
      mode: bookmarkMode.value,
      dedupe: bookmarkDedupe.value,
    })
    bookmarkResult.value = res
    if (res.kb_id) kbFilter.value = res.kb_id
    await loadStructure()
  } catch (e) {
    bookmarkError.value = bookmarkErrorText(e, 'importFailed')
  } finally {
    bookmarkImporting.value = false
  }
}

function resetBookmarkPreview() {
  bookmarkPreviewData.value = null
  bookmarkResult.value = null
  bookmarkError.value = ''
}

function viewImportedNotebook() {
  if (bookmarkResult.value?.kb_id) kbFilter.value = bookmarkResult.value.kb_id
  searchMode.value = false
  q.value = ''
  lifecycleFilter.value = 'all'
  tagFilter.value = ''
  closeBookmarkSheet()
  void loadStructure()
}

/** 分类分布条宽度（按占预览总数比例，至少 2% 可见）。 */
function categoryShare(c: { count?: number }): string {
  const total = bookmarkPreviewData.value?.summary?.total ?? 0
  const count = c.count ?? 0
  const pct = total > 0 ? (count / total) * 100 : 0
  return `${Math.max(2, Math.min(100, Math.round(pct)))}%`
}

/** 预览里的 effective_scope 原始值 → 本地化标签。 */
function bookmarkScopeLabel(scope?: string): string {
  return scope === 'all'
    ? t('memoraNotes.bookmark.scopeAll')
    : t('memoraNotes.bookmark.scopeBar')
}

/** 质量检查条目（只列非零项）。 */
const qualityItems = computed<{ key: string; text: string }[]>(() => {
  const q = bookmarkPreviewData.value?.quality
  if (!q) return []
  const len = (v: unknown) => (Array.isArray(v) ? v.length : typeof v === 'number' ? v : 0)
  const items: { key: string; text: string }[] = []
  const dup = len(q.duplicate_groups)
  if (dup) items.push({ key: 'dup', text: t('memoraNotes.bookmark.qualityDuplicates', { count: dup }) })
  const nonWeb = len(q.non_web_links)
  if (nonWeb) items.push({ key: 'nonweb', text: t('memoraNotes.bookmark.qualityNonWeb', { count: nonWeb }) })
  const local = len(q.local_or_intranet_links)
  if (local) items.push({ key: 'local', text: t('memoraNotes.bookmark.qualityLocal', { count: local }) })
  const tracking = len(q.tracking_params_links)
  if (tracking) items.push({ key: 'tracking', text: t('memoraNotes.bookmark.qualityTracking', { count: tracking }) })
  const untitled = len(q.empty_title_links)
  if (untitled) items.push({ key: 'untitled', text: t('memoraNotes.bookmark.qualityEmptyTitle', { count: untitled }) })
  const invalid = len(q.invalid_url_links)
  if (invalid) items.push({ key: 'invalid', text: t('memoraNotes.bookmark.qualityInvalid', { count: invalid }) })
  const old = len(q.old_bookmarks_before_2018)
  if (old) items.push({ key: 'old', text: t('memoraNotes.bookmark.qualityOld', { count: old }) })
  return items
})

// ── 收藏链接解析进度 ─────────────────────────────────────────────────────
function openLinkIngestSheet() {
  linkIngestError.value = ''
  linkIngestOpen.value = true
  void loadLinkIngestJobs()
}

function onLinkIngestSheetClosed() {
  stopLinkIngestPolling()
  linkIngestOpen.value = false
  linkIngestError.value = ''
  linkIngestJobs.value = []
  linkIngestSummary.value = { total: 0, queued: 0, fetching: 0, done: 0, failed: 0, skipped: 0 }
}

function stopLinkIngestPolling() {
  if (linkIngestTimer) {
    clearInterval(linkIngestTimer)
    linkIngestTimer = null
  }
}

function ensureLinkIngestPolling() {
  const active = linkIngestSummary.value.queued + linkIngestSummary.value.fetching > 0
  if (active && linkIngestOpen.value && !linkIngestTimer) {
    linkIngestTimer = setInterval(() => {
      void loadLinkIngestJobs()
    }, 3000)
  } else if (!active) {
    stopLinkIngestPolling()
  }
}

async function loadLinkIngestJobs() {
  if (linkIngestLoading.value) return
  linkIngestLoading.value = true
  linkIngestError.value = ''
  try {
    const res = await memoraNotesApi.linkIngestJobs({ limit: 100 })
    const items = res.items || []
    linkIngestJobs.value = items
    const rawSummary = res.summary
    const sum: Partial<MemoraLinkIngestSummary> = rawSummary ?? {}
    linkIngestSummary.value = {
      total: sum.total ?? items.length,
      queued: sum.queued ?? 0,
      fetching: sum.fetching ?? 0,
      done: sum.done ?? 0,
      failed: sum.failed ?? 0,
      skipped: sum.skipped ?? 0,
    }
    ensureLinkIngestPolling()
  } catch (e) {
    linkIngestError.value = apiError(e, t('memoraNotes.linkIngest.loadFailed'))
  } finally {
    linkIngestLoading.value = false
  }
}

async function retryLinkIngest(job: MemoraLinkIngestJob) {
  if (linkRetryingId.value) return
  linkRetryingId.value = job.id
  try {
    await memoraNotesApi.enqueueLink(job.url, {
      title: job.bookmark_title || job.title || undefined,
      folder: job.folder || undefined,
    })
    toast.success(t('memoraNotes.linkIngest.retryQueued'))
    await loadLinkIngestJobs()
  } catch (e) {
    toast.error(apiError(e, t('memoraNotes.linkIngest.retryFailed')))
  } finally {
    linkRetryingId.value = ''
  }
}

async function openLinkIngestNote(job: MemoraLinkIngestJob) {
  if (!job.note_id) return
  onLinkIngestSheetClosed()
  await openNote({ id: job.note_id, title: job.title || '' })
}

function linkStateLabel(state: string): string {
  switch (state) {
    case 'queued':
      return t('memoraNotes.linkIngest.stateQueued')
    case 'fetching':
      return t('memoraNotes.linkIngest.stateFetching')
    case 'done':
      return t('memoraNotes.linkIngest.stateDone')
    case 'failed':
      return t('memoraNotes.linkIngest.stateFailed')
    case 'skipped':
      return t('memoraNotes.linkIngest.stateSkipped')
    default:
      return state
  }
}

function linkStateClass(state: string): string {
  if (state === 'failed') return 'trash'
  if (state === 'done') return 'local'
  if (state === 'skipped') return 'archived'
  return ''
}

onMounted(async () => {
  await loadStructure()
})

onUnmounted(() => {
  stopLinkIngestPolling()
})
</script>

<style scoped>
.memora-view {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  gap: var(--space-3);
  padding: 0 var(--space-3) var(--space-6);
}

.hdr-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border: none;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.hdr-action .material-symbols-outlined { font-size: 20px; }

.tabs {
  display: flex;
  gap: var(--space-2);
  padding: 2px;
  border-radius: var(--radius-md);
  background: var(--bg-card);
  border: 1px solid var(--border);
}
.tab {
  flex: 1;
  min-height: 38px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
}
.tab.active {
  background: var(--brand-bg);
  color: var(--brand-primary);
}

.search-row {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}
.search-input {
  flex: 1;
  min-width: 0;
  min-height: 40px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
}

.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  min-height: 38px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
}
.btn.primary {
  border-color: transparent;
  background: var(--brand-primary);
  color: #fff;
}
.btn:disabled { opacity: 0.6; }
.btn-ghost {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--text-sm);
  font-weight: 600;
  cursor: pointer;
  padding: 6px 4px;
}
.btn-ghost .material-symbols-outlined { font-size: var(--text-xl); }

.chip-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.chip-row.scroll-x {
  flex-wrap: nowrap;
  overflow-x: auto;
  padding-bottom: 2px;
}
.chip {
  flex-shrink: 0;
  min-height: 30px;
  padding: 0 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
  white-space: nowrap;
}
.chip.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: 600;
}
.chip.static { cursor: default; }

.overview {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  margin: 0;
  padding: 0 2px;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.dot { color: var(--text-tertiary, var(--text-muted)); }

.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}

.state {
  margin: 0;
  padding: var(--space-3) 2px;
  font-size: var(--text-sm);
  color: var(--text-muted);
}
.state.error { color: var(--danger, #d94848); }

.tree {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  flex-shrink: 0;
}
.group {
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  overflow: hidden;
}
.group-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: 44px;
  padding: 0 var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-primary);
  cursor: pointer;
  text-align: left;
}
.group-head .material-symbols-outlined { font-size: 20px; color: var(--text-muted); }
.group-name { font-weight: 700; font-size: var(--text-sm); flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.group-count {
  min-width: 22px;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 700;
  text-align: center;
}
.group-life { font-size: var(--text-xs); color: var(--text-muted); }
.group-body { border-top: 1px solid var(--border); }

.card-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.note-row, .memory-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
  padding: var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
.card-list > li + li .note-row,
.card-list > li + li .memory-card { border-top: 1px solid var(--border); }
.note-row:active, .memory-card:active { background: var(--bg-hover, rgba(0, 0, 0, 0.04)); }
.note-top, .memory-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}
.note-title { font-size: var(--text-sm); font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.note-locate { font-size: var(--text-xs); color: var(--text-muted); }
.note-meta, .note-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.tag { color: var(--brand-primary); }
.badge {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  border: 1px solid var(--border);
  font-size: var(--text-xs);
  color: var(--text-secondary);
  white-space: nowrap;
}
.badge.archived { color: var(--warning, #b07800); }
.badge.trash { color: var(--danger, #d94848); }
.badge.local { border-color: var(--brand-primary); color: var(--brand-primary); }

.memory-content {
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
  display: -webkit-box;
  -webkit-line-clamp: 4;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.memory-content.expanded {
  display: block;
  -webkit-line-clamp: unset;
  color: var(--text-primary);
}
.load-more { align-self: center; margin-top: var(--space-2); }

/* ── 详情 ── */
.detail-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding-top: var(--space-1);
}
.detail-head-right {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
}
.detail-tag {
  padding: 2px 8px;
  border-radius: var(--radius-full);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 700;
}
.detail-title { margin: 0; font-size: var(--text-lg, 18px); font-weight: 700; word-break: break-word; }
.detail-locate { margin: 0; font-size: var(--text-xs); color: var(--text-muted); }
.detail-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: var(--text-xs);
  color: var(--text-muted);
}
.wiki-content {
  padding: var(--space-4) var(--space-4) var(--space-5);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  font-size: var(--text-md);
  line-height: 1.8;
  color: var(--text-primary);
  word-break: break-word;
  overflow-wrap: anywhere;
}
.wiki-content :deep(h1:first-child),
.wiki-content :deep(h2:first-child),
.wiki-content :deep(h3:first-child),
.wiki-content :deep(p:first-child),
.wiki-content :deep(ul:first-child),
.wiki-content :deep(ol:first-child),
.wiki-content :deep(blockquote:first-child),
.wiki-content :deep(pre:first-child),
.wiki-content :deep(.wiki-table-wrap:first-child) { margin-top: 0; }
.wiki-content :deep(h1:last-child),
.wiki-content :deep(h2:last-child),
.wiki-content :deep(h3:last-child),
.wiki-content :deep(p:last-child),
.wiki-content :deep(ul:last-child),
.wiki-content :deep(ol:last-child),
.wiki-content :deep(blockquote:last-child),
.wiki-content :deep(pre:last-child),
.wiki-content :deep(.wiki-table-wrap:last-child) { margin-bottom: 0; }
.wiki-content :deep(h1),
.wiki-content :deep(h2),
.wiki-content :deep(h3),
.wiki-content :deep(h4),
.wiki-content :deep(h5),
.wiki-content :deep(h6) {
  margin: var(--space-5) 0 var(--space-2);
  font-weight: 700;
  line-height: 1.4;
  color: var(--text-primary);
}
.wiki-content :deep(h1) { font-size: var(--text-lg); }
.wiki-content :deep(h2) {
  font-size: var(--text-lg);
  padding-bottom: 5px;
  border-bottom: 1px solid var(--border);
}
.wiki-content :deep(h3) { font-size: var(--text-md); }
.wiki-content :deep(h4),
.wiki-content :deep(h5),
.wiki-content :deep(h6) {
  font-size: var(--text-base);
  color: var(--text-secondary);
}
.wiki-content :deep(p) { margin: 0 0 var(--space-3); }
.wiki-content :deep(ul),
.wiki-content :deep(ol) {
  margin: 0 0 var(--space-3);
  padding-left: 1.3em;
}
.wiki-content :deep(li) { margin: 4px 0; }
.wiki-content :deep(li::marker) { color: var(--brand-primary); }
.wiki-content :deep(li > ul),
.wiki-content :deep(li > ol) { margin: var(--space-1) 0 0; }
.wiki-content :deep(a) {
  color: var(--brand-primary);
  text-decoration: underline;
  word-break: break-all;
}
.wiki-content :deep(a.wiki-link-plain) {
  color: inherit;
  text-decoration: none;
}
.wiki-content :deep(strong), .wiki-content :deep(b) { font-weight: 700; }
.wiki-content :deep(code) {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--bg-subtle);
  font-size: 0.92em;
  word-break: break-word;
}
.wiki-content :deep(pre) {
  margin: 0 0 var(--space-3);
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  overflow-x: auto;
  white-space: pre;
  font-size: var(--text-xs);
  line-height: 1.6;
}
.wiki-content :deep(pre code) { padding: 0; background: transparent; }
.wiki-content :deep(blockquote) {
  margin: 0 0 var(--space-3);
  padding: var(--space-2) var(--space-3);
  border-left: 3px solid var(--brand-primary);
  border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
  background: var(--brand-bg);
  color: var(--text-secondary);
}
.wiki-content :deep(blockquote p:last-child) { margin-bottom: 0; }
.wiki-content :deep(hr) {
  margin: var(--space-4) 0;
  border: 0;
  border-top: 1px solid var(--border);
}
.wiki-content :deep(.wiki-table-wrap) {
  margin: 0 0 var(--space-4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
}
.wiki-content :deep(table) {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-smd);
  line-height: 1.55;
}
.wiki-content :deep(th),
.wiki-content :deep(td) {
  padding: var(--space-2) var(--space-2-5);
  text-align: left;
  vertical-align: top;
  border-bottom: 1px solid var(--border);
  /* 表格单元格不按字符折断（避免「未分类」「100.0%」被拆两行）；超宽交给 .wiki-table-wrap 横滚 */
  word-break: keep-all;
  overflow-wrap: normal;
}
.wiki-content :deep(th) {
  background: var(--bg-subtle);
  font-weight: 700;
  color: var(--text-primary);
  white-space: nowrap;
}
.wiki-content :deep(tbody tr:last-child td),
.wiki-content :deep(tbody tr:last-child th) { border-bottom: 0; }
.wiki-content :deep(caption) {
  padding: 6px var(--space-2-5);
  font-size: var(--text-xs);
  color: var(--text-muted);
  text-align: left;
}
.wiki-content :deep(dt) { margin-top: var(--space-2); font-weight: 700; }
.wiki-content :deep(dd) {
  margin: 0 0 var(--space-2) 1.1em;
  color: var(--text-secondary);
}
.wiki-content :deep(.wiki-heading) { scroll-margin-top: var(--space-4); }
.detail-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.history-banner {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 600;
}
.history {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.section-title { margin: 0; font-size: var(--text-sm); font-weight: 700; }
.history-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
.history-item.active { border-color: var(--brand-primary); background: var(--brand-bg); }
.history-rev {
  flex-shrink: 0;
  font-size: var(--text-xs);
  font-weight: 700;
  color: var(--brand-primary);
}
.history-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; }
.history-title { font-size: var(--text-sm); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.history-meta { font-size: var(--text-xs); color: var(--text-muted); }
.history-chevron { font-size: var(--text-xl); color: var(--text-muted); }
.restore-btn { align-self: flex-start; }

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

/* 二次展开：筛选折叠（2026-12-23 第一波极简） */
.filter-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  align-self: flex-start;
  min-height: 44px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
}

.filter-toggle .material-symbols-outlined {
  font-size: var(--text-xl);
}

.filter-active-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--brand-primary);
}

.filter-fold {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

/* ── 版本差异（历史 → 当前） ── */
.diff-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.diff-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}
.diff-title { font-size: var(--text-xs); font-weight: 700; color: var(--text-secondary); }
.diff-stats { display: inline-flex; gap: var(--space-2); font-size: var(--text-xs); font-weight: 600; }
.diff-stat.added { color: var(--success); }
.diff-stat.removed { color: var(--danger); }
.diff-same { margin: 0; font-size: var(--text-xs); color: var(--text-muted); }
.diff-lines {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 220px;
  overflow-y: auto;
}
.diff-line {
  display: flex;
  gap: 6px;
  margin: 0;
  padding: 2px 6px;
  border-radius: 4px;
  font-size: var(--text-xs);
  line-height: 1.5;
  word-break: break-word;
}
.diff-line.added { background: var(--success-bg); }
.diff-line.removed { background: var(--danger-bg); }
.diff-mark { flex-shrink: 0; font-weight: 700; }
.diff-line.added .diff-mark { color: var(--success); }
.diff-line.removed .diff-mark { color: var(--danger); }
.history-current {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 600;
}

/* ── 笔记本横排 + 排序工具栏 ── */
.nb-row { gap: var(--space-2); }
.nb-chip {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 34px;
  padding: 0 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
  white-space: nowrap;
}
.nb-chip .material-symbols-outlined { font-size: var(--text-lg); }
.nb-chip.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: 600;
}
.nb-name { max-width: 140px; overflow: hidden; text-overflow: ellipsis; }
.nb-count {
  padding: 0 5px;
  border-radius: var(--radius-full);
  background: var(--bg-subtle);
  color: var(--text-muted);
  font-size: var(--text-xs);
}
.nb-chip.active .nb-count { background: var(--bg-card); color: var(--brand-primary); }

.list-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}
.sort-chips {
  display: inline-flex;
  gap: 4px;
  padding: 2px;
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
}
.sort-chip {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: 30px;
  padding: 0 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
  white-space: nowrap;
}
.sort-chip .material-symbols-outlined { font-size: var(--text-md); }
.sort-chip.active {
  background: var(--bg-card);
  color: var(--brand-primary);
  font-weight: 600;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}
.bm-inline { min-height: 32px; padding: 0 10px; font-size: var(--text-xs); gap: 4px; }
.bm-inline .material-symbols-outlined { font-size: var(--text-lg); }
.bm-empty { align-self: center; margin-top: calc(var(--space-3) * -1); gap: 4px; }
.bm-empty .material-symbols-outlined { font-size: var(--text-xl); }

/* ── 目录浮层 ── */
.toc-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.toc-item {
  width: 100%;
  min-height: 40px;
  padding: 6px 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.toc-item:active { background: var(--bg-hover, var(--bg-subtle)); }
.toc-l2 .toc-item { padding-left: 20px; font-size: var(--text-xs); color: var(--text-secondary); }
.toc-l3 .toc-item { padding-left: 34px; font-size: var(--text-xs); color: var(--text-secondary); }
.toc-l4 .toc-item,
.toc-l5 .toc-item,
.toc-l6 .toc-item { padding-left: 46px; font-size: var(--text-xs); color: var(--text-muted); }

/* ── 收藏夹导入浮层 ── */
.bm-sheet { display: flex; flex-direction: column; gap: var(--space-3); }
.bm-intro { margin: 0; font-size: var(--text-xs); line-height: 1.55; color: var(--text-muted); }
.bm-pick { display: flex; flex-direction: column; gap: var(--space-2); }
.bm-drop {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 4px;
  width: 100%;
  min-height: 96px;
  padding: var(--space-3);
  border: 1.5px dashed var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
  color: var(--text-secondary);
  cursor: pointer;
}
.bm-drop .material-symbols-outlined { font-size: 28px; color: var(--brand-primary); }
.bm-drop-title { font-size: var(--text-sm); font-weight: 600; word-break: break-all; text-align: center; }
.bm-drop-hint { font-size: var(--text-xs); color: var(--text-muted); }
.bm-paste-toggle { align-self: flex-start; }
.link-btn {
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--text-xs);
  font-weight: 600;
  padding: 0;
  cursor: pointer;
}
.bm-paste { display: flex; flex-direction: column; gap: var(--space-2); }
.bm-textarea {
  width: 100%;
  padding: var(--space-2);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-xs);
  line-height: 1.5;
  font-family: inherit;
  resize: vertical;
}
.bm-section { display: flex; flex-direction: column; gap: var(--space-2); }
.bm-section-title { margin: 0; font-size: var(--text-sm); font-weight: 700; }
.bm-label { margin: var(--space-1) 0 0; font-size: var(--text-xs); font-weight: 600; color: var(--text-muted); }
.bm-seg { display: flex; flex-wrap: wrap; gap: 6px; }
.bm-seg-btn {
  min-height: 34px;
  padding: 0 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}
.bm-seg-btn.active {
  border-color: var(--brand-primary);
  background: var(--brand-bg);
  color: var(--brand-primary);
  font-weight: 600;
}
.bm-check {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: 36px;
  font-size: var(--text-sm);
  color: var(--text-primary);
  cursor: pointer;
}
.bm-check input { width: 18px; height: 18px; accent-color: var(--brand-primary); }
.bm-primary { width: 100%; min-height: 44px; margin-top: var(--space-1); }
.bm-error {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--danger-bg);
  color: var(--danger);
  font-size: var(--text-xs);
  line-height: 1.5;
}
.bm-muted { font-size: var(--text-xs); color: var(--text-muted); }
.bm-file { word-break: break-all; }
.bm-preview, .bm-result { display: flex; flex-direction: column; gap: var(--space-3); }
.bm-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--space-2);
}
.bm-stat {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: var(--space-2) 4px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.bm-stat-num { font-size: var(--text-lg); font-weight: 700; color: var(--brand-primary); }
.bm-stat-label { font-size: var(--text-xs); color: var(--text-muted); }
.bm-cats { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-2); }
.bm-cat { display: flex; flex-direction: column; gap: 4px; }
.bm-cat-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  font-size: var(--text-xs);
}
.bm-cat-name {
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.bm-cat-count { color: var(--text-muted); flex-shrink: 0; }
.bm-cat-bar { height: 6px; border-radius: var(--radius-full); background: var(--bg-subtle); overflow: hidden; }
.bm-cat-fill { display: block; height: 100%; border-radius: var(--radius-full); background: var(--brand-primary); }
.bm-plan-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 1px; }
.bm-plan-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: 8px 0;
  border-bottom: 1px solid var(--border);
  font-size: var(--text-xs);
}
.bm-plan-row:last-child { border-bottom: none; }
.bm-plan-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
}
.bm-plan-meta { display: inline-flex; align-items: center; gap: 4px; flex-shrink: 0; }
.bm-quality { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.bm-quality-item {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  font-size: var(--text-xs);
  color: var(--text-secondary);
  line-height: 1.5;
}
.bm-quality-item .material-symbols-outlined {
  font-size: var(--text-md);
  color: var(--warning);
  flex-shrink: 0;
  margin-top: 1px;
}
.bm-actions { display: flex; flex-wrap: wrap; gap: var(--space-2); margin-top: var(--space-1); }
.bm-actions .btn { flex: 1; min-width: 120px; min-height: 42px; }
.bm-result-title {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: var(--text-base);
  font-weight: 700;
  color: var(--success);
}
.bm-result-title .material-symbols-outlined { font-size: 20px; }
.bm-result-summary { margin: 0; font-size: var(--text-sm); color: var(--text-secondary); }
.bm-link-ingest {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--brand-bg);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  line-height: 1.6;
}
/* ── 收藏链接逐个解析 ── */
.li-sheet { display: flex; flex-direction: column; gap: var(--space-3); }
.li-stats { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.bm-stat.danger .bm-stat-num { color: var(--danger); }
.li-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-2); }
.li-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  font-size: var(--text-xs);
}
.li-row-top { display: flex; align-items: center; justify-content: space-between; gap: var(--space-2); }
.li-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-sm);
  font-weight: 600;
  color: var(--text-primary);
}
.li-url {
  margin: 0;
  color: var(--text-muted);
  word-break: break-all;
  line-height: 1.5;
}
.li-meta { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-2); }
</style>
