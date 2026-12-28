import { useState } from 'react'
import { Copy } from 'lucide-react'
import { Button } from '../../components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '../../components/ui/dialog'
import { message } from '../../components/ui/toast'
import { copyToClipboard } from '../../lib/util'
import '../../styles/settings-user.css'

const CLIENTS = [
  { kind: 'surge', label: 'Surge', logo: 'surge.png', target: 'surge' },
  { kind: 'clashmeta', label: 'ClashMeta', logo: 'clashmeta.png', target: 'clash' },
  { kind: 'shadowrocket', label: 'Shadowrocket', logo: 'shadowrocket.png', target: 'shadowrocket' },
]

export function SubscriptionLinks({ url, pending = false }: { url: string; pending?: boolean }) {
  const [fallback, setFallback] = useState<{ label: string; link: string } | null>(null)

  const copy = async (client: typeof CLIENTS[number]) => {
    const link = `${url}?target=${client.target}`
    try {
      await copyToClipboard(link)
      message.success(`已复制 ${client.label} 订阅链接${pending ? '，请保存节点更改后再更新订阅' : ''}`)
    } catch {
      setFallback({ label: client.label, link })
    }
  }

  return (
    <>
      <div className="sub-clients">
        {CLIENTS.map((client) => (
          <button
            key={client.kind}
            type="button"
            className="sub-client"
            disabled={!url}
            onClick={() => void copy(client)}
            aria-label={`复制 ${client.label} 订阅链接`}
          >
            <span className="sub-client-logo" aria-hidden="true">
              <img src={`/logos/${client.logo}?v=20260906-2`} alt="" width={28} height={28} draggable={false} />
            </span>
            <span className="sub-client-name">{client.label}</span>
            <span className="sub-client-copy"><Copy /> 复制</span>
          </button>
        ))}
      </div>

      <Dialog open={!!fallback} onOpenChange={(open) => { if (!open) setFallback(null) }}>
        <DialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[600px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {fallback ? `${fallback.label} 订阅链接` : ''}
            </DialogTitle>
          </DialogHeader>
          <pre className="m-0 rounded-md border border-[var(--console-border)] bg-[var(--console-surface)] p-3 font-mono text-xs whitespace-pre-wrap break-all">
            {fallback?.link}
          </pre>
          <DialogFooter>
            <Button className="h-[34px] px-3.5 text-[13px]" onClick={() => setFallback(null)}>关闭</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
