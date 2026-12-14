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
  enabled: false,
  telegram_enabled: false,
  telegram_bot_token_set: false,
  telegram_chat_id: '',
  telegram_api_base: '',
  webhook_enabled: false,
  webhook_url: '',
  webhook_secret_set: false,
  server_offline_enabled: true,
  latency_down_enabled: true,
  traffic_alert_enabled: true,
  traffic_threshold_percent: 80,
  grace_minutes: 5,
  notify_recovery: true,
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
  it('enables notification, configures Telegram + Webhook + grace period, tests and saves', async () => {
    render(<NotificationSettingsPanel />)

    const master = await screen.findByRole('switch', { name: '告警通知开关' })
    await waitFor(() => expect((master as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(master)

    fireEvent.click(screen.getByRole('switch', { name: 'Telegram 通知开关' }))
    fireEvent.change(screen.getByLabelText('Bot Token'), { target: { value: '123:TOKEN' } })
    fireEvent.change(screen.getByLabelText('Chat ID'), { target: { value: '-100999' } })

    fireEvent.click(screen.getByRole('switch', { name: 'Webhook 通知开关' }))
    fireEvent.change(screen.getByLabelText('Webhook URL'), { target: { value: 'https://hooks.example.com/alert' } })

    fireEvent.change(screen.getByLabelText('宽限期（分钟）'), { target: { value: '10' } })
    fireEvent.change(screen.getByLabelText('流量告警阈值'), { target: { value: '90' } })

    fireEvent.click(screen.getByRole('button', { name: '测试发送' }))
    await waitFor(() =>
      expect(testNotification).toHaveBeenCalledWith(
        expect.objectContaining({
          telegram_enabled: true,
          telegram_bot_token: '123:TOKEN',
          telegram_chat_id: '-100999',
          webhook_enabled: true,
          webhook_url: 'https://hooks.example.com/alert',
          grace_minutes: 10,
          traffic_threshold_percent: 90,
        }),
      ),
    )

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateNotificationSettings).toHaveBeenCalledWith(
        expect.objectContaining({
          enabled: true,
          telegram_enabled: true,
          webhook_enabled: true,
          server_offline_enabled: true,
          latency_down_enabled: true,
          traffic_alert_enabled: true,
          grace_minutes: 10,
          traffic_threshold_percent: 90,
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
})
