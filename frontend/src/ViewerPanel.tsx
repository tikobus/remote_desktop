import { useCallback, useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { RemoteStats, Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import { useRemoteInput } from './input'
import { Pill, s } from './ui'

const emptyStats: RemoteStats = {
  connected: false,
  width: 0,
  height: 0,
  fps: 0,
  frames: 0,
  lastBytes: 0,
  totalBytes: 0,
  lastFrameMs: 0,
  lastError: '',
  monitorId: 0,
  decodeTarget: '',
  monitors: [],
}

// ViewerPanel is the控制端 role: it dials another RemoteDesk host, then renders
// the inbound MJPEG stream in an <img>. The stream comes from this machine's own
// loopback media server (the hub is fed by frames off the TLS socket), which is
// the same rendering path the local preview uses.
export default function ViewerPanel({ status, onChange }: { status: Status | null; onChange: () => void }) {
  const [addr, setAddr] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [stats, setStats] = useState<RemoteStats>(emptyStats)
  const [streamKey, setStreamKey] = useState(0)
  const [focused, setFocused] = useState(false)

  const connected = status?.viewerConnected ?? false
  const remoteUrl = status?.remotePreviewUrl ?? ''
  const sessions = (status?.sessions ?? []).filter((x) => x.role === 1)

  // Default the address to something plausible so the field is not empty.
  useEffect(() => {
    if (addr === '' && status?.config?.port) {
      setAddr(`192.168.1.10:${status.config.port}`)
    }
  }, [addr, status?.config?.port])

  // Restart the <img> subscription whenever the connection is re-established.
  useEffect(() => {
    if (connected) setStreamKey((k) => k + 1)
  }, [connected])

  useEffect(() => {
    if (!connected) {
      setStats(emptyStats)
      return
    }
    let alive = true
    const tick = () => {
      Service.RemoteStats()
        .then((v) => {
          if (alive) setStats(v ?? emptyStats)
        })
        .catch(() => {})
    }
    tick()
    const timer = window.setInterval(tick, 700)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [connected])

  const connect = useCallback(async () => {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await Service.Connect(addr.trim(), code.trim())
      setNotice('已连接')
      onChange()
    } catch (e) {
      setError(String(e))
    } finally {
      setBusy(false)
    }
  }, [addr, code, onChange])

  const testRemoteInput = useCallback(async () => {
    setError('')
    setNotice('')
    try {
      await Service.TestRemoteInput()
      setNotice('已通过同一条通道发出一条鼠标移动；对端鼠标没动就说明事件没到或注入失败')
    } catch (e) {
      setError(String(e))
    }
  }, [])

  const disconnect = useCallback(async () => {
    setBusy(true)
    try {
      await Service.Disconnect()
      setNotice('已断开')
      onChange()
    } catch (e) {
      setError(String(e))
    } finally {
      setBusy(false)
    }
  }, [onChange])

  const monitors = stats.monitors ?? []

  const selectMonitor = useCallback(
    async (id: number) => {
      setError('')
      try {
        await Service.SelectRemoteMonitor(id)
      } catch (e) {
        setError(String(e))
      }
    },
    [],
  )

  const since = stats.lastFrameMs > 0 ? Date.now() - stats.lastFrameMs : -1
  const stalled = connected && (!stats.frames || since > 3000)
  const live = connected && stats.frames > 0
  const remoteInput = useRemoteInput(stats.monitorId, live)

  return (
    <div style={s.grid}>
      <div style={s.card}>
        <div style={s.controls}>
          <input
            style={{ ...s.input, flex: 1, minWidth: 150 }}
            placeholder="192.168.1.10:5900"
            value={addr}
            onChange={(e) => setAddr(e.target.value)}
            disabled={connected}
          />
          <input
            style={{ ...s.input, width: 110 }}
            placeholder="配对码"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            inputMode="numeric"
            maxLength={6}
            disabled={connected}
          />
          {connected ? (
            <button style={s.btnOff} onClick={() => void disconnect()} disabled={busy}>
              断开
            </button>
          ) : (
            <button
              style={{ ...s.btn, ...(busy || !addr.trim() ? s.btnDisabled : {}) }}
              onClick={() => void connect()}
              disabled={busy || !addr.trim()}
            >
              {busy ? '连接中…' : '连接'}
            </button>
          )}
        </div>

        {error && <div style={s.err}>{error}</div>}
        {notice && !error && <div style={s.ok}>{notice}</div>}

        {connected && (
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginTop: 12 }}>
            <button
              style={{ ...s.btnOff, padding: '5px 10px', fontSize: 12 }}
              onClick={() => void testRemoteInput()}
              title="通过同一条通道发出一条鼠标移动：用来分辨是前端没捕获事件还是事件没到对端"
            >
              自测发送（移到对端左上角）
            </button>
          </div>
        )}

        {connected && monitors.length > 1 && (
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginTop: 12, flexWrap: 'wrap' }}>
            <span style={{ ...s.key, fontSize: 12 }}>显示器</span>
            {monitors.map((m) => {
              const active = m.id === stats.monitorId
              return (
                <button
                  key={m.id}
                  style={{
                    ...(active ? s.btn : s.btnOff),
                    padding: '5px 10px',
                    fontSize: 12,
                  }}
                  onClick={() => void selectMonitor(m.id)}
                  disabled={active}
                  title={`${m.width}×${m.height} @ (${m.x},${m.y})`}
                >
                  {m.name || `显示器 ${m.id}`}
                  {m.primary ? ' · 主' : ''}
                  {` ${m.width}×${m.height}`}
                </button>
              )
            })}
          </div>
        )}

        <div style={{ marginTop: 14 }}>
          {connected && remoteUrl && stats.frames > 0 ? (
            <div
              {...remoteInput}
              onFocus={() => setFocused(true)}
              onBlur={() => {
                setFocused(false)
                remoteInput.onBlur()
              }}
              style={{
                ...s.screen,
                maxHeight: 'none',
                padding: 0,
                overflow: 'hidden',
                cursor: 'crosshair',
                outline: focused ? '2px solid #4a7cff' : '2px solid transparent',
                outlineOffset: 2,
                touchAction: 'none',
              }}
            >
              {/* pointerEvents none: every event must hit the wrapper, which owns
                  the coordinate mapping and the input forwarding. */}
              <img
                style={{ width: '100%', display: 'block', pointerEvents: 'none', userSelect: 'none' }}
                src={`${remoteUrl}?k=${streamKey}`}
                alt="remote screen"
                draggable={false}
              />
            </div>
          ) : (
            <div style={s.placeholder}>
              {connected
                ? stalled
                  ? '已连接，但还没有收到画面。被控端可能没有可采集的显示器。'
                  : '等待第一帧…'
                : '未连接。输入被控端的地址与配对码后点「连接」。'}
            </div>
          )}
        </div>

        {live && (
          <div style={{ ...s.hint, marginTop: 8 }}>
            {focused
              ? '已接管键鼠：点击画面即可操作对端。按 Ctrl+Alt+Del 无法发送（Windows 保留给本地）。'
              : '点一下画面即可接管键鼠。'}
          </div>
        )}

        <div style={{ display: 'flex', gap: 18, marginTop: 12, fontSize: 12, color: '#9aa6c0' }}>
          <span>
            <Pill tone={connected ? (stalled ? 'warn' : 'on') : 'off'}>
              {connected ? (stalled ? '无画面' : '接收中') : '未连接'}
            </Pill>
          </span>
          <span style={{ fontVariantNumeric: 'tabular-nums' }}>
            {stats.width > 0 ? `${stats.width}×${stats.height}` : '—'} · {stats.fps.toFixed(1)} fps ·{' '}
            {Math.round(stats.lastBytes / 1024)} KB/帧
          </span>
          <span style={{ fontVariantNumeric: 'tabular-nums' }}>
            累计 {stats.frames} 帧 / {(stats.totalBytes / 1048576).toFixed(1)} MB
          </span>
          <span style={{ marginLeft: 'auto', fontVariantNumeric: 'tabular-nums' }}>
            RTT {connected ? `${status?.viewerLatencyMs ?? 0} ms` : '—'}
          </span>
        </div>
      </div>

      <div style={s.card}>
        <div style={s.key}>会话</div>
        <div style={s.row}>
          <span style={s.key}>对端</span>
          <span style={s.val}>{status?.viewerPeer || '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>地址</span>
          <span style={s.val}>{connected ? addr : '—'}</span>
        </div>
        <div style={s.row}>
          <span style={s.key}>剪贴板</span>
          <span style={s.val}>
            {status?.clipboardAvailable === false
              ? '不支持'
              : status?.clipboardEnabled
                ? `同步中 · ${status?.clipboardSynced ?? 0} 次`
                : '已关闭'}
          </span>
        </div>
        <div style={s.row}>
          <span style={s.key}>输入发送</span>
          <span style={s.val}>
            {connected
              ? `已发 ${status?.inputSent ?? 0}${(status?.inputSendErrors ?? 0) > 0 ? ` · 失败 ${status?.inputSendErrors}` : ''}`
              : '—'}
          </span>
        </div>
        <div style={s.row}>
          <span style={s.key}>往返延迟</span>
          <span style={s.val}>{connected ? `${status?.viewerLatencyMs ?? 0} ms` : '—'}</span>
        </div>
        <div style={{ ...s.key, marginTop: 14 }}>对端指纹</div>
        <div style={{ ...s.mono, marginTop: 4 }}>{sessions[0]?.fingerprint || '—'}</div>

        <div style={{ ...s.key, marginTop: 18 }}>检查清单</div>
        <div style={s.hint}>
          1. 两台机器在同一子网，或路由可达。
          <br />
          2. 被控端点「开始监听」，Windows 防火墙放行该端口。
          <br />
          3. 配对码与被控端显示的一致。
          <br />
          4. 被控端会自动开始推流；如果画面卡住，看被控端是否选了空显示器。
        </div>

        <div style={s.hint}>
          键鼠控制：点击画面获取焦点后即可操作对端；被控端可以随时在「被控端」页关掉「允许控制」。
          画面外的系统组合键（Win 键、Ctrl+Alt+Del）由本地系统截获，不会被转发。
        </div>
      </div>
    </div>
  )
}
