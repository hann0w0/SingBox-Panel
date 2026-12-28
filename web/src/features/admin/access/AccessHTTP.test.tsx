import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createCustomNode, createCustomNodeSubscription, listCustomNodeSubscriptions, syncCustomNodeSubscription, updateCustomNode } from '../../../lib/api'
import type { CustomNode, CustomNodeSubscription } from '../../../lib/api'
import { copyToClipboard } from '../../../lib/util'
import { message } from '../../../components/ui/toast'
import { CustomNodesPanel } from './CustomNodesPanel'

vi.mock('../../../lib/util', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../../lib/util')>(),
  copyToClipboard: vi.fn(async () => {}),
}))

vi.mock('../../../lib/api', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../../lib/api')>(),
  createCustomNode: vi.fn(),
  createCustomNodeSubscription: vi.fn(),
  updateCustomNode: vi.fn(),
  listCustomNodeSubscriptions: vi.fn(),
  syncCustomNodeSubscription: vi.fn(),
}))

const node: CustomNode = {
  id: 1, name: 'Imported HTTP', group: '', link: '', protocol: 'http',
  address: 'proxy.example.com', port: 8443, sort_order: 0,
  all_users: false, user_ids: [2], excluded_user_ids: [], params: {},
}
const originalScrollIntoView = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollIntoView')

beforeEach(() => {
  vi.resetAllMocks()
  vi.stubGlobal('matchMedia', () => ({ matches: true, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, writable: true, value: vi.fn() })
  vi.mocked(listCustomNodeSubscriptions).mockResolvedValue([])
  vi.mocked(createCustomNode).mockResolvedValue(node)
  vi.mocked(updateCustomNode).mockResolvedValue(node)
  vi.mocked(copyToClipboard).mockResolvedValue(undefined)
})

describe('subscription sync feedback', () => {
  it('shows partial synchronization as a warning', async () => {
    const source: CustomNodeSubscription = {
      id: 1, name: 'Partial source', url: 'https://provider.example.com/sub', group: '',
      auto_update: true, update_interval_minutes: 60, base_sort_order: 0,
      name_rewrite_rules: [], node_count: 28, last_error: '有 1 个节点解析失败，保留 0 个仍在源中的旧节点',
      last_sync_status: 'partial', source_type: 'clash-yaml', created_at: '', updated_at: '',
    }
    vi.mocked(listCustomNodeSubscriptions).mockResolvedValue([source])
    render(<CustomNodesPanel nodes={[]} loading={false} onNodesChange={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: /^订阅源/ }))
    const label = await screen.findByText('部分成功')
    expect(label.className).toContain('is-warn')
    expect(screen.queryByText('同步失败')).toBeNull()
    expect(label.closest('[title]')?.getAttribute('title')).toBe(source.last_error)

    const trigger = screen.getByRole('button', { name: '部分成功，查看详情' })
    fireEvent.click(trigger)
    expect(await screen.findByText(source.last_error)).toBeTruthy()
  })

  it.each([
    { status: 'success', error: '', lastSync: '2026-11-04T00:00:00Z', label: '正常', tone: 'is-ok' },
    { status: 'failed', error: '订阅下载失败', lastSync: '2026-11-04T00:00:00Z', label: '同步失败', tone: 'is-error' },
    { status: '', error: '旧版本错误', lastSync: '2026-11-04T00:00:00Z', label: '同步失败', tone: 'is-error' },
    { status: '', error: '', lastSync: '2026-11-04T00:00:00Z', label: '正常', tone: 'is-ok' },
    { status: '', error: '', lastSync: null, label: '待同步', tone: 'is-off' },
  ] as const)('shows $label for status=$status with legacy compatibility', async ({ status, error, lastSync, label, tone }) => {
    const source: CustomNodeSubscription = {
      id: 1, name: 'Source', url: 'https://provider.example.com/sub', group: '',
      auto_update: true, update_interval_minutes: 60, base_sort_order: 0,
      name_rewrite_rules: [], node_count: 28, last_error: error, last_sync_status: status,
      last_sync_at: lastSync, source_type: 'clash-yaml', created_at: '', updated_at: '',
    }
    vi.mocked(listCustomNodeSubscriptions).mockResolvedValue([source])
    render(<CustomNodesPanel nodes={[]} loading={false} onNodesChange={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: /^订阅源/ }))
    expect((await screen.findByText(label)).className).toContain(tone)
  })

  it.each([0, 1])('reports skipped=%s without showing a false success', async (skipped) => {
    const source: CustomNodeSubscription = {
      id: 1, name: 'Source', url: 'https://provider.example.com/sub', group: '',
      auto_update: true, update_interval_minutes: 60, base_sort_order: 0,
      name_rewrite_rules: [], node_count: 81, last_error: '', source_type: 'clash-yaml',
      created_at: '', updated_at: '',
    }
    vi.mocked(listCustomNodeSubscriptions).mockResolvedValue([source])
    const last_error = skipped ? '有 1 个节点解析失败，保留 1 个仍在源中的旧节点' : ''
    vi.mocked(syncCustomNodeSubscription).mockResolvedValue({
      subscription: { ...source, node_count: 29, last_error },
      sync: { created: 0, updated: 28, deleted: 52, total: 29, skipped, filtered: 0 },
    })
    const warning = vi.spyOn(message, 'warning')
    const success = vi.spyOn(message, 'success')
    render(<CustomNodesPanel nodes={[]} loading={false} onNodesChange={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: /^订阅源/ }))
    fireEvent.click(await screen.findByRole('button', { name: '同步 Source' }))
    await waitFor(() => expect(syncCustomNodeSubscription).toHaveBeenCalledWith(1))
    if (skipped) {
      await waitFor(() => expect(warning).toHaveBeenCalledWith(expect.stringContaining('部分同步完成：当前 29 个节点')))
      expect(warning).toHaveBeenCalledWith(expect.stringContaining(last_error))
      expect(success).not.toHaveBeenCalled()
    } else {
      await waitFor(() => expect(success).toHaveBeenCalledWith(expect.stringContaining('同步完成：当前 29 个节点')))
      expect(warning).not.toHaveBeenCalled()
    }
  })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  if (originalScrollIntoView) Object.defineProperty(Element.prototype, 'scrollIntoView', originalScrollIntoView)
  else Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
})

async function showNodes(nodes: CustomNode[] = []) {
  render(<CustomNodesPanel nodes={nodes} loading={false} onNodesChange={vi.fn()} />)
  await waitFor(() => expect(listCustomNodeSubscriptions).toHaveBeenCalledOnce())
}

async function select(label: string | RegExp, option: string) {
  await act(async () => { fireEvent.click(screen.getByLabelText(label)) })
  await act(async () => { fireEvent.click(screen.getByRole('option', { name: option })) })
}

async function create(protocol: string) {
  await showNodes()
  fireEvent.click(screen.getByRole('button', { name: '新增节点' }))
  await select(/^协议/, protocol)
  await act(async () => {
    fireEvent.change(screen.getByLabelText('地址'), { target: { value: 'proxy.example.com' } })
    fireEvent.change(screen.getByLabelText('端口'), { target: { value: '8443' } })
  })
}

async function saveCreate() {
  fireEvent.click(screen.getByRole('button', { name: '保存' }))
  await waitFor(() => expect(createCustomNode).toHaveBeenCalledOnce())
  return vi.mocked(createCustomNode).mock.calls[0][0]
}

describe('external HTTP and SOCKS proxy forms', () => {
  it('defaults HTTP to plaintext and permits a username with an empty password', async () => {
    await create('http')
    expect(screen.getByLabelText('TLS 模式').textContent).toContain('无')
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'literal-user' } })
    expect(await saveCreate()).toMatchObject({ protocol: 'http', params: { username: 'literal-user', tls: 'none' } })
  })

  it('submits HTTPS authentication, TLS, ALPN and fingerprint settings', async () => {
    await create('http')
    await select('TLS 模式', 'TLS')
    expect(screen.getByLabelText('TLS 模式').textContent).toContain('TLS')
    fireEvent.click(await screen.findByLabelText('跳过证书校验'))
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'user' } })
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'secret' } })
    fireEvent.change(screen.getByLabelText('SNI'), { target: { value: 'tls.example.com' } })
    fireEvent.change(screen.getByLabelText('ALPN'), { target: { value: 'http/1.1' } })
    await select('uTLS 指纹', 'firefox')
    expect(await saveCreate()).toMatchObject({
      protocol: 'http', params: { username: 'user', password: 'secret', tls: 'tls', sni: 'tls.example.com', alpn: 'http/1.1', fingerprint: 'firefox', insecure: true },
    })
  })

  it('offers SOCKS5 with authentication and keeps TLS fields out of its payload', async () => {
    await create('socks')
    expect(screen.queryByLabelText('TLS 模式')).toBeNull()
    fireEvent.change(screen.getByLabelText('用户名'), { target: { value: 'user' } })
    fireEvent.change(screen.getByLabelText('密码'), { target: { value: 'secret' } })
    expect((await saveCreate()).params).toEqual({ username: 'user', password: 'secret' })
  })

  it.each([false, true])('preserves imported HTTP TLS=%s and hidden request fields on save', async (secure) => {
    const params = {
      username: 'literal-user', ...(secure ? { tls: 'tls', sni: 'tls.example.com', alpn: 'h2,http/1.1', fingerprint: 'firefox', insecure: true } : {}),
      http_path: '/connect', http_headers: { 'X-Test': ['one', 'two'] },
    }
    await showNodes([{ ...node, params }])
    fireEvent.click(screen.getByRole('button', { name: '编辑 Imported HTTP' }))
    expect(screen.getByLabelText('TLS 模式').textContent).toContain(secure ? 'TLS' : '无')
    expect(screen.queryByLabelText('HTTP Path')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateCustomNode).toHaveBeenCalledOnce())
    expect(vi.mocked(updateCustomNode).mock.calls[0]).toEqual([1, expect.objectContaining({
      name: node.name, protocol: 'http', user_ids: [2], params: expect.objectContaining({ ...params, tls: secure ? 'tls' : 'none' }),
    })])
  })
})

describe('新增节点 dialog', () => {
  it('validates the active source and preserves draft parameters when switching modes', async () => {
    await create('socks')
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'URI 导入' }), { button: 0, ctrlKey: false })
    expect(screen.queryByLabelText('地址')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await screen.findByText('请粘贴节点 URI 链接')
    expect(createCustomNode).not.toHaveBeenCalled()
    fireEvent.change(screen.getByLabelText(/^URI 链接/), { target: { value: 'socks5://uri.example.com:1080#Imported' } })
    fireEvent.mouseDown(screen.getByRole('tab', { name: '手动配置' }), { button: 0, ctrlKey: false })
    expect((screen.getByLabelText('地址') as HTMLInputElement).value).toBe('proxy.example.com')
    expect(await saveCreate()).toMatchObject({ link: '', protocol: 'socks', address: 'proxy.example.com', port: 8443 })
  })

  it('imports a URI without requiring hidden manual parameters', async () => {
    await showNodes()
    fireEvent.click(screen.getByRole('button', { name: '新增节点' }))
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'URI 导入' }), { button: 0, ctrlKey: false })
    const link = 'socks5://uri.example.com:1080#Imported'
    fireEvent.change(screen.getByLabelText(/^URI 链接/), { target: { value: link } })
    expect(screen.queryByLabelText('显示名称')).toBeNull()
    expect(await saveCreate()).toMatchObject({ link, protocol: '', address: '', params: null })
  })

  it('keeps the group suggestions closed until the field is clicked', async () => {
    await showNodes([{ ...node, group: '自建' }])
    fireEvent.click(screen.getByRole('button', { name: '新增节点' }))
    const group = await screen.findByRole('combobox', { name: '分组' })
    expect(group.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('listbox', { name: '分组建议' })).toBeNull()
    fireEvent.pointerDown(group)
    expect(await screen.findByRole('listbox', { name: '分组建议' })).toBeTruthy()
  })
})

describe('subscription editor', () => {
  it('saves ordered processing rules and the automatic update setting', async () => {
    vi.mocked(createCustomNodeSubscription).mockResolvedValue({ subscription: {} as CustomNodeSubscription, sync: { created: 0, updated: 0, deleted: 0, total: 0, skipped: 0, filtered: 0 } })
    render(<CustomNodesPanel nodes={[]} loading={false} onNodesChange={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: /^订阅源/ }))
    fireEvent.click(screen.getByRole('button', { name: '新增订阅' }))
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '测试订阅' } })
    fireEvent.change(screen.getByLabelText(/^订阅链接/), { target: { value: 'https://provider.example.com/sub' } })
    fireEvent.click(screen.getByRole('button', { name: '添加正则' }))
    fireEvent.change(screen.getByLabelText('匹配'), { target: { value: '旧名称' } })
    fireEvent.change(screen.getByLabelText('替换为'), { target: { value: '新名称' } })
    await select('更新间隔', '禁用')
    fireEvent.click(screen.getByRole('button', { name: '保存并同步' }))
    await waitFor(() => expect(createCustomNodeSubscription).toHaveBeenCalledOnce())
    expect(vi.mocked(createCustomNodeSubscription).mock.calls[0][0]).toMatchObject({
      name: '测试订阅', auto_update: false,
      name_rewrite_rules: [{ action: 'rename', pattern: '旧名称', replacement: '新名称', match_mode: 'text' }],
    })
  })

  it('allows setting custom update interval quantity and unit when automatic update is enabled', async () => {
    vi.mocked(createCustomNodeSubscription).mockResolvedValue({
      subscription: {} as CustomNodeSubscription,
      sync: { created: 0, updated: 0, deleted: 0, total: 0, skipped: 0, filtered: 0 },
    })
    render(<CustomNodesPanel nodes={[]} loading={false} onNodesChange={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: /^订阅源/ }))
    fireEvent.click(screen.getByRole('button', { name: '新增订阅' }))
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '定时订阅' } })
    fireEvent.change(screen.getByLabelText(/^订阅链接/), { target: { value: 'https://provider.example.com/sub' } })
    expect(screen.getByLabelText('更新间隔').textContent).toContain('1 小时')
    await select('更新间隔', '1 天')
    fireEvent.click(screen.getByRole('button', { name: '保存并同步' }))
    await waitFor(() => expect(createCustomNodeSubscription).toHaveBeenCalledOnce())
    expect(vi.mocked(createCustomNodeSubscription).mock.calls[0][0]).toMatchObject({
      name: '定时订阅',
      auto_update: true,
      update_interval_minutes: 1440,
    })
  })
})

describe('新增节点 dialog', () => {
  it('offers no enable switch for a manual node', async () => {
    await showNodes()
    fireEvent.click(screen.getByRole('button', { name: '新增节点' }))
    await screen.findByLabelText('分组')
    expect(screen.queryByText('启用')).toBeNull()
    expect(screen.queryByRole('switch')).toBeNull()
  })
})

describe('external node detail credential masking', () => {
  it('masks URI and sensitive parameters by default, copies plaintext, and toggles visibility', async () => {
    const secretUri = 'vless://11111111-2222-4333-8444-555555555555@jp.example.com:443?pbk=pub-secret#Tokyo'
    const secretNode: CustomNode = {
      id: 42,
      name: 'Tokyo VLESS',
      group: 'JP',
      link: secretUri,
      protocol: 'vless',
      address: 'jp.example.com',
      port: 443,
      sort_order: 0,
      all_users: true,
      user_ids: [],
      excluded_user_ids: [],
      params: {},
      detail: {
        protocol: 'vless',
        address: 'jp.example.com',
        port: 443,
        uri: secretUri,
        params: {
          UUID: '11111111-2222-4333-8444-555555555555',
          密码: 'top-secret-password',
          PSK: 'snell-psk-secret',
          私钥: 'wg-private-key',
          SNI: 'cdn.example.com',
        },
      },
    }

    await showNodes([secretNode])
    fireEvent.click(screen.getByRole('button', { name: '查看 Tokyo VLESS' }))

    const dialog = await screen.findByRole('dialog', { name: 'Tokyo VLESS' })
    expect(within(dialog).getByText('vless://••••••••')).toBeTruthy()
    expect(within(dialog).queryByText(secretUri)).toBeNull()
    expect(within(dialog).queryByText('11111111-2222-4333-8444-555555555555')).toBeNull()
    expect(within(dialog).queryByText('top-secret-password')).toBeNull()
    expect(within(dialog).queryByText('snell-psk-secret')).toBeNull()
    expect(within(dialog).queryByText('wg-private-key')).toBeNull()
    expect(within(dialog).getByText('cdn.example.com')).toBeTruthy()

    // Copy buttons copy plaintext even while values are masked.
    const uriRow = within(dialog).getByText('URI').closest('div')!
    fireEvent.click(within(uriRow).getByRole('button', { name: '复制' }))
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith(secretUri))

    const passwordRow = within(dialog).getByText('密码').closest('div')!
    fireEvent.click(within(passwordRow).getByRole('button', { name: '复制' }))
    await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith('top-secret-password'))

    // Toggle reveal reveals URI and all sensitive parameters.
    fireEvent.click(within(dialog).getByRole('button', { name: '显示凭据' }))
    expect(within(dialog).getByText(secretUri)).toBeTruthy()
    expect(within(dialog).getByText('11111111-2222-4333-8444-555555555555')).toBeTruthy()
    expect(within(dialog).getByText('top-secret-password')).toBeTruthy()
    expect(within(dialog).getByText('snell-psk-secret')).toBeTruthy()
    expect(within(dialog).getByText('wg-private-key')).toBeTruthy()

    // Toggle back hides credentials again.
    fireEvent.click(within(dialog).getByRole('button', { name: '隐藏凭据' }))
    expect(within(dialog).queryByText('top-secret-password')).toBeNull()

    // Reopening resets reveal state to masked.
    fireEvent.click(within(dialog).getByRole('button', { name: '显示凭据' }))
    expect(within(dialog).getByText('top-secret-password')).toBeTruthy()
    fireEvent.click(within(dialog.querySelector('footer')!).getByRole('button', { name: '关闭' }))
    fireEvent.click(screen.getByRole('button', { name: '查看 Tokyo VLESS' }))
    const reopened = await screen.findByRole('dialog', { name: 'Tokyo VLESS' })
    expect(within(reopened).queryByText('top-secret-password')).toBeNull()
    expect(within(reopened).getByText('vless://••••••••')).toBeTruthy()
  })

  it('hides the credential toggle when the node detail has neither URI nor sensitive parameters', async () => {
    const plainNode: CustomNode = {
      id: 43,
      name: 'Plain SOCKS',
      group: 'HK',
      link: '',
      protocol: 'socks',
      address: 'hk.example.com',
      port: 1080,
      sort_order: 0,
      all_users: true,
      user_ids: [],
      excluded_user_ids: [],
      params: {},
      detail: {
        protocol: 'socks',
        address: 'hk.example.com',
        port: 1080,
        uri: '',
        params: {
          SNI: 'plain.example.com',
          传输: 'tcp',
        },
      },
    }
    const secretParamOnlyNode: CustomNode = {
      ...plainNode,
      id: 44,
      name: 'Password Only',
      detail: {
        protocol: 'socks',
        address: 'hk.example.com',
        port: 1080,
        uri: '',
        params: { 密码: 'only-param-secret' },
      },
    }
    const uriOnlyNode: CustomNode = {
      ...plainNode,
      id: 45,
      name: 'URI Only',
      detail: {
        protocol: 'socks',
        address: 'hk.example.com',
        port: 1080,
        uri: 'socks://hk.example.com:1080#URIOnly',
        params: { SNI: 'uri-only.example.com' },
      },
    }

    await showNodes([plainNode, secretParamOnlyNode, uriOnlyNode])

    fireEvent.click(screen.getByRole('button', { name: '查看 Plain SOCKS' }))
    const plainDialog = await screen.findByRole('dialog', { name: 'Plain SOCKS' })
    expect(within(plainDialog).getByText('plain.example.com')).toBeTruthy()
    expect(within(plainDialog).queryByRole('button', { name: /显示凭据|隐藏凭据/ })).toBeNull()
    fireEvent.click(within(plainDialog.querySelector('footer')!).getByRole('button', { name: '关闭' }))

    fireEvent.click(screen.getByRole('button', { name: '查看 Password Only' }))
    const secretParamDialog = await screen.findByRole('dialog', { name: 'Password Only' })
    expect(within(secretParamDialog).getByRole('button', { name: '显示凭据' })).toBeTruthy()
    fireEvent.click(within(secretParamDialog.querySelector('footer')!).getByRole('button', { name: '关闭' }))

    fireEvent.click(screen.getByRole('button', { name: '查看 URI Only' }))
    const uriDialog = await screen.findByRole('dialog', { name: 'URI Only' })
    expect(within(uriDialog).getByRole('button', { name: '显示凭据' })).toBeTruthy()
  })
})
