import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DialogHost, message } from '../../../components/kit'
import Settings, { compareVersions } from './Settings'
import {
  downloadBackup,
  getMaintenanceInfo,
  getMonitorSettings,
  getNotificationSettings,
  getOneDriveStatus,
  listLatencyTasks,
  listPanelReleases,
  listServers,
  restoreBackup,
} from '../../../lib/api'

vi.mock('../../../lib/api', () => ({
  getMaintenanceInfo: vi.fn(),
  getMonitorSettings: vi.fn(),
  updateMonitorSettings: vi.fn(),
  getNotificationSettings: vi.fn(),
  updateNotificationSettings: vi.fn(),
  testNotification: vi.fn(),
  listLatencyTasks: vi.fn(),
  createLatencyTask: vi.fn(),
  updateLatencyTask: vi.fn(),
  deleteLatencyTask: vi.fn(),
  listServers: vi.fn(),
  getOneDriveStatus: vi.fn(),
  listPanelReleases: vi.fn(),
  downloadBackup: vi.fn(),
  restoreBackup: vi.fn(),
  selfUpdate: vi.fn(),
  startOneDriveAuth: vi.fn(),
  pollOneDriveAuth: vi.fn(),
  syncOneDriveBackup: vi.fn(),
  downloadOneDriveBackup: vi.fn(),
  restoreOneDriveBackup: vi.fn(),
  deleteOneDriveBackup: vi.fn(),
  isCanceledRequest: () => false,
  errMsg: (e: unknown) => (e instanceof Error ? e.message : String(e)),
}))

beforeEach(() => {
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.mocked(getMaintenanceInfo).mockResolvedValue({
    current_version: 'v1.0.17',
    latest_version: 'v1.0.17',
    has_update: false,
    update_supported: true,
    deployment: 'binary',
    db_driver: 'sqlite',
    uptime_seconds: 120,
  } as never)
  vi.mocked(getOneDriveStatus).mockResolvedValue({
    connected: false,
    files: [],
  } as never)
  vi.mocked(getMonitorSettings).mockResolvedValue({ host_monitor_enabled: true })
  vi.mocked(getNotificationSettings).mockResolvedValue({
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
  })
  vi.mocked(listLatencyTasks).mockResolvedValue([])
  vi.mocked(listServers).mockResolvedValue([])
  vi.mocked(listPanelReleases).mockResolvedValue([])
  vi.mocked(downloadBackup).mockResolvedValue(undefined as never)
  vi.mocked(restoreBackup).mockResolvedValue({ ok: true, message: 'ok', restarting: false } as never)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('Settings', () => {
  it('selects, removes, and submits a local backup archive in the restore view', async () => {
    render(<><Settings /><DialogHost /></>)

    fireEvent.click(screen.getByRole('tab', { name: '备份' }))
    const restoreBtn = screen.getByRole('button', { name: '恢复并重启' }) as HTMLButtonElement
    expect(restoreBtn.disabled).toBe(true)

    const file = new File(['archive-bytes'], 'panel-backup.tar.gz', { type: 'application/gzip' })
    const input = screen.getByLabelText('选择备份文件')
    fireEvent.change(input, { target: { files: [file] } })

    expect(await screen.findByText('panel-backup.tar.gz')).toBeTruthy()
    expect(restoreBtn.disabled).toBe(false)

    // Remove disables restore again
    fireEvent.click(screen.getByRole('button', { name: '移除文件' }))
    expect(screen.queryByText('panel-backup.tar.gz')).toBeNull()
    expect(restoreBtn.disabled).toBe(true)

    // Re-select via file input and confirm restore
    fireEvent.change(input, { target: { files: [file] } })
    expect(await screen.findByText('panel-backup.tar.gz')).toBeTruthy()
    fireEvent.click(restoreBtn)
    fireEvent.click(await screen.findByRole('button', { name: '确认恢复' }))

    await waitFor(() => expect(restoreBackup).toHaveBeenCalledWith(file))
  })

  it('shows error state with retry button without duplicate toast when version info fails to load', async () => {
    const errorToast = vi.spyOn(message, 'error')
    vi.mocked(getMaintenanceInfo).mockRejectedValueOnce(new Error('network down'))

    render(<Settings />)

    expect(await screen.findByText('加载失败')).toBeTruthy()
    expect(screen.getByText('network down')).toBeTruthy()
    expect(errorToast).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    expect((await screen.findAllByText('v1.0.17')).length).toBeGreaterThan(0)
    errorToast.mockRestore()
  })

  it('keeps local backup available while OneDrive status fails and retries without duplicate toast', async () => {
    const errorToast = vi.spyOn(message, 'error')
    vi.mocked(getOneDriveStatus).mockRejectedValueOnce(new Error('onedrive timeout'))

    render(<Settings />)
    fireEvent.click(screen.getByRole('tab', { name: '备份' }))

    expect(await screen.findByText('本地备份')).toBeTruthy()
    expect(await screen.findByText('onedrive timeout')).toBeTruthy()
    expect(errorToast).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: '下载' }))
    await waitFor(() => expect(downloadBackup).toHaveBeenCalledTimes(1))

    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    expect(await screen.findByText('OneDrive')).toBeTruthy()
    errorToast.mockRestore()
  })

  it('shows releasesError details in place with an explicit retry button', async () => {
    vi.mocked(listPanelReleases)
      .mockRejectedValueOnce(new Error('github rate limit exceeded'))
      .mockResolvedValueOnce([
        { version: 'v1.0.18', current: false, prerelease: false, published_at: '2026-12-01T00:00:00Z' },
      ] as never)

    render(<Settings />)

    expect(await screen.findByText('github rate limit exceeded')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '重试' }))

    await waitFor(() => expect(listPanelReleases).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.queryByText('github rate limit exceeded')).toBeNull())
  })

  it('orders pre-release versions before final releases without breaking edge tags', () => {
    expect(compareVersions('v1.0.18', 'v1.0.18-rc.1')).toBe(1)
    expect(compareVersions('v1.0.18-rc.1', 'v1.0.18')).toBe(-1)
    expect(compareVersions('v1.0.18-rc.10', 'v1.0.18-rc.2')).toBe(1)
    expect(compareVersions('v1.0.18-edge.a38152651ae5', 'v1.0.18')).toBe(0)
    expect(compareVersions('dev', 'v1.0.18')).toBe(0)
  })
})
