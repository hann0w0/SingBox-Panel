import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import NotificationSettingsPanel from './NotificationSettingsPanel'
import {
  getNotificationSettings,
  testNotification,
  updateNotificationSettings,
} from '../../../lib/api'

vi.mock('../../../lib/api', () => ({
  getNotificationSettings: vi.fn(),
  updateNotificationSettings: vi.fn(),
  testNotification: vi.fn(),
  isCanceledRequest: () => false,
  errMsg: (e: unknown) => (e instanceof Error ? e.message : String(e)),
}))

const baseConfig = {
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

beforeEach(() => {
  vi.mocked(getNotificationSettings).mockResolvedValue({ ...baseConfig })
  vi.mocked(updateNotificationSettings).mockImplementation(async (body) => ({
    ...baseConfig,
    ...body,
    telegram_bot_token_set: Boolean(body.telegram_bot_token),
    webhook_secret_set: Boolean(body.webhook_secret),
  }))
  vi.mocked(testNotification).mockResolvedValue({ ok: true })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('NotificationSettingsPanel', () => {
  it('starts collapsed, hides alert rule switches and recovery row, configures template and saves', async () => {
    render(<NotificationSettingsPanel />)

    await waitFor(() => expect(getNotificationSettings).toHaveBeenCalled())
    expect(screen.queryByRole('switch', { name: 'Telegram 通知开关' })).toBeNull()

    // Expand collapsible card
    fireEvent.click(screen.getByText('告警通知'))
    expect(screen.queryByText('恢复通知')).toBeNull()

    fireEvent.click(screen.getByRole('switch', { name: 'Telegram 通知开关' }))
    fireEvent.change(screen.getByLabelText('Bot Token'), { target: { value: '123:TOKEN' } })
    fireEvent.change(screen.getByLabelText('Chat ID'), { target: { value: '-100999' } })

    fireEvent.click(screen.getByRole('switch', { name: 'Webhook 通知开关' }))
    fireEvent.change(screen.getByLabelText('Webhook URL'), { target: { value: 'https://hooks.example.com/alert' } })

    fireEvent.change(screen.getByLabelText('离线告警宽限期（分钟）'), { target: { value: '10' } })
    fireEvent.change(screen.getByLabelText('线路告警宽限期（分钟）'), { target: { value: '3' } })
    fireEvent.change(screen.getByLabelText('流量告警阈值'), { target: { value: '90' } })
    fireEvent.change(screen.getByLabelText('信息模板'), { target: { value: '{{title}} - {{message}}' } })

    fireEvent.click(screen.getByRole('button', { name: '测试发送' }))
    await waitFor(() =>
      expect(testNotification).toHaveBeenCalledWith(
        expect.objectContaining({
          telegram_enabled: true,
          telegram_bot_token: '123:TOKEN',
          telegram_chat_id: '-100999',
          webhook_enabled: true,
          webhook_url: 'https://hooks.example.com/alert',
          offline_grace_minutes: 10,
          latency_grace_minutes: 3,
          traffic_threshold_percent: 90,
          message_template: '{{title}} - {{message}}',
        }),
      ),
    )

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateNotificationSettings).toHaveBeenCalledWith(
        expect.objectContaining({
          enabled: true,
          server_offline_enabled: true,
          offline_grace_minutes: 10,
          latency_down_enabled: true,
          latency_grace_minutes: 3,
          traffic_alert_enabled: true,
          traffic_threshold_percent: 90,
          notify_recovery: true,
          message_template: '{{title}} - {{message}}',
        }),
      ),
    )
  })

  it('shows inline error with retry when loading fails', async () => {
    vi.mocked(getNotificationSettings).mockRejectedValueOnce(new Error('load failed'))
    render(<NotificationSettingsPanel />)

    expect(await screen.findByText('load failed')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => expect(screen.queryByText('load failed')).toBeNull())
  })

  it('disables save and test actions until initial settings load completes', async () => {
    let resolveLoad!: (cfg: typeof baseConfig) => void
    vi.mocked(getNotificationSettings).mockReturnValueOnce(new Promise((resolve) => { resolveLoad = resolve }))

    render(<NotificationSettingsPanel />)
    fireEvent.click(screen.getByText('告警通知'))
    expect((screen.getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: '测试发送' }) as HTMLButtonElement).disabled).toBe(true)

    resolveLoad({ ...baseConfig, webhook_enabled: true, webhook_url: 'https://hooks.example.com/alert' })
    await waitFor(() => {
      expect((screen.getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(false)
      expect((screen.getByRole('button', { name: '测试发送' }) as HTMLButtonElement).disabled).toBe(false)
    })
  })

  it('rejects empty numeric inputs on save instead of coercing to zero', async () => {
    render(<NotificationSettingsPanel />)
    await waitFor(() => expect(getNotificationSettings).toHaveBeenCalled())

    fireEvent.click(screen.getByText('告警通知'))
    fireEvent.change(screen.getByLabelText('流量告警阈值'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    expect(updateNotificationSettings).not.toHaveBeenCalled()
  })
})
