import { useCallback, useEffect, useRef, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { PreviewStats, Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { Monitor } from '../bindings/github.com/mogu/remotedesk/internal/capture'

const s = {
  page: {
    minHeight: '100vh',
    margin: 0,
    padding: '2rem',
    fontFamily:
      '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif',
    color: '#f4f6fb',
    background: 'radial-gradient(1200px 600px at 20% -10%, #1a1f3a 0%, #06070f 60%)',
    boxSizing: 'border-box' as const,
  },
  wrap: { maxWidth: 1080, margin: '0 auto' },
  header: { display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16 },
  title: { margin: 0, fontSize: 24 },
  subtitle: { color: '#9aa6c0', margin: '4px 0 20px', fontSize: 13 },
  grid: { display: 'grid', gridTemplateColumns: 'minmax(0, 2fr) minmax(260px, 1fr)', gap: 16 },
  card: {
    padding: '1.25rem',
    borderRadius: 12,
    background: 'rgba(255,255,255,0.05)',
    border: '1px solid rgba(255,255,255,0.12)',
  },
  screen: {
    width: '100%',
    aspectRatio: '16 / 9',
    borderRadius: 10,
    objectFit: 'contain' as const,
    background: '#04050a',
    border: '1px solid rgba(255,255,255,0.08)',
    display: 'block',
  },
  placeholder: {
    width: '100%',
    aspectRatio: '16 / 9',
    borderRadius: 10,
    background: '#04050a',
    border: '1px dashed rgba(255,255,255,0.15)',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    color: '#6e7a94',
    fontSize: 13,
    textAlign: 'center' as const,
    padding: 16,
    boxSizing: 'border-box' as const,
  },
  row: {
    display: 'flex',
    justifyContent: 'space-between',
    gap: 12,
    padding: '7px 0',
    borderBottom: '1px solid rgba(255,255,255,0.06)',
    fontSize: 13,
  },
  key: { color: '#9aa6c0' },
  val: { fontVariantNumeric: 'tabular-nums' as const, textAlign: 'right' as const },
  badge: { display: 'inline-block', padding: '2px 8px', borderRadius: 6, fontSize: 12 },
  controls: { display: 'flex', flexWrap: 'wrap' as const, gap: 10, alignItems: 'center', marginTop: 14 },
  btn: {
    padding: '9px 16px',
    borderRadius: 9,
    border: 'none',
    cursor: 'pointer',
    color: '#fff',
    fontWeight: 600,
    fontSize: 13,
    background: 'linear-gradient(135deg, #4a7cff 0%, #7b3dff 100%)',
  },
  btnOff: {
    padding: '9px 16px',
    borderRadius: 9,
    cursor: 'pointer',
    color: '#f4f6fb',
    fontWeight: 600,
    fontSize: 13,
    background: 'rgba(255,255,255,0.08)',
    border: '1px solid rgba(255,255,255,0.18)',
  },
  select: {
    padding: '8px 10px',
    borderRadius: 8,
    border: '1px solid rgba(255,255,255,0.18)',
    background: '#131726',
    color: '#f4f6fb',
    fontSize: 13,
  },
  code: {
    marginTop: 12,
    fontSize: 30,
    letterSpacing: 7,
    fontWeight: 700,
    color: '#ffd166',
    fontVariantNumeric: 'tabular-nums' as const,
  },
  err: { marginTop: 12, color: '#ff6b6b', fontSize: 13, whiteSpace: 'pre-wrap' as const },
  hint: { marginTop: 10, color: '#6e7a94', fontSize: 12, lineHeight: 1.6 },
}

type Preset = { label: string; quality: number; scale: number; fps: number }

const presets: Preset[] = [
  { label: '流畅 720p', quality: 55, scale: 0.66, fps: 20 },
  { label: '均衡 1080p', quality: 65, scale: 1, fps: 15 },
  { label: '清晰 1080p', quality: 85, scale: 1, fps: 10 },
]

export default function App() {
  const [status, setStatus] = useState<Status | null>(null)
  const [monitors, setMonitors] = useState<Monitor[]>([])
  const [stats, setStats] = useState<PreviewStats | null>(null)
  const [monitorID, setMonitorID] = useState(-1)
  const [preset, setPreset] = useState(1)
  const [streamKey, setStreamKey] = useState(0)
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const runningRef = useRef(false)

  const refresh = useCallback(async () => {
    try {
      setStatus(await Service.Status())
      setError('')
    } catch (e) {
      setError(String(e))
    }
  }, [])

  const loadMonitors = useCallback(async () => {
    try {
      const list = await Service.ListMonitors()
      setMonitors(list ?? [])
    } catch {
      // Capture is unavailable on this platform; the UI shows that instead.
      setMonitors([])
    }
  }, [])

  useEffect(() => {
    void refresh()
    void loadMonitors()
  }, [refresh, loadMonitors])

  // Poll capture statistics while the preview runs.
  useEffect(() => {
    const timer = window.setInterval(() => {
      Service.PreviewStats()
        .then(setStats)
        .catch(() => undefined)
    }, 700)
    return () => window.clearInterval(timer)
  }, [])

  useEffect(() => {
    runningRef.current = stats?.running ?? false
  }, [stats?.running])

  const stop = useCallback(async () => {
    try {
      await Service.StopPreview()
    } catch (e) {
      setError(String(e))
    }
  }, [])

  const start = useCallback(async () => {
    const p = presets[preset]
    try {
      await Service.StartPreview({
        monitorId: monitorID,
        quality: p.quality,
        scale: p.scale,
        targetFps: p.fps,
      })
      setStreamKey((k) => k + 1)
      setError('')
    } catch (e) {
      setError(String(e))
    }
  }, [monitorID, preset])

  // Stop the capture loop when the window goes away.
  useEffect(() => {
    return () => {
      void Service.StopPreview()
    }
  }, [])

  const generate = async () => {
    try {
      setCode(await Service.GeneratePairingCode(6))
    } catch (e) {
      setError(String(e))
    }
  }

  const available = status?.captureAvailable ?? false
  const streamURL = `${status?.previewUrl ?? '/preview/stream'}?k=${streamKey}`

  return (
    <div style={s.page}>
      <div style={s.wrap}>
        <div style={s.header}>
          <div>
            <h1 style={s.title}>RemoteDesk</h1>
            <p style={s.subtitle}>局域网远程桌面 · Windows 优先 · 本机采集预览</p>
          </div>
          <span style={{ ...s.badge, background: 'rgba(74,124,255,0.16)', color: '#8ea8ff' }}>
            {status?.platform ?? '—'}
          </span>
        </div>

        <div style={s.grid}>
          <div style={s.card}>
            {available && stats?.running ? (
              <img style={s.screen} src={streamURL} alt="本机屏幕预览" />
            ) : (
              <div style={s.placeholder}>
                {available
                  ? '尚未开始采集 —— 点击「开始预览」'
                  : `当前平台（${status?.platform ?? '未知'}）不支持屏幕采集，请在 Windows 上运行。`}
              </div>
            )}

            <div style={s.controls}>
              <select
                style={s.select}
                value={monitorID}
                onChange={(e) => setMonitorID(Number(e.target.value))}
                disabled={monitors.length === 0}
              >
                {monitors.length === 0 && <option value={-1}>无可用显示器</option>}
                {monitors.length > 0 && <option value={-1}>主显示器</option>}
                {monitors.map((m) => (
                  <option key={m.id} value={m.id}>
                    #{m.id} {m.width}×{m.height}
                    {m.primary ? ' (主)' : ''}
                  </option>
                ))}
              </select>

              <select
                style={s.select}
                value={preset}
                onChange={(e) => setPreset(Number(e.target.value))}
              >
                {presets.map((p, i) => (
                  <option key={p.label} value={i}>
                    {p.label}
                  </option>
                ))}
              </select>

              {stats?.running ? (
                <button style={s.btnOff} onClick={() => void stop()}>
                  停止预览
                </button>
              ) : (
                <button style={s.btn} onClick={() => void start()} disabled={!available}>
                  开始预览
                </button>
              )}

              <button style={s.btnOff} onClick={() => void loadMonitors()}>
                刷新显示器
              </button>
            </div>

            {status?.captureError && !available && <div style={s.err}>{status.captureError}</div>}
            {error && <div style={s.err}>{error}</div>}
          </div>

          <div style={s.card}>
            <div style={s.row}>
              <span style={s.key}>状态</span>
              <span style={s.val}>
                <span
                  style={{
                    ...s.badge,
                    background: stats?.running ? 'rgba(76,217,100,0.18)' : 'rgba(255,255,255,0.08)',
                    color: stats?.running ? '#4cd964' : '#9aa6c0',
                  }}
                >
                  {stats?.running ? '采集中' : '已停止'}
                </span>
              </span>
            </div>
            <div style={s.row}>
              <span style={s.key}>帧率</span>
              <span style={s.val}>{stats?.fps ? stats.fps.toFixed(1) + ' fps' : '—'}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>分辨率</span>
              <span style={s.val}>
                {stats?.width ? `${stats.width}×${stats.height}` : '—'}
              </span>
            </div>
            <div style={s.row}>
              <span style={s.key}>采集耗时</span>
              <span style={s.val}>{stats ? stats.captureMs.toFixed(1) + ' ms' : '—'}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>编码耗时</span>
              <span style={s.val}>{stats ? stats.encodeMs.toFixed(1) + ' ms' : '—'}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>帧大小</span>
              <span style={s.val}>
                {stats?.lastBytes ? (stats.lastBytes / 1024).toFixed(0) + ' KB' : '—'}
              </span>
            </div>
            <div style={s.row}>
              <span style={s.key}>累计帧数</span>
              <span style={s.val}>{stats?.frames ?? 0}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>监听端口</span>
              <span style={s.val}>{status?.config?.port ?? '—'}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>活动会话</span>
              <span style={s.val}>{status?.sessions?.length ?? 0}</span>
            </div>
            <div style={s.row}>
              <span style={s.key}>版本</span>
              <span style={s.val}>{status?.version ?? '—'}</span>
            </div>

            <button style={{ ...s.btn, marginTop: 16, width: '100%' }} onClick={generate}>
              生成配对码
            </button>
            {code && <div style={s.code}>{code}</div>}
            {stats?.lastError && <div style={s.err}>采集错误：{stats.lastError}</div>}
            <div style={s.hint}>
              采集走 GDI BitBlt，编码走 JPEG + MJPEG 局域网推流；帧通过内置 HTTP 服务直送 UI，不经过 IPC。
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
