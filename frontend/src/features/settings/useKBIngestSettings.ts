/**
 * useKBIngestSettings — 消息沉淀设置/状态/清空的 ViewModel（持数据通路）。
 *
 * 视图 KBIngestSettingsSection.vue 只负责渲染，数据读写、校验、确认与
 * toast 都在这里，满足「视图不直连 api」的 ViewModel 约束。
 */
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '../../composables/useToast'
import { useApiError } from '../../composables/useApiError'
import { useConfirm } from '../../composables/useConfirm'
import { kbIngestApi, type KBIngestSettings, type KBIngestStatus } from '../../api/kb-ingest'

export function useKBIngestSettings() {
  const { t } = useI18n()
  const toast = useToast()
  const apiError = useApiError()
  const { confirm } = useConfirm()

  const loading = ref(false)
  const refreshing = ref(false)
  const loadError = ref('')
  const saving = ref(false)
  const saveError = ref('')
  const clearing = ref(false)
  const status = ref<KBIngestStatus | null>(null)
  const memoraConfigured = ref(true)
  const form = ref<KBIngestSettings | null>(null)

  function applySettings(st: KBIngestSettings) {
    form.value = {
      ...st,
      enabled: st.enabled !== false,
      email_enabled: st.email_enabled !== false,
      rss_enabled: st.rss_enabled !== false,
      notification_enabled: st.notification_enabled !== false,
      email_body: st.email_body === 'metadata' ? 'metadata' : 'cached_body',
      backfill_days: typeof st.backfill_days === 'number' && st.backfill_days > 0 ? st.backfill_days : 90,
      sensitive_filter: st.sensitive_filter !== false,
    }
  }

  async function load() {
    if (refreshing.value) return
    if (!form.value) loading.value = true
    else refreshing.value = true
    loadError.value = ''
    try {
      const res = await kbIngestApi.status()
      status.value = res
      memoraConfigured.value = res.memora_configured !== false
      if (res.settings) {
        applySettings(res.settings)
      } else {
        const only = await kbIngestApi.getSettings()
        applySettings(only.settings)
      }
    } catch (e) {
      loadError.value = apiError(e, t('settings.kbIngest.loadFailed'))
    } finally {
      loading.value = false
      refreshing.value = false
    }
  }

  async function save() {
    if (saving.value || !form.value) return
    const f = form.value
    const days = Number(f.backfill_days)
    if (!Number.isFinite(days) || days < 1 || days > 3650) {
      saveError.value = t('settings.kbIngest.backfillDaysInvalid')
      return
    }
    saving.value = true
    saveError.value = ''
    try {
      const res = await kbIngestApi.putSettings({
        enabled: f.enabled,
        email_enabled: f.email_enabled,
        rss_enabled: f.rss_enabled,
        notification_enabled: f.notification_enabled,
        email_body: f.email_body,
        backfill_days: Math.round(days),
        sensitive_filter: f.sensitive_filter,
      })
      if (res.settings) applySettings(res.settings)
      toast.success(t('settings.kbIngest.saved'))
      await load()
    } catch (e) {
      saveError.value = apiError(e, t('settings.kbIngest.saveFailed'))
    } finally {
      saving.value = false
    }
  }

  async function clearAll() {
    if (clearing.value) return
    const ok = await confirm({
      title: t('settings.kbIngest.clearConfirmTitle'),
      message: t('settings.kbIngest.clearConfirmMessage'),
      confirmText: t('settings.kbIngest.clear'),
      danger: true,
    })
    if (!ok) return
    clearing.value = true
    try {
      const res = await kbIngestApi.clear()
      toast.success(t('settings.kbIngest.clearDone', {
        trashed: res.trashed_notes ?? 0,
        failed: res.failed_notes ?? 0,
      }))
      await load()
    } catch (e) {
      toast.error(apiError(e, t('settings.kbIngest.clearFailed')))
    } finally {
      clearing.value = false
    }
  }

  function fmtClearedAt(us?: number): string {
    if (!us || us <= 0) return '-'
    const ms = us > 1e15 ? Math.floor(us / 1000) : us
    return new Date(ms).toLocaleString()
  }

  onMounted(() => {
    void load()
  })

  return {
    loading, refreshing, loadError, saving, saveError, clearing,
    status, memoraConfigured, form,
    load, save, clearAll, fmtClearedAt,
  }
}
