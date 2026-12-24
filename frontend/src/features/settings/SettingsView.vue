<template>
  <div class="settings-view">
    <!-- 设置列表 -->
    <div class="settings-container">
      <!-- AI 网关（llmgo 网关：/ai-chat 对话流量的出口；未配置时 AI 聊天不可用） -->
      <div class="settings-section">
        <div class="section-head">
          <h2>{{ t('settings.aiGateway') }}</h2>
          <span :class="['gateway-status', gateway.apiKeySet ? 'ok' : 'off']">
            {{ gateway.apiKeySet ? t('settings.configured') : t('settings.notConfigured') }}
          </span>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">hub</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.gatewayAddress') }}</div>
            <div class="setting-value small">{{ gateway.baseURL || t('settings.notConfigured') }}</div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">key</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.apiKey') }}</div>
            <div class="setting-value">
              {{ gateway.apiKeySet ? t('settings.apiKeySet') : t('settings.apiKeyNotSet') }}
            </div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">psychology</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.availableModels') }}</div>
            <div class="setting-value">
              <span v-if="gateway.models.length === 0" class="muted">{{ t('settings.modelsNotFetched') }}</span>
              <span v-else class="model-row">
                <code v-for="m in gateway.models.slice(0, 3)" :key="m" class="model-chip">{{ m }}</code>
                <span v-if="gateway.models.length > 3" class="muted">
                  {{ t('settings.moreModels', { count: gateway.models.length - 3 }) }}
                </span>
              </span>
            </div>
          </div>
        </div>
        <div class="action-row">
          <button class="action-btn secondary" :disabled="testing" @click="testGateway">
            {{ testing ? t('settings.testing') : t('settings.testConnection') }}
          </button>
          <button class="action-btn primary" @click="openGatewayEditor">
            {{ t('settings.editConfig') }}
          </button>
        </div>
        <div v-if="testResult" :class="['test-result', testResult.ok ? 'ok' : 'fail']">
          {{ testResult.text }}
        </div>
        <!--
          2026-10-01：会议与笔记录音转文字的模型与通道。
          放在 AI 网关卡片里，因为 STT 走的就是这台网关（外部通道另算）。
        -->
        <div class="setting-item entry" data-testid="settings-stt-entry" @click="openSttEditor">
          <div class="setting-icon"><span class="material-symbols-outlined">graphic_eq</span></div>
          <div class="setting-content">
            <div class="setting-label">语音转写</div>
            <div class="setting-value small">
              会议与笔记录音转文字的模型与通道
            </div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
      </div>

      <!-- 用户信息 -->
      <div class="settings-section">
        <h2>{{ t('settings.userInfo') }}</h2>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">person</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.username') }}</div>
            <div class="setting-value">{{ user?.username }}</div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">calendar_month</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.loginTime') }}</div>
            <div class="setting-value">{{ formatLoginTime() }}</div>
          </div>
        </div>
      </div>

      <!-- 皮肤（亮色 / 暗色 / 跟随系统，选择即生效并持久化） -->
      <div class="settings-section">
        <h2>{{ t('settings.appearance') }}</h2>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">palette</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.theme') }}</div>
            <div class="theme-options">
              <button
                v-for="opt in themeOptions"
                :key="opt.value"
                :class="['theme-option', { active: theme.preference === opt.value }]"
                @click="theme.setPreference(opt.value)"
              >
                <span class="material-symbols-outlined">{{ opt.icon }}</span>
                <span>{{ opt.label }}</span>
              </button>
            </div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">translate</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.language') }}</div>
            <LanguageSwitcher />
          </div>
        </div>
      </div>

      <!-- 当前连接：后端服务器 = pocketd API 基址；实例是其下游 -->
      <div class="settings-section">
        <h2>{{ t('settings.currentConnection') }}</h2>
        <div class="setting-item entry" @click="changeServer">
          <div class="setting-icon"><span class="material-symbols-outlined">dns</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.backendServer') }}</div>
            <div class="setting-value small">
              <span v-if="backendHealth === 'ok'" class="rc-ok">● {{ t('settings.healthOk') }}</span>
              <span v-else-if="backendHealth === 'down'" class="rc-down">● {{ t('settings.healthDown') }}</span>
              <span v-else class="rc-off">● {{ t('settings.healthUnknown') }}</span>
              · {{ backendDisplay }}
            </div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
        <div class="setting-item entry" @click="changeInstance">
          <div class="setting-icon"><span class="material-symbols-outlined">computer</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.instance') }}</div>
            <div class="setting-value">{{ selectedInstance?.displayName || t('settings.notSelected') }}</div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
        <!-- RedClaw 企业后端桥接：认证主权威源 / 知识库 / LLM 兜底通道 -->
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">hub</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.redclawIntegration') }}</div>
            <div class="setting-value">
              <span v-if="redclaw.connected === true" class="rc-ok">● {{ t('settings.redclawConnected') }}</span>
              <span v-else-if="redclaw.connected === false" class="rc-down">● {{ t('settings.redclawMisconfigured') }}</span>
              <span v-else class="rc-off">● {{ t('settings.redclawDisabled') }}</span>
              <template v-if="redclaw.tenantId"> · {{ t('settings.tenant', { id: redclaw.tenantId }) }}</template>
            </div>
          </div>
        </div>
      </div>

      <!-- 应用信息 -->
      <div class="settings-section">
        <h2>{{ t('settings.appInfo') }}</h2>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">smartphone</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.appName') }}</div>
            <div class="setting-value">{{ appVersion.name }}</div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">info</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.version') }}</div>
            <div class="setting-value">{{ t('settings.versionFormat', { version: appVersion.version, buildNumber: appVersion.buildNumber }) }}</div>
          </div>
        </div>
        <div class="setting-item">
          <div class="setting-icon"><span class="material-symbols-outlined">event</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.buildDate') }}</div>
            <!-- 有编译期时间戳就说明那是真实构建时刻，不必再标注；
                 退回常量日期时才提示「这是配置值」，避免把旧日期误读成构建时间。 -->
            <div class="setting-value">{{ appVersion.buildDate }}<span v-if="!appVersion.fromNative" class="setting-hint"> {{ t('settings.buildDateNote') }}</span></div>
          </div>
        </div>
      </div>

      <!-- 存储与同步（storage-sync：按模块选择云端/仅本地；策略存 RedClaw 门户） -->
      <div class="settings-section">
        <div class="section-head">
          <h2>{{ t('settings.storageSection') }}</h2>
          <span v-if="!policy.allowOverride" class="gateway-status off">
            {{ t('settings.storageManagedNoOverride') }}
          </span>
        </div>
        <StorageSyncSection />
      </div>

      <!-- 消息沉淀：邮件 / RSS / 通知 → memora 个人知识库 -->
      <div class="settings-section">
        <h2>{{ t('settings.kbIngest.title') }}</h2>
        <KBIngestSettingsSection />
      </div>

      <!-- 权限与隐私 -->
      <div class="settings-section">
        <h2>{{ t('settings.privacy') }}</h2>
        <div class="setting-item entry" @click="goPermissions">
          <div class="setting-icon"><span class="material-symbols-outlined">admin_panel_settings</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.permissionsPrivacy') }}</div>
            <div class="setting-value">{{ t('settings.permissionsDesc') }}</div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
      </div>

      <!-- 自动化管理 -->
      <div class="settings-section">
        <h2>{{ t('settings.automation') }}</h2>
        <div class="setting-item entry" @click="goScheduledTasks">
          <div class="setting-icon"><span class="material-symbols-outlined">schedule</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.scheduledTasks') }}</div>
            <div class="setting-value">{{ t('settings.scheduledTasksDesc') }}</div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
        <div class="setting-item entry" @click="router.push('/finance')">
          <div class="setting-icon"><span class="material-symbols-outlined">account_balance_wallet</span></div>
          <div class="setting-content">
            <div class="setting-label">{{ t('settings.finance') }}</div>
            <div class="setting-value">{{ t('settings.financeDesc') }}</div>
          </div>
          <span class="material-symbols-outlined chevron">chevron_right</span>
        </div>
      </div>

      <!-- 操作按钮 -->
      <div class="settings-section">
        <button class="action-btn secondary" @click="checkForUpdates">
          {{ t('settings.checkUpdates') }}
        </button>
        <button class="action-btn secondary" @click="changeServer">
          {{ t('settings.changeServer') }}
        </button>
        <button class="action-btn danger" @click="handleLogout">
          {{ t('settings.logout') }}
        </button>
      </div>
    </div>

    <!--
      ✅ 已移除硬编码底部导航（任务/实例/设置）。
      App.vue 现在用 AppLayout 包裹 router-view，共享的 BottomNav 会自动渲染
      5模块 Tab（AI/笔记/会议/邮件/更多）。
    -->
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useApiError } from '../../composables/useApiError'
import type { IconName } from '../../constants/icons'
import { APP_VERSION, canDownloadApk, checkUpdate, resolveAppVersion, VersionConfigUnavailableError, type ResolvedAppVersion } from '../../utils/version'
import { runtimePlatform } from '../../native/runtime-platform'
import { api, type GatewayConfig, type GatewayTestResult } from '../../api/client'
import { http } from '../../api/http'
import { displayApiBase, probeHealthz, resolveApiBase } from '../../config/api-base'
import { clearSelectedInstance, readSelectedInstance } from '../../config/selected-instance'
import { useConfirm } from '../../composables/useConfirm'
import { useToast } from '../../composables/useToast'
import { useAuthStore } from '../../stores/auth'
import { useThemeStore, type ThemePreference } from '../../stores/theme'
import { useSyncPolicyStore } from '../../stores/syncPolicyStore'
import LanguageSwitcher from '../../components/LanguageSwitcher.vue'
import StorageSyncSection from './StorageSyncSection.vue'
import KBIngestSettingsSection from './KBIngestSettingsSection.vue'

const router = useRouter()
const { confirm } = useConfirm()
const toast = useToast()
const { t } = useI18n()
const apiError = useApiError()
const authStore = useAuthStore()
const theme = useThemeStore()
// 存储与同步策略（storage-sync）：本页只读 allowOverride 徽标，区块内容在
// StorageSyncSection 里自管（load 由该组件 onMounted 触发）。
const policy = useSyncPolicyStore()

// 皮肤三选项（图标 + 词条），选中即调用 setPreference 全局生效
const themeOptions: { value: ThemePreference; label: string; icon: IconName }[] = [
  { value: 'light', label: t('settings.themeLight'), icon: 'light_mode' },
  { value: 'dark', label: t('settings.themeDark'), icon: 'dark_mode' },
  { value: 'system', label: t('settings.themeSystem'), icon: 'brightness_auto' },
]

const user = ref<any>(null)
const selectedInstance = ref(readSelectedInstance())
const backendDisplay = displayApiBase()
const backendHealth = ref<'ok' | 'down' | 'unknown'>('unknown')

// Phase 5: LLM Gateway 状态
const gateway = ref<GatewayConfig>({
  baseURL: '',
  apiKeySet: false,
  apiKey: '',
  models: [],
  source: 'pocketd',
})
const testing = ref(false)
const testResult = ref<{ ok: boolean; text: string } | null>(null)

// RedClaw 集成状态（/api/redclaw/health；未配置时 503 → 显示「未启用」）
const redclaw = ref<{ connected: boolean | null; tenantId: string }>({
  connected: null,
  tenantId: '',
})

// 「应用信息」显示的是**设备上真正装的那个构建**，不是 TS 常量。
// 初值用常量保证首帧就有内容，onMounted 后被原生值替换。
// 这样「跑的是不是最新包」终于能从界面上直接看出来——这正是 §4.74.2 缺的。
const appVersion = ref<ResolvedAppVersion>({ ...APP_VERSION, fromNative: false })

onMounted(async () => {
  // 先解析设备真实版本：读原生失败会自己回退常量，不会中断后面的加载。
  appVersion.value = await resolveAppVersion()

  // 历史版本曾把裸用户名（非 JSON）写入 pocket_user，坏值不得中断挂载流程
  // （曾导致后续 AI 网关配置加载被跳过、区块恒显"未配置"）。
  const readJSON = <T,>(key: string): T | null => {
    try {
      const raw = localStorage.getItem(key)
      return raw ? (JSON.parse(raw) as T) : null
    } catch {
      return null
    }
  }

  // 加载用户信息
  user.value = readJSON('pocket_user')

  selectedInstance.value = readSelectedInstance()
  const probeAt = resolveApiBase() || (typeof window !== 'undefined' ? window.location.origin : '')
  try {
    const health = await probeHealthz(probeAt)
    backendHealth.value = health.ok ? 'ok' : 'down'
  } catch {
    backendHealth.value = 'down'
  }

  // 加载 LLM Gateway 配置
  await refreshGateway()

  // RedClaw 集成状态：best-effort，失败静默（未配置时后端 503）
  try {
    const res = await http<{ connected: boolean; tenant_id?: string }>('/api/redclaw/health')
    redclaw.value = { connected: Boolean(res.connected), tenantId: res.tenant_id || '' }
  } catch {
    redclaw.value = { connected: null, tenantId: '' }
  }
})

async function refreshGateway() {
  try {
    const cfg = await api.getGatewayConfig()
    // 后端 PG 往返可能给 null（模板直接读 models.length 会崩挂载），兜底 []
    gateway.value = { ...cfg, models: cfg.models ?? [] }
  } catch (err) {
    console.warn('Failed to load gateway config:', err)
  }
}

async function testGateway() {
  testing.value = true
  testResult.value = null
  try {
    const r: GatewayTestResult = await api.testGateway()
    if (r.ok) {
      testResult.value = {
        ok: true,
        text: t('settings.testSuccess', { count: r.models?.length || 0 }),
      }
      await refreshGateway()
    } else {
      testResult.value = {
        ok: false,
        text: t('settings.testFailed', { error: apiError(r, 'errors.gatewayUnreachable') }),
      }
    }
  } catch (err: any) {
    // 原来是 `'✗ ' + err.message`，网络不通时直接把 "Failed to fetch" 摆给用户
    testResult.value = { ok: false, text: '✗ ' + apiError(err, 'errors.gatewayUnreachable') }
  } finally {
    testing.value = false
  }
}

function openGatewayEditor() {
  router.push('/settings/llm-gateway')
}

/** 语音转写配置：录音转文字用哪个模型、走网关还是外部服务。 */
function openSttEditor() {
  router.push('/settings/stt')
}

function formatLoginTime(): string {
  if (!user.value?.loginTime) return '-'
  const date = new Date(user.value.loginTime)
  return date.toLocaleString('zh-CN')
}

async function checkForUpdates() {
  try {
    const response = await checkUpdate()
    if (response.hasUpdate && !canDownloadApk()) {
      toast.warning(`当前平台（${runtimePlatform()}）暂无可用的应用内更新渠道`)
    } else if (response.hasUpdate) {
      // 更新日志较长：默认 3s toast 读不完，给足时长并保留关闭按钮
      toast.info(t('settings.newVersionAvailable', {
        version: response.latest?.version,
        changelog: response.latest?.changelog.join('\n')
      }), { duration: 15000, closable: true })
    } else {
      toast.success(t('settings.alreadyLatest'))
    }
  } catch (error) {
    if (error instanceof VersionConfigUnavailableError) {
      // 这不是「稍后重试」类故障：服务端版本配置缺失/路径不对，
      // 重试多少次都是同一个结果。给一条指向真正原因的提示，
      // 并把服务端回传的候选路径原样带出来（唯一可定位的线索）。
      console.error('服务端版本配置不可用:', error.detail ?? error.message)
      toast.error(
        t('settings.versionConfigUnavailable', { detail: error.detail ?? '' }),
        { duration: 15000, closable: true }
      )
      return
    }
    console.error('检查更新失败:', error)
    toast.error(t('settings.checkUpdateFailed'))
  }
}

function changeServer() {
  router.push('/servers')
}

function changeInstance() {
  router.push('/instances')
}

function goPermissions() {
  router.push('/settings/permissions')
}

function goScheduledTasks() {
  router.push('/settings/scheduled-tasks')
}

async function handleLogout() {
  if (await confirm({ title: t('settings.logout'), message: t('settings.logoutConfirm'), confirmText: t('settings.logout'), danger: true })) {
    // ⚠⚠⚠§870/D40：这里原来只 `removeItem('pocket_user')` +
    // `removeItem('selected_server')` 然后 `router.push('/login')` ——
    // **token 没删、内存没清、也没打后端撤销**。
    // 而路由守卫判的是**内存**里的 `auth.isAuthenticated`（见 app/routeGuards.ts:69/76/82/87）
    // ⇒ 用户被推到登录页之后，**后退即可回到应用**，仍然持有效 token：
    // 「退出登录」在**本次会话**根本没发生。
    // 重启后之所以看起来登出了，只是因为 `pocket_user` 恰好被删了
    // （`isAuthenticated = Boolean(token) && Boolean(user)`），
    // 而 `pocket_token` / `pocket_workspace_id` / `pocket_auth_method`
    // 仍以明文留在 localStorage 里。
    // 修法：走 store 的正规登出（打后端撤销 + 清内存 + 清存储），
    // 再补两个与本应用相关的键。
    await authStore.logout()
    clearSelectedInstance()
    localStorage.removeItem('selected_server')
    router.push('/login')
  }
}
</script>

<style scoped>
.settings-view {
  min-height: 100%;
}

.settings-container {
  flex: 1;
  padding: var(--space-3);
}

.settings-section {
  background: var(--bg-card);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  padding: var(--spacing-card-padding);
  margin-bottom: var(--spacing-list-gap);
}

.settings-section h2 {
  font-size: var(--text-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  text-transform: uppercase;
  margin: 0 0 var(--space-3) 0;
  letter-spacing: 0.5px;
}

/* 区块头 + 状态徽标（AI 网关配置态一眼可见） */
.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0 0 var(--space-3) 0;
}
.section-head h2 {
  margin: 0;
}
.gateway-status {
  padding: 2px var(--space-2);
  border-radius: var(--radius-full);
  font-size: var(--text-xs);
  font-weight: var(--font-weight-semibold);
}
.gateway-status.ok {
  background: var(--success-bg);
  color: var(--success);
}
.gateway-status.off {
  background: var(--warning-bg);
  color: var(--warning);
}

.setting-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--border);
}

.setting-item:last-child {
  border-bottom: none;
}

.setting-icon {
  width: 36px;
  height: 36px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-subtle);
  border-radius: var(--radius-sm);
  flex-shrink: 0;
  color: var(--brand-primary);
}

.setting-icon .material-symbols-outlined {
  font-size: 20px;
}

.setting-content {
  flex: 1;
  min-width: 0;
}

.setting-label {
  font-size: var(--text-base);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  margin-bottom: 2px;
}

.setting-value {
  font-size: var(--text-sm);
  color: var(--text-secondary);
}

/* 「构建日期」旁的来源标注：说明这个日期是配置值而不是实测构建时间。 */
.setting-hint {
  font-size: var(--text-xs);
  opacity: 0.75;
}

.setting-value.small {
  font-size: var(--text-xs);
  font-family: var(--font-mono);
  word-break: break-all;
}

/* 皮肤三选项分段控件 */
.theme-options {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.theme-option {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-1);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
  color: var(--text-secondary);
  font-size: var(--text-sm);
  transition: border-color var(--duration-fast) var(--ease-out),
    background var(--duration-fast) var(--ease-out);
}

.theme-option .material-symbols-outlined {
  font-size: var(--text-xl);
}

.theme-option.active {
  background: var(--brand-bg);
  color: var(--brand-primary);
  border-color: var(--brand-primary);
  font-weight: var(--font-weight-semibold);
}

.action-btn {
  width: 100%;
  padding: var(--space-3);
  font-size: var(--text-base);
  font-weight: var(--font-weight-semibold);
  border: none;
  border-radius: var(--radius-md);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
  transition: opacity 120ms;
}

.action-btn:last-child {
  margin-bottom: 0;
}

.action-btn.primary {
  background: var(--brand-gradient);
  color: var(--text-inverse);
}

.action-btn.secondary {
  background: var(--brand-bg);
  color: var(--brand-primary);
  border: 1px solid var(--border);
}

.action-btn.danger {
  background: var(--danger-bg);
  color: var(--danger);
  border: 1px solid var(--border);
}

.action-btn:active {
  opacity: 0.85;
}

.action-row {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.action-row .action-btn {
  flex: 1;
  margin-bottom: 0;
}

.test-result {
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--text-sm);
}

.test-result.ok {
  background: var(--success-bg);
  color: var(--success);
}

.test-result.fail {
  background: var(--danger-bg);
  color: var(--danger);
}

.model-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  align-items: center;
}

.model-chip {
  font-size: var(--text-xs);
  padding: 1px var(--space-2);
  background: var(--bg-subtle);
  border-radius: var(--radius-sm);
  color: var(--text-secondary);
}

.muted {
  color: var(--text-muted);
  font-size: var(--text-sm);
}

/* 二级页跳转 entry（权限与隐私入口） */
.setting-item.entry {
  cursor: pointer;
}
.setting-item.entry:active {
  opacity: 0.7;
}
.setting-item.entry .chevron {
  color: var(--text-muted);
  font-size: 20px;
}

/* RedClaw 集成状态 */
.rc-ok { color: var(--success, #10b981); }
.rc-down { color: var(--danger); }
.rc-off { color: var(--text-muted); }
</style>
