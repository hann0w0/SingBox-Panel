import { ChevronDown, Download, FileJson, FileSearch } from 'lucide-react'
import { Button } from '../../../components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../../../components/ui/dropdown-menu'
import type { Server } from '../../../lib/types'

/** Compact server actions; identity lives in the breadcrumb and tabs. */
export function ServerOverviewCard({
  server, busy,
  onInstallSingbox, onUninstallSingbox, onInstallAgent, onUninstallAgent,
  onImport, onEditConfig, onRestart, onExport,
}: {
  server: Server
  busy: string
  onInstallSingbox: () => void
  onUninstallSingbox: () => void
  onInstallAgent: () => void
  onUninstallAgent: () => void
  onImport: () => void
  onEditConfig: () => void
  onRestart: () => void
  onExport: () => void
}) {
  return (
    <header className="sd-overview">
      <div className="sd-overview-actions">
        <Button variant="outline" className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={onExport}>
          <Download className="size-3.5" />
          导出节点
        </Button>
        <Button variant="outline" className="hidden h-[34px] gap-1.5 px-3 text-[13px] md:inline-flex" onClick={onEditConfig}>
          <FileJson className="size-3.5" />
          配置文件
        </Button>
        <Button
          variant="outline"
          className="hidden h-[34px] gap-1.5 px-3 text-[13px] md:inline-flex"
          loading={busy === 'import'}
          disabled={!!busy && busy !== 'import'}
          onClick={onImport}
        >
          {busy !== 'import' && <FileSearch className="size-3.5" />}
          识别配置
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="outline" className="h-[34px] gap-1.5 px-3 text-[13px]" loading={!!busy && busy !== 'import'}>
              维护
              <ChevronDown className="size-3" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem className="md:hidden" onSelect={onEditConfig}>
              <FileJson className="size-3.5" />
              配置文件
            </DropdownMenuItem>
            <DropdownMenuItem
              className="md:hidden"
              disabled={!!busy && busy !== 'import'}
              onSelect={onImport}
            >
              <FileSearch className="size-3.5" />
              识别配置
            </DropdownMenuItem>
            <DropdownMenuSeparator className="md:hidden" />
            <DropdownMenuItem disabled={!server.online || !!busy} onSelect={onRestart}>
              重启 sing-box
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem disabled={!!busy} onSelect={onInstallSingbox}>
              安装 / 升级 sing-box
            </DropdownMenuItem>
            <DropdownMenuItem disabled={!!busy} onSelect={onInstallAgent}>
              安装 / 升级 Agent
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              variant="destructive"
              disabled={!server.online || !server.singbox_installed || !!busy}
              onSelect={onUninstallSingbox}
            >
              卸载 sing-box
            </DropdownMenuItem>
            <DropdownMenuItem
              variant="destructive"
              disabled={!server.online || !!busy}
              onSelect={onUninstallAgent}
            >
              卸载 Agent
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  )
}
