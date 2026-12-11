import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import { createServer, deleteServer, getOverview, getServer, getServersMeta, updateServer } from '../../../lib/api'
import { copyToClipboard } from '../../../lib/util'
import type { Server } from '../../../lib/types'
import { DialogHost, Modal } from '../../../components/kit/dialogs'
import { message } from '../../../components/kit/feedback'
import Servers from './Servers'
import { ServerOverviewCard } from './ServerOverviewCard'

vi.mock('../../../hooks/useSSE', () => ({ useSSE: vi.fn(() => ({ connected: true })) }))
vi.mock('../../../lib/api', () => ({
  createServer: vi.fn(), deleteServer: vi.fn(), updateServer: vi.fn(), getServer: vi.fn(), getServersMeta: vi.fn(), getOverview: vi.fn(),
  errMsg: (error: Error) => error.message, isCanceledRequest: () => false,
}))
vi.mock('../../../lib/util', async (original) => ({
  ...await original<typeof import('../../../lib/util')>(),
  copyToClipboard: vi.fn(async () => {}),
}))

const server = {
  id: 2, name: 'Frankfurt', address: 'fra.example.com', remark: 'Backup exit',
  online: false, traffic_reset_day: 1,
} as Server
const metadata = (servers: Server[]) => ({ servers, latest_agent_version: 'v1.0.7' })

beforeEach(() => {
  vi.resetAllMocks()
  // jsdom only provides localStorage when node is given --localstorage-file,
  // while CI has one. Install a real in-memory store so component state cannot
  // leak between tests in either environment.
  const values = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => { values.set(key, String(value)) },
    removeItem: (key: string) => { values.delete(key) },
    clear: () => values.clear(),
    key: (index: number) => [...values.keys()][index] ?? null,
    get length() { return values.size },
  })
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === '(prefers-reduced-motion: reduce)',
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  vi.mocked(getServersMeta).mockResolvedValue(metadata([server]))
  vi.mocked(getServer).mockResolvedValue({ server, install_command: 'curl -fsSL https://panel.example.com/api/agent/install.sh | sh -s -- --code fresh123', public_url: '' })
  vi.mocked(getOverview).mockResolvedValue({ users_total: 0 } as Awaited<ReturnType<typeof getOverview>>)
  vi.mocked(updateServer).mockResolvedValue({ ok: true })
  vi.mocked(createServer).mockResolvedValue({ server, install_command: 'install-agent', public_url: '' })
})
afterEach(() => { cleanup(); Modal.destroyAll(); vi.unstubAllGlobals() })

describe('server remarks', () => {
  it('keeps addresses out of the row and shows them in the network popover', async () => {
    vi.mocked(getServersMeta).mockResolvedValue(metadata([{ ...server, public_ip: '203.0.113.7', public_ipv6: '2001:db8::7' }]))
    render(<MemoryRouter><Servers /></MemoryRouter>)
    const row = (await screen.findByText('Frankfurt')).closest('.srv-row')
    expect(row?.textContent).not.toContain('203.0.113.7')
    expect(row?.textContent).not.toContain('2001:db8::7')
    fireEvent.click(screen.getByRole('button', { name: 'Frankfurt 的网络地址' }))
    expect(await screen.findByText('203.0.113.7')).toBeTruthy()
    expect(screen.getByText('2001:db8::7')).toBeTruthy()
    expect(screen.getByText('fra.example.com')).toBeTruthy()
    expect(screen.getByText('双栈')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '复制 Frankfurt IPv4' }))
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith('203.0.113.7'))
  })

  it('copies every address at once', async () => {
    vi.mocked(getServersMeta).mockResolvedValue(metadata([{ ...server, public_ip: '203.0.113.7', public_ipv6: '2001:db8::7' }]))
    render(<MemoryRouter><Servers /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Frankfurt 的网络地址' }))
    fireEvent.click(await screen.findByRole('button', { name: '复制全部地址' }))
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith('IPv4: 203.0.113.7\nIPv6: 2001:db8::7\n域名: fra.example.com'))
  })

  it('shows the export domain and no address kind when the agent has not reported yet', async () => {
    vi.mocked(getServersMeta).mockResolvedValue(metadata([{ ...server, address: 'node.example.com', public_ip: '', public_ipv6: '' }]))
    render(<MemoryRouter><Servers /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Frankfurt 的网络地址' }))
    expect(screen.getByText('无地址')).toBeTruthy()
    expect(screen.getByText('node.example.com')).toBeTruthy()
    expect(screen.queryByText('尚未上报地址')).toBeNull()
  })

  it('no longer offers an address hiding toggle', async () => {
    render(<MemoryRouter><Servers /></MemoryRouter>)
    await screen.findByText('Frankfurt')
    expect(screen.queryByRole('button', { name: '隐藏服务器地址' })).toBeNull()
  })

  it('offers deletion directly without a duplicate sort menu', async () => {
    render(<MemoryRouter><Servers /></MemoryRouter>)
    await screen.findByText('Frankfurt')
    expect(screen.queryByRole('button', { name: 'Frankfurt 更多操作' })).toBeNull()
    expect(screen.getByRole('button', { name: '删除 Frankfurt' })).toBeTruthy()
    expect(screen.queryByText('上移')).toBeNull()
    expect(screen.queryByText('下移')).toBeNull()
  })
  it('never shows an inbound count in the server list', async () => {
    const serverWithInbounds = {
      ...server,
      inbounds: [
        { id: 1, tag: 'ss-main' },
        { id: 2, tag: 'snell-main' },
        { id: 3, tag: 'trojan-main' },
      ],
    } as Server
    vi.mocked(getServersMeta).mockResolvedValue(metadata([serverWithInbounds]))

    render(<MemoryRouter><Servers /></MemoryRouter>)
    const row = (await screen.findByText('Frankfurt')).closest('.srv-row')

    expect(row).toBeTruthy()
    expect(row?.textContent).not.toContain('入站')
  })

  it('shows a saved remark in the server list and submits edits, including clearing it', async () => {
    render(<MemoryRouter><Servers /></MemoryRouter>)
    expect((await screen.findByText('Backup exit')).getAttribute('title')).toBe('Backup exit')
    fireEvent.click(screen.getByRole('button', { name: '编辑 Frankfurt' }))
    expect((screen.getByLabelText('备注') as HTMLInputElement).value).toBe('Backup exit')
    fireEvent.change(screen.getByLabelText('备注'), { target: { value: '' } })
    vi.mocked(getServersMeta).mockResolvedValue(metadata([{ ...server, remark: '' }]))
    fireEvent.click(screen.getByRole('button', { name: '确定' }))
    await waitFor(() => expect(updateServer).toHaveBeenCalledWith(2, expect.objectContaining({ remark: '' })))
    await waitFor(() => expect(screen.queryByText('Backup exit')).toBeNull())
  })

  it('sends the remark when creating a server and displays the returned list entry', async () => {
    vi.mocked(getServersMeta).mockResolvedValue(metadata([]))
    render(<MemoryRouter><Servers /></MemoryRouter>)
    await screen.findByText('暂无服务器')
    fireEvent.click(screen.getByRole('button', { name: '新增服务器' }))
    fireEvent.change(screen.getByLabelText(/名称/), { target: { value: 'Frankfurt' } })
    fireEvent.change(screen.getByLabelText('备注'), { target: { value: 'Backup exit' } })
    vi.mocked(getServersMeta).mockResolvedValue(metadata([server]))
    fireEvent.click(screen.getByRole('button', { name: '确定' }))
    await waitFor(() => expect(createServer).toHaveBeenCalledWith(expect.objectContaining({ remark: 'Backup exit' })))
    await screen.findByText('Backup exit')
  })

  it('keeps server actions available without repeating the identity heading', () => {
    const props = {
      busy: '',
      onInstallSingbox: vi.fn(), onUninstallSingbox: vi.fn(),
      onInstallAgent: vi.fn(), onUninstallAgent: vi.fn(), onImport: vi.fn(),
      onEditConfig: vi.fn(), onRestart: vi.fn(), onExport: vi.fn(),
    }
    render(<ServerOverviewCard server={server} {...props} />)
    expect(screen.queryByText('Backup exit')).toBeNull()
    expect(screen.getByRole('button', { name: '导出节点' })).toBeTruthy()
    expect(screen.queryByText('导出订阅')).toBeNull()
  })

  it('updates rates, load, memory and online status live from server_status_batch SSE events', async () => {
    let onMessage: ((msg: SSEMessage) => void) | undefined
    vi.mocked(useSSE).mockImplementation((_url, _enabled, cb) => {
      onMessage = cb
      return { connected: true }
    })
    render(<MemoryRouter><Servers /></MemoryRouter>)
    const row = (await screen.findByText('Frankfurt')).closest('.srv-row')
    expect(row?.textContent).toContain('离线')
    expect(useSSE).toHaveBeenCalledWith('/api/admin/servers/live', true, expect.any(Function))

    act(() => {
      onMessage?.({
        kind: 'server_status_batch',
        ts: Date.now(),
        data: [{
          server_id: 2,
          online: true,
          load1: 0.75,
          mem_used: 512 * 1024 * 1024,
          mem_total: 1024 * 1024 * 1024,
          traffic_available: true,
          traffic_download_rate: 2048,
          traffic_upload_rate: 1024,
        }],
      })
    })
    expect(row?.textContent).toContain('在线')
    expect(row?.textContent).toContain('0.75')
    expect(row?.textContent).toContain('50%')
    await waitFor(() => {
      expect(row?.textContent).toContain('2.00 KB/s')
      expect(row?.textContent).toContain('1.00 KB/s')
    })
  })

  it('renders filtered empty state when no servers match online or offline filter', async () => {
    render(<MemoryRouter><Servers /></MemoryRouter>)
    await screen.findByText('Frankfurt')

    fireEvent.click(screen.getByRole('tab', { name: /^在线/ }))
    expect(await screen.findByText('暂无在线服务器')).toBeTruthy()
    expect(screen.queryByRole('list')).toBeNull()

    vi.mocked(getServersMeta).mockResolvedValueOnce(metadata([{ ...server, online: true, load1: 0.25 }]))
    cleanup()
    render(<MemoryRouter><Servers /></MemoryRouter>)
    await screen.findByText('Frankfurt')

    fireEvent.click(screen.getByRole('tab', { name: /^离线/ }))
    expect(await screen.findByText('暂无离线服务器')).toBeTruthy()
    expect(screen.queryByRole('list')).toBeNull()
  })

  it('shows server deletion failure inline in the confirm dialog without a duplicate toast', async () => {
    const errorToast = vi.spyOn(message, 'error')
    vi.mocked(deleteServer).mockRejectedValueOnce(new Error('删除失败：节点繁忙'))
    render(<MemoryRouter><Servers /><DialogHost /></MemoryRouter>)
    await screen.findByText('Frankfurt')

    fireEvent.click(screen.getByRole('button', { name: '删除 Frankfurt' }))
    const dialog = screen.getByRole('alertdialog', { name: '删除服务器' })
    fireEvent.click(within(dialog).getByRole('button', { name: '删除' }))

    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toContain('删除失败：节点繁忙')
    expect(errorToast).not.toHaveBeenCalled()
  })

  it('offers a direct install command button on offline server rows', async () => {
    render(<MemoryRouter><Servers /><DialogHost /></MemoryRouter>)
    await screen.findByText('Frankfurt')

    fireEvent.click(screen.getByRole('button', { name: '安装命令 Frankfurt' }))
    await waitFor(() => expect(getServer).toHaveBeenCalledWith(2))
    expect(await screen.findByText('在服务器上以 root 执行')).toBeTruthy()
    expect(screen.getByText(/--code fresh123/)).toBeTruthy()
  })
})
