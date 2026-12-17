import { useCallback, useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { PreviewStats, Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { Monitor } from '../bindings/github.com/mogu/remotedesk/internal/capture'
import { Pill, s } from './ui'

type Preset = { label: string; quality: number; scale: number; fps: number }

const presets: Preset[] = [
  { label: '流畅 720p', quality: 55, scale: 0.66, fps: 30 },
  { label: '均衡 1080p', quality: 65, scale: 1, fps: 30 },
  { label: '清晰 1080p', quality: 85, scale: 1, fps: 20 },
]

// PreviewPanel shows the local capture loop, which is also the source the host
// will stream from once M3 lands.
export default function PreviewPanel({ status }: { status: Status | null }) {
  const [monitors, setMonitors] = useState<Monitor[]>([])
  const [stats, setStats] = useState<PreviewStats | null>(null)
  const [monitorID, setMonitorID] = useState(-1)
  const [preset, setPreset] = useState(1)
  const [streamKey, setStreamKey] = useState(0)
  const [error, setError] = useState('')

  const loadMonitors = useCallback(async () => {
    try {
      setMonitors((await Service.ListMonitors()) ?? [])
    } catch {
      // Capture is unavailable on this platform; the panel says so instead.
      setMonitors([])
    }
  }, [])

  useEffect(() => {
    void loadMonitors()
  }, [loadMonitors])

  useEffect(() => {
    const timer = window.setInterval(() => {
      Service.PreviewStats()
        .then(setStats)
        .catch(() => undefined)
    }, 700)
    return () => window.clearInterval(timer)
  }, [])

  useEffect(() => {
    return () => {
      void Service.StopPreview()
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

  const stop = useCallback(async () => {
    try {
      await Service.StopPreview()
    } catch (e) {
      setError(String(e))
    }
  }, [])

  const available = status?.captureAvailable ?? false
  const running = stats?.running ?? false
  const streamURL = `${status?.previewUrl ?? ''}?k=${streamKey}`

  return (
    <div style={s.grid}>
      <div style={s.card}>
        {available && running ? (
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

          <select style={s.select} value={preset} onChange={(e) => setPreset(Number(e.target.value))}>
            {presets.map((p, i) => (
              <option key={p.label} value={i}>
                {p.label}
              </option>
            ))}
          </select>

          {running ? (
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
        {stats?.lastError && <div style={s.err}>采集错误：{stats.lastError}</div>}
      </div>

      <div style={s.card}>
        <div style={s.row}>
          <span style={s.key}>状态</span>
          <span style={s.val}>
            <Pill tone={running ? 'on' : 'off'}>{running ? '采集中' : '已停止'}</Pill>
          </span>
        </div>
        <div style={s.row}>
          <span style={s.key}>帧率</span>
          <span style={s.val}>{stats?.fps ? stats.fps.toFixed(1) + ' fps' : '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>画质</span>
          <span style={s.val}>{stats?.quality ? `Q${stats.quality}` : '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>分辨率</span>
          <span style={s.val}>{stats?.width ? `${stats.width}×${stats.height}` : '—'}</span>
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
          <span style={s.key}>静止跳过</span>
          <span style={s.val}>{stats?.skipped ?? 0}</span>
        </div>
        <div style={s.hint}>
          采集走 GDI BitBlt，仅编码变化区域（tile 差分 + 静止跳过）；预览帧经 127.0.0.1 独立媒体服务器直送 UI，远程观看端复用同一路差分帧。
        </div>
      </div>
    </div>
  )
}
