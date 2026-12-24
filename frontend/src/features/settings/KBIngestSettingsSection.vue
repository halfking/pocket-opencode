<template>
  <div class="kb-ingest-section" data-testid="kb-ingest-section">
    <div class="kb-intro">
      <span class="material-symbols-outlined" aria-hidden="true">inventory_2</span>
      <span>{{ t('settings.kbIngest.intro') }}</span>
    </div>

    <p v-if="loading" class="kb-state" data-testid="kb-ingest-loading">{{ t('settings.kbIngest.loading') }}</p>
    <p v-else-if="loadError" class="kb-error" role="alert" data-testid="kb-ingest-load-error">{{ loadError }}</p>

    <template v-else-if="form">
      <div v-if="!memoraConfigured" class="kb-warn" role="status" data-testid="kb-ingest-memora-off">
        {{ t('settings.kbIngest.memoraOff') }}
      </div>

      <label class="kb-row kb-row-strong">
        <span class="kb-row-text">
          <span class="kb-label">{{ t('settings.kbIngest.enabled') }}</span>
          <span class="kb-desc">{{ t('settings.kbIngest.enabledDesc') }}</span>
        </span>
        <input v-model="form.enabled" type="checkbox" data-testid="kb-ingest-enabled" />
      </label>

      <div class="kb-group">
        <label class="kb-row">
          <span class="kb-label">{{ t('settings.kbIngest.emailEnabled') }}</span>
          <input v-model="form.email_enabled" type="checkbox" data-testid="kb-ingest-email" />
        </label>
        <label class="kb-row">
          <span class="kb-label">{{ t('settings.kbIngest.rssEnabled') }}</span>
          <input v-model="form.rss_enabled" type="checkbox" data-testid="kb-ingest-rss" />
        </label>
        <label class="kb-row">
          <span class="kb-label">{{ t('settings.kbIngest.notificationEnabled') }}</span>
          <input v-model="form.notification_enabled" type="checkbox" data-testid="kb-ingest-notification" />
        </label>
      </div>

      <div class="kb-row">
        <span class="kb-row-text">
          <span class="kb-label">{{ t('settings.kbIngest.emailBody') }}</span>
          <span class="kb-desc">{{ t('settings.kbIngest.emailBodyDesc') }}</span>
        </span>
        <select v-model="form.email_body" class="kb-select" data-testid="kb-ingest-email-body">
          <option value="cached_body">{{ t('settings.kbIngest.emailBodyCached') }}</option>
          <option value="metadata">{{ t('settings.kbIngest.emailBodyMetadata') }}</option>
        </select>
      </div>

      <div class="kb-row">
        <span class="kb-row-text">
          <span class="kb-label">{{ t('settings.kbIngest.backfillDays') }}</span>
          <span class="kb-desc">{{ t('settings.kbIngest.backfillDaysDesc') }}</span>
        </span>
        <input
          v-model.number="form.backfill_days"
          class="kb-number"
          type="number"
          min="1"
          max="3650"
          inputmode="numeric"
          data-testid="kb-ingest-backfill-days"
        />
      </div>

      <label class="kb-row">
        <span class="kb-row-text">
          <span class="kb-label">{{ t('settings.kbIngest.sensitiveFilter') }}</span>
          <span class="kb-desc">{{ t('settings.kbIngest.sensitiveFilterDesc') }}</span>
        </span>
        <input v-model="form.sensitive_filter" type="checkbox" data-testid="kb-ingest-sensitive" />
      </label>

      <p v-if="saveError" class="kb-error" role="alert" data-testid="kb-ingest-save-error">{{ saveError }}</p>
      <div class="kb-actions">
        <button
          type="button"
          class="kb-btn primary"
          :disabled="saving"
          data-testid="kb-ingest-save"
          @click="save"
        >
          {{ saving ? t('settings.kbIngest.saving') : t('settings.kbIngest.save') }}
        </button>
        <button
          type="button"
          class="kb-btn"
          :disabled="refreshing"
          data-testid="kb-ingest-refresh"
          @click="load"
        >
          {{ t('settings.kbIngest.refresh') }}
        </button>
      </div>

      <!-- 沉淀状态（任务计数 / 游标错误） -->
      <div class="kb-status" data-testid="kb-ingest-status">
        <div class="kb-status-head">
          <span class="kb-label">{{ t('settings.kbIngest.jobsTitle') }}</span>
          <span class="kb-desc" data-testid="kb-ingest-jobs-total">
            {{ t('settings.kbIngest.jobsTotal', { count: status?.jobs?.total ?? 0 }) }}
          </span>
        </div>
        <div class="kb-chips" data-testid="kb-ingest-jobs">
          <span class="kb-chip">{{ t('settings.kbIngest.jobPending', { count: status?.jobs?.pending ?? 0 }) }}</span>
          <span class="kb-chip">{{ t('settings.kbIngest.jobFetching', { count: status?.jobs?.fetching ?? 0 }) }}</span>
          <span class="kb-chip">{{ t('settings.kbIngest.jobDone', { count: status?.jobs?.done ?? 0 }) }}</span>
          <span class="kb-chip" :class="{ danger: (status?.jobs?.failed ?? 0) > 0 }" data-testid="kb-ingest-jobs-failed">
            {{ t('settings.kbIngest.jobFailed', { count: status?.jobs?.failed ?? 0 }) }}
          </span>
          <span class="kb-chip">{{ t('settings.kbIngest.jobSkipped', { count: status?.jobs?.skipped ?? 0 }) }}</span>
        </div>
        <p v-if="status?.last_error" class="kb-error" role="alert" data-testid="kb-ingest-last-error">
          {{ t('settings.kbIngest.lastError', { error: status.last_error }) }}
        </p>
        <p v-if="form.cleared_at" class="kb-desc" data-testid="kb-ingest-cleared-at">
          {{ t('settings.kbIngest.clearedAt', { time: fmtClearedAt(form.cleared_at) }) }}
        </p>
      </div>

      <!-- 清空入口 -->
      <div class="kb-danger-zone">
        <button
          type="button"
          class="kb-btn danger"
          :disabled="clearing"
          data-testid="kb-ingest-clear"
          @click="clearAll"
        >
          {{ clearing ? t('settings.kbIngest.clearing') : t('settings.kbIngest.clear') }}
        </button>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useKBIngestSettings } from './useKBIngestSettings'

defineOptions({ name: 'KBIngestSettingsSection' })

const { t } = useI18n()
const {
  loading, refreshing, loadError, saving, saveError, clearing,
  status, memoraConfigured, form,
  load, save, clearAll, fmtClearedAt,
} = useKBIngestSettings()
</script>

<style scoped>
.kb-ingest-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.kb-intro {
  display: flex;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--brand-bg);
  color: var(--text-secondary);
  font-size: var(--text-xs);
  line-height: 1.7;
}
.kb-intro .material-symbols-outlined {
  font-size: var(--text-lg);
  color: var(--brand-primary);
  flex-shrink: 0;
  margin-top: 2px;
}
.kb-state { margin: 0; font-size: var(--text-xs); color: var(--text-muted); }
.kb-error {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--danger-bg);
  color: var(--danger);
  font-size: var(--text-xs);
  line-height: 1.5;
  word-break: break-word;
}
.kb-warn {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--warning-bg, var(--bg-subtle));
  color: var(--warning, var(--text-secondary));
  font-size: var(--text-xs);
  line-height: 1.5;
}
.kb-group {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  overflow: hidden;
}
.kb-group .kb-row { border-bottom: 1px solid var(--border); border-radius: 0; }
.kb-group .kb-row:last-child { border-bottom: none; }
.kb-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.kb-row-strong .kb-label { font-weight: 600; color: var(--text-primary); }
.kb-row-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.kb-label { font-size: var(--text-sm); color: var(--text-primary); }
.kb-desc { font-size: var(--text-xs); color: var(--text-muted); line-height: 1.5; }
.kb-row input[type='checkbox'] {
  width: 18px;
  height: 18px;
  accent-color: var(--brand-primary);
  flex-shrink: 0;
}
.kb-select, .kb-number {
  min-height: 34px;
  padding: 0 8px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-xs);
  flex-shrink: 0;
}
.kb-number { width: 88px; text-align: right; }
.kb-actions { display: flex; gap: var(--space-2); }
.kb-btn {
  flex: 1;
  min-height: 40px;
  padding: 0 var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: var(--text-sm);
  cursor: pointer;
}
.kb-btn.primary {
  border-color: var(--brand-primary);
  background: var(--brand-primary);
  color: #fff;
  font-weight: 600;
}
.kb-btn.danger {
  border-color: var(--danger);
  color: var(--danger);
  background: transparent;
}
.kb-btn:disabled { opacity: 0.55; cursor: default; }
.kb-status {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
}
.kb-status-head { display: flex; align-items: baseline; justify-content: space-between; gap: var(--space-2); }
.kb-chips { display: flex; flex-wrap: wrap; gap: 6px; }
.kb-chip {
  padding: 2px 8px;
  border: 1px solid var(--border);
  border-radius: var(--radius-full);
  font-size: var(--text-xs);
  color: var(--text-secondary);
}
.kb-chip.danger { border-color: var(--danger); color: var(--danger); }
.kb-danger-zone { display: flex; }
.kb-danger-zone .kb-btn { flex: 1; }
</style>
