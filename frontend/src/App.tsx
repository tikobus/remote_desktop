import { useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { Status } from '../bindings/github.com/mogu/remotedesk/internal/app'

const s = {
  page: {
    minHeight: '100vh',
    margin: 0,
    padding: '2.618rem',
    fontFamily:
      '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif',
    color: '#f4f6fb',
    background: 'radial-gradient(1200px 600px at 20% -10%, #1a1f3a 0%, #06070f 60%)',
    boxSizing: 'border-box' as const,
  },
  card: {
    maxWidth: 720,
    margin: '0 auto',
    padding: '1.618rem',
    borderRadius: 12,
    background: 'rgba(255,255,255,0.05)',
    border: '1px solid rgba(255,255,255,0.12)',
  },
  title: { margin: 0, fontSize: 26 },
  subtitle: { color: '#9aa6c0', marginTop: 6, marginBottom: 24 },
  row: { display: 'flex', justifyContent: 'space-between', padding: '8px 0', borderBottom: '1px solid rgba(255,255,255,0.06)' },
  key: { color: '#9aa6c0' },
  val: { fontVariantNumeric: 'tabular-nums' as const },
  badge: { display: 'inline-block', padding: '2px 8px', borderRadius: 6, fontSize: 12 },
  btn: {
    marginTop: 20,
    padding: '10px 16px',
    borderRadius: 9,
    border: 'none',
    cursor: 'pointer',
    color: '#fff',
    fontWeight: 600,
    background: 'linear-gradient(135deg, #ff5a4d 0%, #ff2d72 100%)',
  },
  code: {
    marginTop: 16,
    fontSize: 34,
    letterSpacing: 8,
    fontWeight: 700,
    color: '#ffd166',
    fontVariantNumeric: 'tabular-nums' as const,
  },
  err: { marginTop: 12, color: '#ff6b6b' },
}

export default function App() {
  const [status, setStatus] = useState<Status | null>(null)
  const [code, setCode] = useState('')
  const [error, setError] = useState('')

  const refresh = async () => {
    try {
      setStatus(await Service.Status())
      setError('')
    } catch (e) {
      setError(String(e))
    }
  }

  useEffect(() => {
    void refresh()
  }, [])

  const generate = async () => {
    try {
      setCode(await Service.GeneratePairingCode(6))
    } catch (e) {
      setError(String(e))
    }
  }

  return (
    <div style={s.page}>
      <div style={s.card}>
        <h1 style={s.title}>RemoteDesk</h1>
        <p style={s.subtitle}>局域网远程桌面 · Windows 优先</p>

        <div style={s.row}>
          <span style={s.key}>版本</span>
          <span style={s.val}>{status?.version ?? '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>平台</span>
          <span style={s.val}>{status?.platform ?? '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>监听端口</span>
          <span style={s.val}>{status?.config?.port ?? '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>屏幕采集</span>
          <span style={s.val}>
            <span
              style={{
                ...s.badge,
                background: status?.captureAvailable ? 'rgba(76,217,100,0.18)' : 'rgba(255,107,107,0.18)',
                color: status?.captureAvailable ? '#4cd964' : '#ff6b6b',
              }}
            >
              {status?.captureAvailable ? '可用' : '当前平台占位'}
            </span>
          </span>
        </div>
        <div style={s.row}>
          <span style={s.key}>活动会话</span>
          <span style={s.val}>{status?.sessions?.length ?? 0}</span>
        </div>

        <button style={s.btn} onClick={generate}>
          生成配对码
        </button>
        {code && <div style={s.code}>{code}</div>}
        {error && <div style={s.err}>{error}</div>}
      </div>
    </div>
  )
}
