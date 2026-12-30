import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import { applyServerConfig, getServer, getServerHostTraffic, getServerTraffic, listOutbounds, listRules, listServerAuthUsers, reorderInbounds, reorderOutbounds, reorderRules, serviceAction, testOutbound, uninstallAgent, uninstallSingbox, updateInbound } from '../../../lib/api'
import type { ServerAuthUser } from '../../../lib/api'
import type { Inbound, Server } from '../../../lib/types'
import ServerDetail from './ServerDetail'
import { TooltipProvider } from '../../../components/ui/tooltip'
import { message } from '../../../components/ui/toast'

vi.mock('../../../hooks/useSSE', () => ({ useSSE: vi.fn(() => ({ connected: true })) }))
vi.mock('../../../lib/api', async (original) => ({
  ...await original<typeof import('../../../lib/api')>(),
  applyServerConfig: vi.fn(), getServer: vi.fn(), getServerHostTraffic: vi.fn(), getServerTraffic: vi.fn(), listOutbounds: vi.fn(), listRules: vi.fn(), listServerAuthUsers: vi.fn(), reorderInbounds: vi.fn(), reorderOutbounds: vi.fn(), reorderRules: vi.fn(), serviceAction: vi.fn(), testOutbound: vi.fn(), uninstallAgent: vi.fn(), uninstallSingbox: vi.fn(), updateInbound: vi.fn(),
}))
vi.mock('./InboundForm', () => ({ default: () => null }))
vi.mock('./RoutingForms', () => ({
  OutboundForm: () => null,
  RuleForm: ({ open, users, usersError, onRetryUsers, onSaved }: { open: boolean; users: ServerAuthUser[]; usersError?: string | null; onRetryUsers?: () => void; onSaved: () => void }) => open ? (
    <div role="group" aria-label="可选路由用户">
      {users.map((user) => <span key={user.id}>{user.name}</span>)}
      {usersError ? <button type="button" onClick={onRetryUsers}>重试路由用户</button> : null}
      <button onClick={onSaved}>保存规则并刷新</button>
    </div>
  ) : null,
}))
vi.mock('./ServerDialogs', () => ({ ConfigEditorModal: () => null, ImportPreviewModal: () => null, InstallSingboxModal: () => null }))
vi.mock('./NodeFormatsModal', () => ({ NodeFormatsExportModal: () => null }))
vi.mock('./ServerOverviewCard', () => ({
  ServerOverviewCard: ({ onUninstallAgent, onUninstallSingbox, onRestart }: { onUninstallAgent?: () => void; onUninstallSingbox?: () => void; onRestart?: () => void }) => (
    <div>
      <button type="button" onClick={onUninstallAgent}>触发卸载 Agent</button>
      <button type="button" onClick={onUninstallSingbox}>触发卸载 sing-box</button>
      <button type="button" onClick={onRestart}>触发重启 sing-box</button>
    </div>
  ),
}))
vi.mock('./ServerTraffic', () => ({ default: () => null, ProtocolTag: () => null, TrafficTrend: () => null }))
vi.mock('./LatencyCard', () => ({ default: () => null }))
vi.mock('../logs/Logs', () => ({ default: () => null }))

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (cause: Error) => void
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}
function SwitchServer() {
  const navigate = useNavigate()
  return <button onClick={() => navigate('/admin/servers/2/rules')}>切换服务器</button>
}
const mount = (path = '/admin/servers/1/rules') => render(<MemoryRouter initialEntries={[path]}><TooltipProvider><SwitchServer /><Routes><Route path="/admin/servers/:id/:section?" element={<ServerDetail />} /></Routes></TooltipProvider></MemoryRouter>)
const alice: ServerAuthUser = { id: 1, name: 'alice', auth_user: 'auth-alice' }
const bob: ServerAuthUser = { id: 2, name: 'bob', auth_user: 'auth-bob' }

beforeEach(() => {
  vi.resetAllMocks()
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === '(prefers-reduced-motion: reduce)',
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  vi.mocked(getServer).mockImplementation(async (sid) => ({ server: { id: sid, name: `Server ${sid}`, address: 'example.com', inbounds: [], config_mode: 'managed' } as unknown as Server, install_command: '', public_url: '' }))
  vi.mocked(listOutbounds).mockResolvedValue([])
  vi.mocked(listRules).mockResolvedValue([])
  vi.mocked(listServerAuthUsers).mockResolvedValue([bob])
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it('stages inbound toggles and shows the saved state after reloading', async () => {
  const inbound: Inbound = {
    id: 5, server_id: 1, tag: 'socks-in', type: 'socks', listen_port: 1080, enabled: true,
    settings: {}, remark: '', created_at: '', updated_at: '',
  }
  const disabled = { ...inbound, enabled: false }
  const response = {
    server: { id: 1, name: 'Server 1', inbounds: [inbound], config_mode: 'managed' } as Server,
    install_command: '', public_url: '',
  }
  const reload = deferred<typeof response>()
  vi.mocked(getServer).mockResolvedValueOnce(response).mockReturnValueOnce(reload.promise)
  vi.mocked(updateInbound).mockResolvedValueOnce({ inbound: disabled, apply_state: 'staged', config_dirty: true })

  mount('/admin/servers/1/inbounds')
  const toggle = await screen.findByRole<HTMLButtonElement>('switch', { name: '启用入站 socks-in' })
  expect(toggle.getAttribute('aria-checked')).toBe('true')
  await waitFor(() => expect(toggle.disabled).toBe(false))
  fireEvent.click(toggle)
  await waitFor(() => expect(getServer).toHaveBeenCalledTimes(2))
  expect(toggle.disabled).toBe(true)
  expect(updateInbound).toHaveBeenCalledWith(1, 5, { enabled: false })
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  expect(toggle.closest('tr')?.classList.contains('is-disabled')).toBe(true)
  expect(screen.getByRole('button', { name: '应用配置' })).toBeTruthy()

  await act(async () => reload.resolve({ ...response, server: { ...response.server, inbounds: [disabled], config_dirty: true } }))
  expect(toggle.getAttribute('aria-checked')).toBe('false')

  vi.mocked(updateInbound).mockRejectedValueOnce(new Error('请求失败'))
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.disabled).toBe(false))
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  expect(getServer).toHaveBeenCalledTimes(2)

  vi.mocked(updateInbound).mockResolvedValueOnce({ inbound, apply_state: 'staged', config_dirty: true })
  vi.mocked(getServer).mockResolvedValueOnce({ ...response, server: { ...response.server, config_dirty: true } })
  fireEvent.click(toggle)
  expect(updateInbound).toHaveBeenLastCalledWith(1, 5, { enabled: true })
  await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
  expect(toggle.closest('tr')?.classList.contains('is-disabled')).toBe(false)
})

it('keeps form controls editable for an imported raw configuration without a lock banner', async () => {
  vi.mocked(getServer).mockResolvedValue({ server: { id: 1, name: 'Imported', address: 'example.com', inbounds: [], config_mode: 'raw' } as unknown as Server, install_command: '', public_url: '' })
  vi.mocked(listRules).mockResolvedValue([{ id: 5, server_id: 1, outbound: 'direct', match: { domain: ['example.com'] }, enabled: true, sort: 0, remark: '' }])
  mount()
  const add = await screen.findByRole('button', { name: '新增规则' })
  for (const button of [add, screen.getByRole('button', { name: '编辑 第 1 条规则' }), screen.getByRole('button', { name: '删除 第 1 条规则' }), screen.getByRole('button', { name: '调整第 1 条规则顺序' })]) {
    expect(button.hasAttribute('disabled')).toBe(false)
  }
  expect(screen.queryByText('原始配置模式，面板编辑已锁定')).toBeNull()
  expect(screen.queryByRole('button', { name: '切换到面板管理' })).toBeNull()
  fireEvent.click(add)
  expect(screen.getByRole('group', { name: '可选路由用户' })).toBeTruthy()
})

it.each(['resolve', 'reject'] as const)('aborts a pending user request after the main load settles and ignores it on server switch (%s)', async (settle) => {
  const first = deferred<ServerAuthUser[]>()
  const second = deferred<ServerAuthUser[]>()
  vi.mocked(listServerAuthUsers).mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
  mount()
  await waitFor(() => expect(listServerAuthUsers).toHaveBeenCalledTimes(1))
  fireEvent.click(screen.getByRole('button', { name: '切换服务器' }))
  await waitFor(() => expect(listServerAuthUsers).toHaveBeenCalledTimes(2))
  expect(vi.mocked(listServerAuthUsers).mock.calls[0][1]?.aborted).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: '新增规则' }))
  const users = screen.getByRole('group', { name: '可选路由用户' })
  await act(async () => {
    if (settle === 'resolve') first.resolve([alice])
    else first.reject(new Error('stale request'))
  })
  expect(within(users).queryByText('alice')).toBeNull()
  await act(async () => second.resolve([bob]))
  expect(within(users).getByText('bob')).toBeTruthy()
})

it('clears previously loaded routing users while the next server loads', async () => {
  const second = deferred<ServerAuthUser[]>()
  vi.mocked(listServerAuthUsers).mockResolvedValueOnce([alice]).mockReturnValueOnce(second.promise)
  mount()
  fireEvent.click(await screen.findByRole('button', { name: '新增规则' }))
  await screen.findByText('alice')
  fireEvent.click(screen.getByRole('button', { name: '切换服务器' }))
  await waitFor(() => expect(listServerAuthUsers).toHaveBeenCalledTimes(2))
  fireEvent.click(screen.getByRole('button', { name: '新增规则' }))
  expect(screen.queryByText('alice')).toBeNull()
  await act(async () => second.resolve([bob]))
  await screen.findByText('bob')
})

it('aborts an older route-user request on same-server reload and tracks the replacement until unmount', async () => {
  const first = deferred<ServerAuthUser[]>()
  const second = deferred<ServerAuthUser[]>()
  vi.mocked(listServerAuthUsers).mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
  const view = mount()
  await waitFor(() => expect(listServerAuthUsers).toHaveBeenCalledTimes(1))
  fireEvent.click(screen.getByRole('button', { name: '新增规则' }))
  fireEvent.click(screen.getByRole('button', { name: '保存规则并刷新' }))
  await waitFor(() => expect(listServerAuthUsers).toHaveBeenCalledTimes(2))
  expect(vi.mocked(listServerAuthUsers).mock.calls[0][1]?.aborted).toBe(true)
  await act(async () => first.resolve([alice]))
  expect(screen.queryByText('alice')).toBeNull()
  view.unmount()
  expect(vi.mocked(listServerAuthUsers).mock.calls[1][1]?.aborted).toBe(true)
  await act(async () => second.resolve([bob]))
})

it('updates the host detail metrics live when server_status SSE events arrive', async () => {
  let onMessage: ((msg: SSEMessage) => void) | undefined
  vi.mocked(useSSE).mockImplementation((_url, _enabled, cb) => {
    onMessage = cb
    return { connected: true }
  })
  vi.mocked(getServer).mockResolvedValue({
    server: {
      id: 1, name: 'Server 1', address: 'example.com', inbounds: [], config_mode: 'managed',
      online: true, load1: 0.1, cpu_percent: 12.5, mem_used: 100 * 1024 * 1024, mem_total: 1000 * 1024 * 1024,
      host_traffic_available: true, host_traffic_download_rate: 1024, host_traffic_upload_rate: 512,
    } as unknown as Server,
    install_command: '', public_url: '',
  })
  vi.mocked(getServerHostTraffic).mockResolvedValue({
    available: true, range: '24h', step_seconds: 3600, timezone: 'UTC', updated_at: null,
    interfaces: ['eth0'], upload_rate: 512, download_rate: 1024, peak_upload_rate: 512, peak_download_rate: 1024,
    total_upload: 100, total_download: 200, cycle_start: '2026-12-01T00:00:00Z', next_reset: '2027-01-01T00:00:00Z',
    cycle_upload: 100, cycle_download: 200, cycle_used: 300, limit: 1000, reset_day: 1, calc_mode: 'both',
    adjust_upload: 0, adjust_download: 0, usage_percent: 30, exceeded: false, points: [],
  })
  vi.mocked(getServerTraffic).mockResolvedValue({
    available: true, range: '24h', step_seconds: 3600, timezone: 'UTC', traffic_reset_day: 1, updated_at: null,
    upload: 50, download: 100, upload_rate: 256, download_rate: 512, tcp_connections: 0, udp_connections: 0,
    points: [], ports: [],
  })
  mount('/admin/servers/1/host')
  expect(await screen.findByText('↓ 1.00 KB/s')).toBeTruthy()
  expect(screen.getByText('负载 0.10')).toBeTruthy()
  expect(useSSE).toHaveBeenCalledWith('/api/admin/servers/1/traffic/live', true, expect.any(Function))

  act(() => {
    onMessage?.({
      kind: 'server_status',
      ts: Date.now(),
      data: {
        server_id: 1,
        online: true,
        load1: 0.45,
        mem_used: 300 * 1024 * 1024,
        mem_total: 1000 * 1024 * 1024,
        host_traffic_available: true,
        host_traffic_download_rate: 16 * 1024,
        host_traffic_upload_rate: 8 * 1024,
      },
    })
  })
  expect(screen.getByText('负载 0.45')).toBeTruthy()
  expect(screen.getByText('30.0%')).toBeTruthy()
  await waitFor(() => {
    expect(screen.getByText('↓ 16.00 KB/s')).toBeTruthy()
    expect(screen.getByText('↑ 8.00 KB/s')).toBeTruthy()
  })
})

it('shows the apply-config button only when config_dirty is true and applies once on click', async () => {
  vi.mocked(applyServerConfig).mockResolvedValue({ ok: true, apply_state: 'applied', config_dirty: false })
  vi.mocked(getServer)
    .mockResolvedValueOnce({
      server: { id: 1, name: 'Server 1', address: 'example.com', inbounds: [], config_mode: 'managed', config_dirty: false } as unknown as Server,
      install_command: '', public_url: '',
    })
  const first = mount()
  await screen.findByRole('button', { name: '新增规则' })
  expect(screen.queryByRole('button', { name: '应用配置' })).toBeNull()
  first.unmount()

  vi.mocked(getServer)
    .mockResolvedValueOnce({
      server: { id: 1, name: 'Server 1', address: 'example.com', inbounds: [], config_mode: 'managed', config_dirty: true } as unknown as Server,
      install_command: '', public_url: '',
    })
    .mockResolvedValueOnce({
      server: { id: 1, name: 'Server 1', address: 'example.com', inbounds: [], config_mode: 'managed', config_dirty: false } as unknown as Server,
      install_command: '', public_url: '',
    })
  mount()
  const applyButton = await screen.findByRole('button', { name: '应用配置' })
  expect(applyButton.classList.contains('sd-apply-btn')).toBe(true)
  fireEvent.click(applyButton)
  await waitFor(() => expect(applyServerConfig).toHaveBeenCalledWith(1))
  await waitFor(() => expect(screen.queryByRole('button', { name: '应用配置' })).toBeNull())
})

it('opens an accessible detail popover for outbound connectivity errors and inconclusive notes', async () => {
  vi.mocked(listOutbounds).mockResolvedValue([
    { id: 10, server_id: 1, tag: 'hk-node', type: 'shadowsocks', settings: { server: 'hk.example.com', server_port: 8388 }, remark: '', sort: 0 },
    { id: 11, server_id: 1, tag: 'dns-only', type: 'socks', settings: { server: 'dns.example.com', server_port: 1080 }, remark: '', sort: 1 },
  ])
  vi.mocked(testOutbound)
    .mockResolvedValueOnce({ ok: false, latency_ms: 0, target: 'hk.example.com:8388', error: 'dial tcp 1.2.3.4:8388: connection refused' })
    .mockResolvedValueOnce({ ok: false, latency_ms: 0, target: 'dns.example.com:1080', inconclusive: true, note: 'UDP only: resolved DNS without handshake' })

  mount('/admin/servers/1/outbounds')
  fireEvent.click(await screen.findByRole('button', { name: '测试 hk-node 连通性' }))
  const failedTrigger = await screen.findByRole('button', { name: '不通，查看详情' })
  fireEvent.click(failedTrigger)
  expect(await screen.findByText('dial tcp 1.2.3.4:8388: connection refused')).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: '测试 dns-only 连通性' }))
  const noteTrigger = await screen.findByRole('button', { name: '仅解析，查看详情' })
  fireEvent.click(noteTrigger)
  expect(await screen.findByText('UDP only: resolved DNS without handshake')).toBeTruthy()
})

it('shows uninstall agent and sing-box failures inline in the confirm dialog without duplicate toasts', async () => {
  const errorToast = vi.spyOn(message, 'error')
  vi.mocked(uninstallAgent).mockRejectedValueOnce(new Error('Agent 卸载失败'))
  vi.mocked(uninstallSingbox).mockRejectedValueOnce(new Error('sing-box 卸载失败'))
  mount('/admin/servers/1/inbounds')
  await screen.findByRole('button', { name: '触发卸载 Agent' })

  fireEvent.click(screen.getByRole('button', { name: '触发卸载 Agent' }))
  const agentDialog = screen.getByRole('alertdialog', { name: '卸载被控端 Agent？' })
  fireEvent.click(within(agentDialog).getByRole('button', { name: '确认卸载 Agent' }))
  expect((await within(agentDialog).findByRole('alert')).textContent).toContain('Agent 卸载失败')
  expect(errorToast).not.toHaveBeenCalled()
  fireEvent.click(within(agentDialog).getByRole('button', { name: '取消' }))

  fireEvent.click(screen.getByRole('button', { name: '触发卸载 sing-box' }))
  const sbDialog = screen.getByRole('alertdialog', { name: '卸载 sing-box？' })
  fireEvent.click(within(sbDialog).getByRole('button', { name: '确认卸载 sing-box' }))
  expect((await within(sbDialog).findByRole('alert')).textContent).toContain('sing-box 卸载失败')
  expect(errorToast).not.toHaveBeenCalled()
})

it('limits route rule drag initiation to the drag handle and uses user-facing rule aria-labels', async () => {
  vi.mocked(reorderRules).mockResolvedValue({ apply_state: 'staged', config_dirty: true })
  vi.mocked(listRules).mockResolvedValue([
    { id: 901, server_id: 1, outbound: 'direct', match: { domain: ['example.com'] }, enabled: true, sort: 0, remark: '' },
    { id: 902, server_id: 1, outbound: 'proxy-hk', match: { domain: ['google.com'] }, enabled: true, sort: 10, remark: '谷歌代理' },
  ])
  mount('/admin/servers/1/rules')
  const firstHandle = await screen.findByRole('button', { name: '调整第 1 条规则顺序' })
  const secondHandle = screen.getByRole('button', { name: '调整第 2 条规则顺序' })
  const firstRow = firstHandle.closest('tr')!
  const secondRow = secondHandle.closest('tr')!

  expect(firstRow.getAttribute('draggable')).toBeNull()
  expect(firstHandle.getAttribute('draggable')).toBe('true')
  expect(screen.getByRole('switch', { name: '启用 第 1 条规则' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '编辑 第 1 条规则' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '删除 第 1 条规则' })).toBeTruthy()
  expect(screen.getByRole('switch', { name: '启用 谷歌代理' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '编辑 谷歌代理' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '删除 谷歌代理' })).toBeTruthy()
  expect(screen.queryByLabelText(/901|902/)).toBeNull()

  const dataTransfer = { effectAllowed: '', setData: vi.fn(), setDragImage: vi.fn() }
  fireEvent.dragStart(firstHandle, { dataTransfer })
  fireEvent.dragOver(secondRow, { dataTransfer })
  fireEvent.drop(secondRow, { dataTransfer })
  fireEvent.dragEnd(firstHandle, { dataTransfer })

  await waitFor(() => expect(reorderRules).toHaveBeenCalledWith(1, [902, 901]))
})

it('reorders inbounds and outbounds via drag handle and keyboard', async () => {
  vi.mocked(reorderInbounds).mockResolvedValue({ ok: true })
  vi.mocked(reorderOutbounds).mockResolvedValue({ ok: true })
  vi.mocked(getServer).mockResolvedValue({
    server: {
      id: 1,
      name: 'Server 1',
      address: 'example.com',
      config_mode: 'managed',
      inbounds: [
        { id: 101, server_id: 1, tag: 'hawaii', type: 'snell', listen_port: 51802, enabled: true, settings: { single_user: true }, remark: '', sort: 0, created_at: '', updated_at: '' },
        { id: 102, server_id: 1, tag: 'anytls', type: 'anytls', listen_port: 5443, enabled: true, settings: { multi_user: true }, remark: '', sort: 10, created_at: '', updated_at: '' },
      ],
    } as unknown as Server,
    install_command: 'curl install',
    public_url: '',
  })
  vi.mocked(listOutbounds).mockResolvedValue([
    { id: 201, server_id: 1, tag: 'Verizon', type: 'snell', settings: { server: '1.1.1.1', server_port: 443 }, remark: '', sort: 0 },
    { id: 202, server_id: 1, tag: 'sv', type: 'anytls', settings: { server: '1.1.1.2', server_port: 443 }, remark: '', sort: 10 },
  ])

  const { unmount } = mount('/admin/servers/1/inbounds')
  const firstInboundHandle = await screen.findByRole('button', { name: '调整入站 hawaii 顺序' })
  const secondInboundHandle = screen.getByRole('button', { name: '调整入站 anytls 顺序' })
  const firstInboundRow = firstInboundHandle.closest('tr')!
  const secondInboundRow = secondInboundHandle.closest('tr')!
  expect(firstInboundRow.getAttribute('draggable')).toBeNull()
  expect(firstInboundHandle.getAttribute('draggable')).toBe('true')

  const dataTransfer = { effectAllowed: '', setData: vi.fn(), setDragImage: vi.fn() }
  fireEvent.dragStart(firstInboundHandle, { dataTransfer })
  fireEvent.dragOver(secondInboundRow, { dataTransfer })
  fireEvent.drop(secondInboundRow, { dataTransfer })
  fireEvent.dragEnd(firstInboundHandle, { dataTransfer })
  await waitFor(() => expect(reorderInbounds).toHaveBeenCalledWith(1, [102, 101]))

  unmount()
  mount('/admin/servers/1/outbounds')
  const firstOutboundHandle = await screen.findByRole('button', { name: '调整出站 Verizon 顺序' })
  fireEvent.keyDown(firstOutboundHandle, { key: 'ArrowDown' })
  await waitFor(() => expect(reorderOutbounds).toHaveBeenCalledWith(1, [202, 201]))
})

it('asks for confirmation before restarting sing-box', async () => {
  vi.mocked(serviceAction).mockResolvedValue({ ok: true, output: '' })
  mount('/admin/servers/1/inbounds')
  await screen.findByRole('button', { name: '触发重启 sing-box' })

  fireEvent.click(screen.getByRole('button', { name: '触发重启 sing-box' }))
  const dialog = screen.getByRole('alertdialog', { name: '重启 sing-box？' })
  fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
  expect(serviceAction).not.toHaveBeenCalled()

  fireEvent.click(screen.getByRole('button', { name: '触发重启 sing-box' }))
  const confirmed = screen.getByRole('alertdialog', { name: '重启 sing-box？' })
  fireEvent.click(within(confirmed).getByRole('button', { name: '确认重启' }))
  await waitFor(() => expect(serviceAction).toHaveBeenCalledWith(1, 'restart'))
})

it('retries route auth user load failures lightly without reloading the whole server', async () => {
  vi.mocked(listServerAuthUsers)
    .mockRejectedValueOnce(new Error('用户接口不可用'))
    .mockRejectedValueOnce(new Error('仍不可用'))
    .mockResolvedValueOnce([alice])
  mount('/admin/servers/1/rules')
  expect(await screen.findByText('可选路由用户加载失败：用户接口不可用')).toBeTruthy()
  expect(getServer).toHaveBeenCalledTimes(1)
  expect(listOutbounds).toHaveBeenCalledTimes(1)
  expect(listRules).toHaveBeenCalledTimes(1)

  // Retry from the rules section banner only re-fetches listServerAuthUsers.
  fireEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('可选路由用户加载失败：仍不可用')).toBeTruthy()
  expect(listServerAuthUsers).toHaveBeenCalledTimes(2)
  expect(getServer).toHaveBeenCalledTimes(1)
  expect(listOutbounds).toHaveBeenCalledTimes(1)
  expect(listRules).toHaveBeenCalledTimes(1)

  // Retry from RuleForm's onRetryUsers also only re-fetches listServerAuthUsers.
  fireEvent.click(screen.getByRole('button', { name: '新增规则' }))
  const formGroup = screen.getByRole('group', { name: '可选路由用户' })
  fireEvent.click(within(formGroup).getByRole('button', { name: '重试路由用户' }))
  await waitFor(() => expect(screen.queryByText(/可选路由用户加载失败/)).toBeNull())
  expect(within(formGroup).getByText('alice')).toBeTruthy()
  expect(listServerAuthUsers).toHaveBeenCalledTimes(3)
  expect(getServer).toHaveBeenCalledTimes(1)
  expect(listOutbounds).toHaveBeenCalledTimes(1)
  expect(listRules).toHaveBeenCalledTimes(1)
})

it('renders and supports touch reordering for inbounds, outbounds, and rules on mobile', async () => {
  const originalWidth = window.innerWidth
  const originalElementFromPoint = document.elementFromPoint
  Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: 390 })
  try {
    vi.mocked(reorderInbounds).mockResolvedValue({ ok: true })
    vi.mocked(reorderOutbounds).mockResolvedValue({ ok: true })
    vi.mocked(reorderRules).mockResolvedValue({ apply_state: 'staged', config_dirty: true })
    vi.mocked(getServer).mockResolvedValue({
      server: {
        id: 1,
        name: 'Server 1',
        address: 'example.com',
        config_mode: 'managed',
        inbounds: [
          { id: 101, server_id: 1, tag: 'Snell', type: 'snell', listen_port: 53916, enabled: true, settings: { single_user: true }, remark: '', sort: 0, created_at: '', updated_at: '' },
          { id: 102, server_id: 1, tag: 'Anytls', type: 'anytls', listen_port: 6443, enabled: true, settings: { multi_user: true }, remark: '', sort: 10, created_at: '', updated_at: '' },
        ],
      } as unknown as Server,
      install_command: '',
      public_url: '',
    })
    vi.mocked(listOutbounds).mockResolvedValue([
      { id: 201, server_id: 1, tag: 'hk-1', type: 'snell', settings: { server: '1.1.1.1', server_port: 443 }, remark: '', sort: 0 },
      { id: 202, server_id: 1, tag: 'jp-1', type: 'anytls', settings: { server: '1.1.1.2', server_port: 443 }, remark: '', sort: 10 },
    ])
    vi.mocked(listRules).mockResolvedValue([
      { id: 301, server_id: 1, outbound: 'direct', match: { domain: ['a.example'] }, enabled: true, sort: 0, remark: '' },
      { id: 302, server_id: 1, outbound: 'hk-1', match: { domain: ['b.example'] }, enabled: true, sort: 10, remark: '' },
    ])

    const dispatchTouchPointer = (target: HTMLElement, type: string, clientY: number) => {
      const event = new Event(type, { bubbles: true, cancelable: true })
      Object.assign(event, { pointerId: 1, pointerType: 'touch', clientX: 20, clientY })
      fireEvent(target, event)
    }

    const dragTouch = (handle: HTMLElement, targetRow: Element) => {
      document.elementFromPoint = vi.fn(() => targetRow)
      dispatchTouchPointer(handle, 'pointerdown', 100)
      dispatchTouchPointer(handle, 'pointermove', 180)
      dispatchTouchPointer(handle, 'pointerup', 180)
    }

    const firstView = mount('/admin/servers/1/inbounds')
    const inboundHandle1 = await screen.findByRole('button', { name: '调整入站 Snell 顺序' })
    const inboundHandle2 = screen.getByRole('button', { name: '调整入站 Anytls 顺序' })
    expect(inboundHandle1.closest('table')).toBeNull()
    dragTouch(inboundHandle1, inboundHandle2.closest('[data-row-key]')!)
    await waitFor(() => expect(reorderInbounds).toHaveBeenCalledWith(1, [102, 101]))
    firstView.unmount()

    const secondView = mount('/admin/servers/1/outbounds')
    const outboundHandle1 = await screen.findByRole('button', { name: '调整出站 hk-1 顺序' })
    const outboundHandle2 = screen.getByRole('button', { name: '调整出站 jp-1 顺序' })
    expect(outboundHandle1.closest('table')).toBeNull()
    dragTouch(outboundHandle1, outboundHandle2.closest('[data-row-key]')!)
    await waitFor(() => expect(reorderOutbounds).toHaveBeenCalledWith(1, [202, 201]))
    secondView.unmount()

    mount('/admin/servers/1/rules')
    const ruleHandle1 = await screen.findByRole('button', { name: '调整第 1 条规则顺序' })
    const ruleHandle2 = screen.getByRole('button', { name: '调整第 2 条规则顺序' })
    expect(ruleHandle1.closest('table')).toBeNull()
    dragTouch(ruleHandle1, ruleHandle2.closest('[data-row-key]')!)
    await waitFor(() => expect(reorderRules).toHaveBeenCalledWith(1, [302, 301]))
  } finally {
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: originalWidth })
    document.elementFromPoint = originalElementFromPoint
  }
})
