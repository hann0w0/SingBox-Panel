import { useEffect, useRef, useState, type ReactNode } from 'react'
import { JsonCodeEditor } from '../../../components/JsonCodeEditor'
import { Button, Form, Modal, Popconfirm, Segmented, Select, Table, type FormInstance } from '../../../components/kit'
import { getSingboxReleases, type ImportSummary, type SingboxReleases } from '../../../lib/api'
import '../../../styles/forms.css'
import { MODAL_LG, MODAL_SM } from '../../../components/kit/modal'

function PreviewGroup({ title, count, children }: { title: string; count: ReactNode; children: ReactNode }) {
  return (
    <section className="fm-group">
      <h3 className="fm-group-title">{title}<small>{count}</small></h3>
      {children}
    </section>
  )
}

export function ImportPreviewModal({
  open, loading, summary, onCancel, onConfirm,
}: {
  open: boolean
  loading: boolean
  summary: ImportSummary | null
  onCancel: () => void
  onConfirm: () => void
}) {
  return (
    <Modal
      className="fm-modal"
      title="导入服务器配置"
      open={open}
      onCancel={onCancel}
      onOk={onConfirm}
      okText="确认导入"
      confirmLoading={loading}
      width={MODAL_LG}
    >
      {summary && (
        <div className="fm-preview">
          <PreviewGroup title="入站" count={summary.inbounds?.length || 0}>
            <Table
              size="small"
              rowKey="tag"
              dataSource={summary.inbounds || []}
              columns={[
                { title: '标签', dataIndex: 'tag' },
                { title: '协议', dataIndex: 'type', render: (value) => <span className="ui-tag">{value}</span> },
                { title: '端口', dataIndex: 'listen_port', render: (value) => <span className="mono">{value}</span> },
                {
                  title: '模式',
                  render: (_, row: { single_user: boolean; users: number }) => row.single_user
                    ? <span className="muted">单用户</span>
                    : <span>多用户 <span className="mono">{row.users}</span></span>,
                },
              ]}
            />
          </PreviewGroup>
          <PreviewGroup title="出站" count={summary.outbounds?.length || 0}>
            <Table
              size="small"
              rowKey="tag"
              dataSource={summary.outbounds || []}
              columns={[
                { title: '标签', dataIndex: 'tag' },
                { title: '类型', dataIndex: 'type', render: (value) => <span className="ui-tag">{value}</span> },
                { title: '目标地址', dataIndex: 'info', render: (value) => <span className="mono">{value}</span> },
              ]}
            />
          </PreviewGroup>
          <PreviewGroup title="分流规则" count={summary.rules?.length || 0}>
            <Table
              size="small"
              rowKey={(_, index) => String(index)}
              dataSource={summary.rules || []}
              columns={[
                { title: '匹配入站', render: (_, row: { inbound: string[] | null }) => row.inbound?.length ? row.inbound.join(', ') : <span className="faint">不限</span> },
                { title: '其它匹配', dataIndex: 'info', render: (value) => value || <span className="faint">—</span> },
                { title: '出站', dataIndex: 'outbound', render: (value) => <span className="mono">{value}</span> },
              ]}
            />
          </PreviewGroup>
          <div className="fm-preview-final">默认出站<span className="ui-tag mono">{summary.final}</span></div>
          {!!summary.skipped?.length && (
            <div className="fm-preview-skipped">
              以下内容不会转为表单，仅保存在原始配置中：
              <ul>{summary.skipped.map((item) => <li key={item}>{item}</li>)}</ul>
            </div>
          )}
        </div>
      )}
    </Modal>
  )
}

export function ConfigEditorModal({
  open, loading, saving, preview = false, hasOverlay = false, resetting = false, text, onText, onCancel, onSave, onResetOverlay,
}: {
  open: boolean
  loading: boolean
  saving: boolean
  preview?: boolean
  hasOverlay?: boolean
  resetting?: boolean
  text: string
  onText: (value: string) => void
  onCancel: () => void
  onSave: () => void
  onResetOverlay?: () => void
}) {
  const initialTextRef = useRef(text)
  const readyRef = useRef(false)
  useEffect(() => {
    if (!open) {
      readyRef.current = false
      return
    }
    if (!loading && !readyRef.current) {
      readyRef.current = true
      initialTextRef.current = text
    }
  }, [open, loading, text])
  const isDirty = !preview && !loading && text !== initialTextRef.current
  const busy = saving || resetting

  const resetBtn = hasOverlay && onResetOverlay ? (
    <Popconfirm
      title="重置为面板生成配置？"
      description="将清除导入或手动编辑保留的额外字段，按当前面板表单重新生成配置。"
      okText="确认重置"
      cancelText="取消"
      onConfirm={onResetOverlay}
    >
      <Button disabled={loading || busy} loading={resetting}>重置为面板生成</Button>
    </Popconfirm>
  ) : null

  const footer = resetBtn ? (
    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', width: '100%' }}>
      <div>{resetBtn}</div>
      <div style={{ display: 'flex', gap: 8 }}>
        {preview ? (
          <Button onClick={onCancel} disabled={busy}>关闭</Button>
        ) : (
          <>
            <Button onClick={onCancel} disabled={busy}>取消</Button>
            <Button type="primary" onClick={onSave} disabled={loading || busy} loading={saving}>校验并下发</Button>
          </>
        )}
      </div>
    </div>
  ) : (preview ? <Button onClick={onCancel}>关闭</Button> : undefined)

  return (
    <Modal className="fm-modal" title={preview ? '配置预览（未下发）' : '编辑配置'} open={open} onCancel={onCancel} onOk={onSave} maskClosable={!busy && !isDirty} okText="校验并下发" okButtonProps={{ disabled: loading }} confirmLoading={saving} width={MODAL_LG} footer={footer}>
      {loading ? (
        <div className="fm-loading">读取中…</div>
      ) : (
        <JsonCodeEditor
          ariaLabel="config.json"
          value={text}
          readOnly={preview}
          disabled={busy}
          onChange={onText}
        />
      )}
    </Modal>
  )
}

export function InstallSingboxModal({
  open, form, onCancel, onConfirm, title = '安装 / 升级 sing-box', okText = '开始安装',
}: {
  open: boolean
  form: FormInstance
  onCancel: () => void
  onConfirm: () => void
  title?: string
  okText?: string
}) {
  const channel = Form.useWatch('channel', form) ?? 'stable'
  const [releases, setReleases] = useState<SingboxReleases | null>(null)
  const [loadingReleases, setLoadingReleases] = useState(false)

  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    setLoadingReleases(true)
    getSingboxReleases(controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setReleases(data)
      })
      .catch(() => {})
      .finally(() => {
        if (!controller.signal.aborted) setLoadingReleases(false)
      })
    return () => controller.abort()
  }, [open])

  const trackLatest = channel === 'beta' ? releases?.beta : releases?.stable
  const trackVersions = channel === 'beta' ? (releases?.beta_versions ?? []) : (releases?.stable_versions ?? [])
  const versionOptions = [
    { value: '', label: trackLatest ? `最新 (${trackLatest})` : '最新' },
    ...trackVersions.map((v) => ({ value: v, label: v })),
  ]

  return (
    <Modal className="fm-modal" title={title} open={open} onOk={onConfirm} onCancel={onCancel} okText={okText} width={MODAL_SM}>
      <Form form={form} layout="vertical" className="fm-form" initialValues={{ channel: 'stable', version: '' }} onFinish={onConfirm}>
        <div className="fm-grid" style={{ paddingTop: 6 }}>
          <Form.Item name="channel" label="版本渠道" className="fm-full">
            <Segmented
              onChange={() => form.setFieldsValue({ version: '' })}
              options={[
                { value: 'stable', label: '正式版' },
                { value: 'beta', label: '测试版' },
              ]}
            />
          </Form.Item>
          <Form.Item name="version" label="版本" className="fm-full">
            <Select loading={loadingReleases} options={versionOptions} />
          </Form.Item>
        </div>
      </Form>
    </Modal>
  )
}
