import { useState } from 'react'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Button, InputNumber, Select } from './controls'
import { Table } from './table'
import { Upload } from './upload'
import { EditorModeToggle, type EditorMode } from '../EditorModeToggle'

afterEach(cleanup)

describe('shared kit behavior', () => {
  it('shows the selected option in uncontrolled Select mode', () => {
    render(<Select defaultValue="firefox" onChange={() => {}} options={[{ value: 'chrome', label: 'Chrome' }, { value: 'firefox', label: 'Firefox' }]} />)
    expect(screen.getByText('Firefox')).toBeTruthy()
  })

  it('does not add files rejected by beforeUpload', () => {
    const onChange = vi.fn()
    render(
      <Upload.Dragger beforeUpload={() => false} onChange={onChange}>
        <span>upload</span>
      </Upload.Dragger>,
    )
    const input = document.querySelector('input[type="file"]') as HTMLInputElement
    fireEvent.change(input, { target: { files: [new File(['x'], 'blocked.txt')] } })
    expect(onChange).toHaveBeenCalledWith({ fileList: [] })
  })

  it('keeps the link button accessible and themed', () => {
    render(<Button href="/admin/servers" aria-label="servers" type="primary">Servers</Button>)
    const link = screen.getByRole('link', { name: 'servers' })
    expect(link.className).toContain('ui-btn-primary')
  })

  it('blurs a focused number input on wheel to avoid accidental edits', () => {
    render(<InputNumber aria-label="port" value={443} />)
    const input = screen.getByRole('spinbutton', { name: 'port' }) as HTMLInputElement
    input.focus()
    fireEvent.wheel(input)
    expect(document.activeElement).not.toBe(input)
  })

  it('uses Chinese 表单 label with roving tabIndex and arrow-key navigation in EditorModeToggle', () => {
    function Harness() {
      const [mode, setMode] = useState<EditorMode>('form')
      return <EditorModeToggle ariaLabel="编辑模式" value={mode} onChange={setMode} />
    }
    render(<Harness />)
    const formRadio = screen.getByRole('radio', { name: '表单' })
    const jsonRadio = screen.getByRole('radio', { name: 'JSON' })

    expect(formRadio.getAttribute('aria-checked')).toBe('true')
    expect(formRadio.tabIndex).toBe(0)
    expect(jsonRadio.getAttribute('aria-checked')).toBe('false')
    expect(jsonRadio.tabIndex).toBe(-1)

    formRadio.focus()
    fireEvent.keyDown(formRadio, { key: 'ArrowRight' })
    expect(jsonRadio.getAttribute('aria-checked')).toBe('true')
    expect(jsonRadio.tabIndex).toBe(0)
    expect(formRadio.tabIndex).toBe(-1)
    expect(document.activeElement).toBe(jsonRadio)

    fireEvent.keyDown(jsonRadio, { key: 'ArrowLeft' })
    expect(formRadio.getAttribute('aria-checked')).toBe('true')
    expect(formRadio.tabIndex).toBe(0)
    expect(jsonRadio.tabIndex).toBe(-1)
    expect(document.activeElement).toBe(formRadio)
  })

  it('exposes aria-sort states on sortable Table headers', () => {
    render(
      <Table
        rowKey="id"
        dataSource={[
          { id: 1, name: 'B' },
          { id: 2, name: 'A' },
        ]}
        columns={[
          { title: '名称', dataIndex: 'name', sorter: (a, b) => a.name.localeCompare(b.name) },
          { title: 'ID', dataIndex: 'id' },
        ]}
      />,
    )
    const sortButton = screen.getByRole('button', { name: '排序 名称' })
    const sortableTh = sortButton.closest('th')!
    const staticTh = screen.getByRole('columnheader', { name: 'ID' })

    expect(sortableTh.getAttribute('aria-sort')).toBe('none')
    expect(staticTh.getAttribute('aria-sort')).toBeNull()

    fireEvent.click(sortButton)
    expect(sortableTh.getAttribute('aria-sort')).toBe('ascending')

    fireEvent.click(sortButton)
    expect(sortableTh.getAttribute('aria-sort')).toBe('descending')

    fireEvent.click(sortButton)
    expect(sortableTh.getAttribute('aria-sort')).toBe('none')
  })
})
