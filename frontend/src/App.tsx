import { useCallback, useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import HostPanel from './HostPanel'
import PreviewPanel from './PreviewPanel'
import ViewerPanel from './ViewerPanel'
import { s } from './ui'

type Tab = 'preview' | 'host' | 'viewer'

const tabs: { id: Tab; label: string }[] = [
  { id: 'preview', label: '本机预览' },
  { id: 'host', label: '被控端' },
  { id: 'viewer', label: '控制端' },
]

export default function App() {
  const [tab, setTab] = useState<Tab>('preview')
  const [status, setStatus] = useState<Status | null>(null)
  const [error, setError] = useState('')

  const refresh = useCallback(async () => {
    try {
      setStatus(await Service.Status())
      setError('')
    } catch (e) {
      setError(String(e))
    }
  }, [])

  // Session state changes on the network, so poll instead of relying on IPC.
  useEffect(() => {
    void refresh()
    const timer = window.setInterval(() => void refresh(), 1000)
    return () => window.clearInterval(timer)
  }, [refresh])

  return (
    <div style={s.page}>
      <div style={s.wrap}>
        <div style={s.header}>
          <div>
            <h1 style={s.title}>RemoteDesk</h1>
            <p style={s.subtitle}>局域网远程桌面 · Windows 优先</p>
          </div>
          <span style={{ ...s.badge, background: 'rgba(74,124,255,0.16)', color: '#8ea8ff' }}>
            {status?.platform ?? '—'}
          </span>
        </div>

        <div style={s.tabs}>
          {tabs.map((t) => (
            <div
              key={t.id}
              style={tab === t.id ? s.tabActive : s.tab}
              onClick={() => setTab(t.id)}
              role="button"
              tabIndex={0}
            >
              {t.label}
            </div>
          ))}
        </div>

        {tab === 'preview' && <PreviewPanel status={status} />}
        {tab === 'host' && <HostPanel status={status} onChange={() => void refresh()} />}
        {tab === 'viewer' && <ViewerPanel status={status} onChange={() => void refresh()} />}

        {error && <div style={s.err}>{error}</div>}

        <div style={{ ...s.hint, marginTop: 18, fontSize: 11, opacity: 0.7 }}>
          v{status?.version ?? '—'} · 日志：{status?.logPath || '不可用'}（联调出问题时先看这里）
        </div>
      </div>
    </div>
  )
}
