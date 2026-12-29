import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Send } from 'lucide-react'
import { Alert } from '../../../components/ui/alert'
import { Button } from '../../../components/ui/button'
import { Input } from '../../../components/ui/input'
import { Switch } from '../../../components/ui/switch'
import { Textarea } from '../../../components/ui/textarea'
import { message } from '../../../components/ui/toast'
import {
  errMsg,
  getNotificationSettings,
  isCanceledRequest,
  testNotification,
  updateNotificationSettings,
  type NotificationSettingsBody,
} from '../../../lib/api'
import type { NotificationSettings } from '../../../lib/types'

const DEFAULT_TEMPLATE = '🖥️ {{target}}\n\n{{status}} {{title}}\n\n{{message}}\n🕒 时间：{{time}}'
const TEMPLATE_VARS = ['{{target}}', '{{status}}', '{{title}}', '{{message}}', '{{time}}'] as const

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
  message_template: '',
}

export default function NotificationSettingsPanel() {
  const [saved, setSaved] = useState<NotificationSettings>(DEFAULT_SETTINGS)
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [expanded, setExpanded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  const [telegramEnabled, setTelegramEnabled] = useState(false)
  const [telegramBotToken, setTelegramBotToken] = useState('')
  const [telegramChatID, setTelegramChatID] = useState('')
  const [telegramAPIBase, setTelegramAPIBase] = useState('')

  const [webhookEnabled, setWebhookEnabled] = useState(false)
  const [webhookURL, setWebhookURL] = useState('')
  const [webhookSecret, setWebhookSecret] = useState('')

  const [offlineGraceMinutes, setOfflineGraceMinutes] = useState('5')
  const [latencyGraceMinutes, setLatencyGraceMinutes] = useState('5')
  const [trafficThreshold, setTrafficThreshold] = useState('80')
  const [messageTemplate, setMessageTemplate] = useState('')

  const applyFromServer = useCallback((cfg: NotificationSettings) => {
    setSaved(cfg)
    setTelegramEnabled(cfg.telegram_enabled)
    setTelegramBotToken('')
    setTelegramChatID(cfg.telegram_chat_id || '')
    setTelegramAPIBase(cfg.telegram_api_base || '')
    setWebhookEnabled(cfg.webhook_enabled)
    setWebhookURL(cfg.webhook_url || '')
    setWebhookSecret('')
    setOfflineGraceMinutes(String(cfg.offline_grace_minutes ?? 5))
    setLatencyGraceMinutes(String(cfg.latency_grace_minutes ?? 5))
    setTrafficThreshold(String(cfg.traffic_threshold_percent || 80))
    setMessageTemplate(cfg.message_template || '')
  }, [])

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true)
    setLoadError(null)
    try {
      const cfg = await getNotificationSettings(signal)
      if (signal?.aborted) return
      applyFromServer(cfg)
      setLoaded(true)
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
    const offlineText = offlineGraceMinutes.trim()
    const offlineGrace = Number(offlineText)
    if (!/^\d+$/.test(offlineText) || !Number.isInteger(offlineGrace) || offlineGrace < 0 || offlineGrace > 1440) {
      return { error: '离线告警宽限期需为 0 到 1440 的整数分钟' }
    }
    const latencyText = latencyGraceMinutes.trim()
    const latencyGrace = Number(latencyText)
    if (!/^\d+$/.test(latencyText) || !Number.isInteger(latencyGrace) || latencyGrace < 0 || latencyGrace > 1440) {
      return { error: '线路告警宽限期需为 0 到 1440 的整数分钟' }
    }
    const thresholdText = trafficThreshold.trim()
    const threshold = Number(thresholdText)
    if (!/^\d+$/.test(thresholdText) || !Number.isInteger(threshold) || threshold < 1 || threshold > 100) {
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
      enabled: true,
      telegram_enabled: telegramEnabled,
      telegram_chat_id: telegramChatID.trim(),
      telegram_api_base: telegramAPIBase.trim(),
      webhook_enabled: webhookEnabled,
      webhook_url: webhookURL.trim(),
      server_offline_enabled: true,
      offline_grace_minutes: offlineGrace,
      latency_down_enabled: true,
      latency_grace_minutes: latencyGrace,
      traffic_alert_enabled: true,
      traffic_threshold_percent: threshold,
      notify_recovery: true,
      message_template: messageTemplate.trim(),
    }
    if (telegramBotToken.trim()) {
      body.telegram_bot_token = telegramBotToken.trim()
    }
    if (webhookSecret.trim()) {
      body.webhook_secret = webhookSecret.trim()
    }
    return { body }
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

  const appendTemplateVar = (token: string) => {
    setMessageTemplate((prev) => (prev ? `${prev}${token}` : `${DEFAULT_TEMPLATE}\n${token}`))
  }

  return (
    <div className="ui-card settings-card settings-rows">
      <div
        className="settings-row settings-row-toggle"
        role="button"
        tabIndex={0}
        aria-expanded={expanded}
        onClick={() => setExpanded((prev) => !prev)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            setExpanded((prev) => !prev)
          }
        }}
      >
        <div className="settings-row-main">
          <b>告警通知</b>
        </div>
        <div className="settings-actions">
          <ChevronDown
            size={16}
            className={`settings-row-chev${expanded ? ' is-open' : ''}`}
            aria-hidden="true"
          />
        </div>
      </div>

      {loadError && (
        <div className="settings-row">
          <Alert
            className="settings-notify-alert"
            variant="destructive"
            showIcon
            action={
              <Button type="button" size="sm" variant="ghost" onClick={() => void load()}>
                重试
              </Button>
            }
          >
            {loadError}
          </Alert>
        </div>
      )}

      {expanded && !loadError && (
        <>
          <div className="settings-notify-section">
            <div className="settings-row">
              <div className="settings-row-main">
                <b>Telegram</b>
              </div>
              <div className="settings-actions">
                <Switch
                  size="sm"
                  checked={telegramEnabled}
                  aria-label="Telegram 通知开关"
                  onCheckedChange={setTelegramEnabled}
                />
              </div>
            </div>
            {telegramEnabled && (
              <div className="settings-notify-fields">
                <label className="settings-notify-field">
                  <span>Bot Token</span>
                  <Input
                    className="h-[34px]"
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
                    className="h-[34px]"
                    value={telegramChatID}
                    onChange={(e) => setTelegramChatID(e.target.value)}
                    placeholder="-1001234567890"
                  />
                </label>
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>API 地址（可选）</span>
                  <Input
                    className="h-[34px]"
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
                  size="sm"
                  checked={webhookEnabled}
                  aria-label="Webhook 通知开关"
                  onCheckedChange={setWebhookEnabled}
                />
              </div>
            </div>
            {webhookEnabled && (
              <div className="settings-notify-fields">
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>Webhook URL</span>
                  <Input
                    className="h-[34px]"
                    value={webhookURL}
                    onChange={(e) => setWebhookURL(e.target.value)}
                    placeholder="https://example.com/webhook"
                  />
                </label>
                <label className="settings-notify-field settings-notify-field-wide">
                  <span>签名密钥（可选）</span>
                  <Input
                    className="h-[34px]"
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
              <b>离线告警</b>
            </div>
            <div className="settings-actions">
              <div className="settings-notify-inline-num">
                <Input
                  aria-label="离线告警宽限期（分钟）"
                  className="settings-notify-num h-[34px]"
                  inputMode="numeric"
                  value={offlineGraceMinutes}
                  onChange={(e) => setOfflineGraceMinutes(e.target.value)}
                />
                <span className="settings-row-meta">分钟</span>
              </div>
            </div>
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>线路告警</b>
            </div>
            <div className="settings-actions">
              <div className="settings-notify-inline-num">
                <Input
                  aria-label="线路告警宽限期（分钟）"
                  className="settings-notify-num h-[34px]"
                  inputMode="numeric"
                  value={latencyGraceMinutes}
                  onChange={(e) => setLatencyGraceMinutes(e.target.value)}
                />
                <span className="settings-row-meta">分钟</span>
              </div>
            </div>
          </div>

          <div className="settings-row">
            <div className="settings-row-main">
              <b>流量告警</b>
            </div>
            <div className="settings-actions">
              <div className="settings-notify-inline-num">
                <Input
                  aria-label="流量告警阈值"
                  className="settings-notify-num h-[34px]"
                  inputMode="numeric"
                  value={trafficThreshold}
                  onChange={(e) => setTrafficThreshold(e.target.value)}
                />
                <span className="settings-row-meta">%</span>
              </div>
            </div>
          </div>

          <div className="settings-notify-tpl">
            <div className="settings-notify-tpl-head">
              <b>信息模板</b>
              <div className="settings-notify-vars">
                {TEMPLATE_VARS.map((v) => (
                  <button
                    key={v}
                    type="button"
                    className="settings-notify-var mono"
                    onClick={() => appendTemplateVar(v)}
                  >
                    {v}
                  </button>
                ))}
              </div>
            </div>
            <Textarea
              aria-label="信息模板"
              rows={5}
              className="mono"
              value={messageTemplate}
              onChange={(e) => setMessageTemplate(e.target.value)}
              placeholder={DEFAULT_TEMPLATE}
            />
          </div>

          <div className="settings-card-foot">
            <div className="settings-actions">
              <Button
                type="button"
                variant="outline"
                className="h-[34px] gap-1.5 px-3.5 text-[13px]"
                loading={testing}
                disabled={!loaded || loading || saving || (!telegramEnabled && !webhookEnabled)}
                onClick={() => void onTest()}
              >
                <Send className="size-3.5" />
                测试发送
              </Button>
              <Button
                type="button"
                className="h-[34px] px-3.5 text-[13px]"
                loading={saving}
                disabled={!loaded || loading || testing}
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
