// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createUser, getUserSubFetches, getUserTraffic } from '../../../lib/api'
import type { User, UserTrafficRange, UserTrafficSeries } from '../../../lib/types'
import { SubscriptionHistory, UserAccountDialog } from './UserDialogs'

vi.mock('../../../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../../lib/api')>()
  return {
    ...actual,
    createUser: vi.fn(),
    getUserTraffic: vi.fn(),
    getUserSubFetches: vi.fn(),
  }
})

function series(range: UserTrafficRange, download: number, upload: number): UserTrafficSeries {
  return {
    range,
    step_seconds: range === '24h' ? 3600 : 86400,
    timezone: 'Asia/Shanghai',
    upload,
    download,
    points: [
      { time: '2026-12-23T16:00:00Z', upload, download, upload_rate: 0, download_rate: 0, tcp_connections: 0, udp_connections: 0 },
    ],
    inbounds: [
      {
        server_id: 21,
        server_name: 'DMIT LAX',
        inbound_id: 1,
        tag: 'anytls',
        port: 443,
        type: 'anytls',
        deleted: false,
        upload,
        download,
      },
    ],
  }
}

const user: User = {
  id: 17,
  email: 'KaranocaVe',
  role: 'user',
  enabled: true,
  forwarding_enabled: false,
  server_ids: [21],
  inbound_ids: [1],
  expire_at: null,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    disconnect() {}
  })
  vi.mocked(getUserSubFetches).mockResolvedValue({ total: 0, until: '2026-12-24T04:00:00Z', ips: [] })
  vi.mocked(getUserTraffic).mockImplementation(async (_id, range = '30d') => {
    if (range === '24h') return series('24h', 1024, 2048)
    if (range === '7d') return series('7d', 1024 * 1024, 2 * 1024 * 1024)
    return series('30d', 10 * 1024 * 1024, 20 * 1024 * 1024)
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('SubscriptionHistory node traffic range switcher', () => {
  it('switches node traffic between 1d, 7d, and 30d with caching', async () => {
    render(
      <MemoryRouter>
        <SubscriptionHistory user={user} open onClose={vi.fn()} />
      </MemoryRouter>,
    )

    const nodeCard = await screen.findByLabelText('节点流量')
    expect(await within(nodeCard).findByText('30.00 MB')).toBeTruthy()
    expect(getUserTraffic).toHaveBeenCalledTimes(1)
    expect(getUserTraffic).toHaveBeenLastCalledWith(17, '30d', expect.any(AbortSignal))

    fireEvent.click(within(nodeCard).getByRole('tab', { name: '1天' }))
    expect(await within(nodeCard).findByText('3.00 KB')).toBeTruthy()
    expect(getUserTraffic).toHaveBeenCalledWith(17, '24h', expect.any(AbortSignal))

    fireEvent.click(within(nodeCard).getByRole('tab', { name: '7天' }))
    expect(await within(nodeCard).findByText('3.00 MB')).toBeTruthy()
    expect(getUserTraffic).toHaveBeenCalledWith(17, '7d', expect.any(AbortSignal))

    fireEvent.click(within(nodeCard).getByRole('tab', { name: '30天' }))
    await waitFor(() => expect(within(nodeCard).getByText('30.00 MB')).toBeTruthy())
    expect(getUserTraffic).toHaveBeenCalledTimes(3)
  })
})

describe('UserAccountDialog quota validation', () => {
  it('validates traffic limit and reset day inline and accepts fractional GB', async () => {
    const onSaved = vi.fn()
    const onClose = vi.fn()
    vi.mocked(createUser).mockResolvedValue({ ...user, email: 'alice' })

    render(<UserAccountDialog onClose={onClose} onSaved={onSaved} />)

    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'alice' } })
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'secret123' } })
    fireEvent.change(screen.getByLabelText('流量限额 (GB)'), { target: { value: '-5' } })
    fireEvent.click(screen.getByRole('button', { name: '确定' }))

    expect(await screen.findByText('流量限额必须为非负数字')).toBeTruthy()
    expect(createUser).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('流量限额 (GB)'), { target: { value: '12.5' } })
    fireEvent.change(screen.getByLabelText('重置日 (1–31)'), { target: { value: '32' } })
    fireEvent.click(screen.getByRole('button', { name: '确定' }))

    expect(await screen.findByText('重置日需为 1–31 的整数')).toBeTruthy()
    expect(createUser).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('重置日 (1–31)'), { target: { value: '15' } })
    fireEvent.click(screen.getByRole('button', { name: '确定' }))

    await waitFor(() =>
      expect(createUser).toHaveBeenCalledWith(
        expect.objectContaining({
          email: 'alice',
          traffic_limit: Math.round(12.5 * 1024 ** 3),
          traffic_reset_day: 15,
        }),
      ),
    )
    expect(onSaved).toHaveBeenCalled()
    expect(onClose).toHaveBeenCalled()
  })
})
