import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Send } from 'lucide-react'
import { Alert, Button, Input, Switch, message } from '../../../components/kit'
import {
  errMsg,
  getNotificationSettings,
  isCanceledRequest,
  testNotification,
  updateNotificationSettings,
  type NotificationSettingsBody,
} from '../../../lib/api'
import type { NotificationSettings } from '../../../lib/types'

const DEFAULT_SETTINGS: NotificationSettings = {
  enabled: true,
  telegram_enabled: false,
  telegram_bot_token_set: false,
  telegram_chat_id: '',
  telegram_api_base: '',
  webhook_enabled: false,
  webhook_url: '',
  webhook_secret_set: false,
  server_offline_enabled: true,
  offline_grace_minutes: 5,
  latency_down_enabled: true,
  latency_grace_minutes: 5,
  traffic_alert_enabled: true,
  traffic_threshold_percent: 80,
  notify_recovery: true,
}

export default function NotificationSettingsPanel() {
  const [saved, setSaved] = useState<NotificationSettings>(DEFAULT_SETTINGS)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [expanded, setExpanded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  const [enabled, setEnabled] = useState(true)
  const [telegramEnabled, setTelegramEnabled] = useState(false)
  const [telegramBotToken, setTelegramBotToken] = useState('')
  const [telegramChatID, setTelegramChatID] = useState('')
  const [telegramAPIBase, setTelegramAPIBase] = useState('')

  const [webhookEnabled, setWebhookEnabled] = useState(false)
  const [webhookURL, setWebhookURL] = useState('')
  const [webhookSecret, setWebhookSecret] = useState('')

  const [serverOfflineEnabled, setServerOfflineEnabled] = useState(true)
  const [offlineGraceMinutes, setOfflineGraceMinutes] = useState('5')
  const [latencyDownEnabled, setLatencyDownEnabled] = useState(true)
  const [latencyGraceMinutes, setLatencyGraceMinutes] = useState('5')
  const [trafficAlertEnabled, setTrafficAlertEnabled] = useState(true)
  const [trafficThreshold, setTrafficThreshold] = useState('80')
  const [notifyRecovery, setNotifyRecovery] = useState(true)

  const applyFromServer = useCallback((cfg: NotificationSettings) => {
    setSaved(cfg)
    setEnabled(cfg.enabled)
    setTelegramEnabled(cfg.telegram_enabled)
    setTelegramBotToken('')
    setTelegramChatID(cfg.telegram_chat_id || '')
    setTelegramAPIBase(cfg.telegram_api_base || '')
    setWebhookEnabled(cfg.webhook_enabled)
    setWebhookURL(cfg.webhook_url || '')
    setWebhookSecret('')
    setServerOfflineEnabled(cfg.server_offline_enabled)
    setOfflineGraceMinutes(String(cfg.offline_grace_minutes ?? 5))
    setLatencyDownEnabled(cfg.latency_down_enabled)
    setLatencyGraceMinutes(String(cfg.latency_grace_minutes ?? 5))
    setTrafficAlertEnabled(cfg.traffic_alert_enabled)
    setTrafficThreshold(String(cfg.traffic_threshold_percent || 80))
    setNotifyRecovery(cfg.notify_recovery)
  }, [])

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true)
    setLoadError(null)
    try {
      const cfg = await getNotificationSettings(signal)
      if (signal?.aborted) return
      applyFromServer(cfg)
    } catch (err) {
      if (isCanceledRequest(err)) return
      setLoadError(errMsg(err))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [applyFromServer])

  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load])

  const buildPayload = (): { body?: NotificationSettingsBody; error?: string } => {
    const offlineGrace = Number(offlineGraceMinutes)
    if (!Number.isFinite(offlineGrace) || !Number.isInteger(offlineGrace) || offlineGrace < 0 || offlineGrace > 1440) {
      return { error: '服务器离线宽限期需为 0 到 1440 的整数分钟' }
    }
    const latencyGrace = Number(latencyGraceMinutes)
    if (!Number.isFinite(latencyGrace) || !Number.isInteger(latencyGrace) || latencyGrace < 0 || latencyGrace > 1440) {
      return { error: '线路阻断宽限期需为 0 到 1440 的整数分钟' }
    }
    const threshold = Number(trafficThreshold)
    if (!Number.isFinite(threshold) || !Number.isInteger(threshold) || threshold < 1 || threshold > 100) {
      return { error: '流量阈值需为 1 到 100 的整数百分比' }
    }
    if (telegramEnabled) {
      if (!telegramBotToken.trim() && !saved.telegram_bot_token_set) {
        return { error: '请填写 Telegram Bot Token' }
      }
      if (!telegramChatID.trim()) {
        return { error: '请填写 Telegram Chat ID' }
      }
    }
    if (webhookEnabled && !webhookURL.trim()) {
      return { error: '请填写 Webhook 地址' }
    }
    const body: NotificationSettingsBody = {
      enabled,
      telegram_enabled: telegramEnabled,
      telegram_chat_id: telegramChatID.trim(),
      telegram_api_base: telegramAPIBase.trim(),
      webhook_enabled: webhookEnabled,
      webhook_url: webhookURL.trim(),
      server_offline_enabled: serverOfflineEnabled,
      offline_grace_minutes: offlineGrace,
      latency_down_enabled: latencyDownEnabled,
      latency_grace_minutes: latencyGrace,
      traffic_alert_enabled: trafficAlertEnabled,
      traffic_threshold_percent: threshold,
      notify_recovery: notifyRecovery,
    }
    if (telegramBotToken.trim()) {
      body.telegram_bot_token = telegramBotToken.trim()
    }
    if (webhookSecret.trim()) {
      body.webhook_secret = webhookSecret.trim()
    }
    return { body }
  }

  const onToggleMaster = async (checked: boolean) => {
    const prev = enabled
    setEnabled(checked)
    if (!checked) {
      setExpanded(false)
    }
    setSaving(true)
    try {
      const res = await updateNotificationSettings({ enabled: checked })
      applyFromServer(res)
      message.success(checked ? '已开启告警通知' : '已关闭告警通知')
    } catch (err) {
      setEnabled(prev)
      message.error(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const onSave = async () => {
    const { body, error } = buildPayload()
    if (error || !body) {
      message.error(error || '配置无效')
      return
    }
    setSaving(true)
    try {
      const res = await updateNotificationSettings(body)
      applyFromServer(res)
      message.success('通知设置已保存')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const onTest = async () => {
    const { body, error } = buildPayload()
    if (error || !body) {
      message.error(error || '配置无效')
      return
    }
    if (!body.telegram_enabled && !body.webhook_enabled) {
      message.error('请先启用至少一个通知渠道')
      return
    }
    setTesting(true)
    try {
      await testNotification(body)
      message.success('测试通知已发送')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="ui-card settings-card settings-rows">
      <div
        className={enabled ? 'settings-row settings-row-toggle' : 'settings-row'}
        role={enabled ? 'button' : undefined}
        tabIndex={enabled ? 0 : undefined}
        aria-expanded={enabled ? expanded : undefined}
        onClick={enabled ? () => setExpanded((prev) => !prev) : undefined}
        onKeyDown={
          enabled
            ? (e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  setExpanded((prev) => !prev)
                }
              }
            : undefined
        }
      >
        <div className="settings-row-main">
          <b>告警通知</b>
        </div>
        <div className="settings-actions" onClick={(e) => e.stopPropagation()}>
          <Switch
            checked={enabled}
            disabled={loading || saving}
            aria-label="告警通知开关"
            onChange={(checked) => void onToggleMaster(checked)}
          />
          {enabled && (
            <ChevronDown
              size={16}
              className={`settings-row-chev${expanded ? ' is-open' : ''}`}
              aria-hidden="true"
              onClick={() => setExpanded((prev) => !prev)}
            />
          )}
        </div>
      </div>

      {loadError && (
        <div className="settings-row">
          <Alert
            className="settings-notify-alert"
            type="error"
            showIcon
            message={loadError}
            action={<Button size="small" type="text" onClick={() => void load()}>重试</Button>}
          />
        </div>
      )}

      {enabled && expanded && !loadError && (
        <>
          <div className="settings-notify-section">
            <div className="settings-row">
              <div className="settings-row-main">
                <b>Telegram</b>
              </div>
              <div className="settings-actions">
                <Switch
                  size="small"
                  checked={telegramEnabled}
                  aria-label="Telegram 通知开关"
                  onChange={setTelegramEnabled}
                />
              </div>
            </div>
            {telegramEnabled && (
              <div className="settings-notify-fields">
                <label className="settings-notify-field">
                  <span>Bot Token</span>
                  <Input
                    type="password"
                    autoComplete="off"
                    value={telegramBotToken}
                    onChange={(e) => setTelegramBotToken(e.target.value)}
                    placeholder={saved.telegram_bot_token_set ? '已配置，留空保持不变' : '123456:ABC-DEF...'}
                  />
                </label>
                <label className="settings-notify-field">
                  <span>Chat ID</span>
                  <Input
                    value={telegramChatID}
                    onChange={(e) => setTelegramChatID(e.target.value)}
                    placeholder="-1001234567890"
                  />
                </label>
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>API 地址（可选）</span>
                  <Input
                    value={telegramAPIBase}
                    onChange={(e) => setTelegramAPIBase(e.target.value)}
                    placeholder="https://api.telegram.org"
                  />
                </label>
              </div>
            )}
          </div>

          <div className="settings-notify-section">
            <div className="settings-row">
              <div className="settings-row-main">
                <b>Webhook</b>
              </div>
              <div className="settings-actions">
                <Switch
                  size="small"
                  checked={webhookEnabled}
                  aria-label="Webhook 通知开关"
                  onChange={setWebhookEnabled}
                />
              </div>
            </div>
            {webhookEnabled && (
              <div className="settings-notify-fields">
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>Webhook URL</span>
                  <Input
                    value={webhookURL}
                    onChange={(e) => setWebhookURL(e.target.value)}
                    placeholder="https://example.com/webhook"
                  />
                </label>
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>签名密钥（可选）</span>
                  <Input
                    type="password"
                    autoComplete="off"
                    value={webhookSecret}
                    onChange={(e) => setWebhookSecret(e.target.value)}
                    placeholder={saved.webhook_secret_set ? '已配置，留空保持不变' : '用于 X-Signature-256'}
                  />
                </label>
              </div>
            )}
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>服务器离线</b>
            </div>
            <div className="settings-actions">
              {serverOfflineEnabled && (
                <div className="settings-notify-inline-num">
                  <Input
                    aria-label="服务器离线宽限期（分钟）"
                    className="settings-notify-num"
                    inputMode="numeric"
                    value={offlineGraceMinutes}
                    onChange={(e) => setOfflineGraceMinutes(e.target.value)}
                  />
                  <span className="settings-row-meta">分钟</span>
                </div>
              )}
              <Switch
                size="small"
                checked={serverOfflineEnabled}
                aria-label="服务器离线通知"
                onChange={setServerOfflineEnabled}
              />
            </div>
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>线路阻断</b>
            </div>
            <div className="settings-actions">
              {latencyDownEnabled && (
                <div className="settings-notify-inline-num">
                  <Input
                    aria-label="线路阻断宽限期（分钟）"
                    className="settings-notify-num"
                    inputMode="numeric"
                    value={latencyGraceMinutes}
                    onChange={(e) => setLatencyGraceMinutes(e.target.value)}
                  />
                  <span className="settings-row-meta">分钟</span>
                </div>
              )}
              <Switch
                size="small"
                checked={latencyDownEnabled}
                aria-label="线路阻断通知"
                onChange={setLatencyDownEnabled}
              />
            </div>
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>流量告警</b>
            </div>
            <div className="settings-actions">
              {trafficAlertEnabled && (
                <div className="settings-notify-inline-num">
                  <Input
                    aria-label="流量告警阈值"
                    className="settings-notify-num"
                    inputMode="numeric"
                    value={trafficThreshold}
                    onChange={(e) => setTrafficThreshold(e.target.value)}
                  />
                  <span className="settings-row-meta">%</span>
                </div>
              )}
              <Switch
                size="small"
                checked={trafficAlertEnabled}
                aria-label="流量告警通知"
                onChange={setTrafficAlertEnabled}
              />
            </div>
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>恢复通知</b>
            </div>
            <div className="settings-actions">
              <Switch
                size="small"
                checked={notifyRecovery}
                aria-label="恢复通知开关"
                onChange={setNotifyRecovery}
              />
            </div>
          </div>

          <div className="settings-card-foot">
            <div className="settings-actions">
              <Button
                icon={<Send size={14} />}
                loading={testing}
                disabled={saving || (!telegramEnabled && !webhookEnabled)}
                onClick={() => void onTest()}
              >
                测试发送
              </Button>
              <Button
                type="primary"
                loading={saving}
                disabled={testing}
                onClick={() => void onSave()}
              >
                保存
              </Button>
            </div>
          </div>
        </>
      )}
    </div>
  )
}
