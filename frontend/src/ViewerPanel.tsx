import { useCallback, useEffect, useRef, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { RemoteStats, Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import { useRemoteInput } from './input'
import { Pill, s } from './ui'

const emptyStats: RemoteStats = {
  connected: false,
  relativeMouse: false,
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

const SENS_KEY = 'remotedesk.lookSensitivity'
const MIN_SENS = 0.2
const MAX_SENS = 3

type LockFlavor = '' | 'raw' | 'plain'

function loadSensitivity(): number {
  try {
    const raw = window.localStorage.getItem(SENS_KEY)
    if (raw) {
      const n = Number(raw)
      if (Number.isFinite(n)) return Math.min(MAX_SENS, Math.max(MIN_SENS, n))
    }
  } catch {
    // Storage can be unavailable; fall back to the default.
  }
  return 1
}

function isPromise(x: unknown): x is Promise<void> {
  return typeof (x as { then?: unknown } | null)?.then === 'function'
}

// requestPointerLock with raw movement preferred and plain pointer lock as the
// fallback for WebView2 builds that reject unadjustedMovement. Older engines
// return undefined instead of a promise, hence the runtime then-check.
async function lockPointer(el: HTMLElement): Promise<LockFlavor> {
  try {
    const res: unknown = el.requestPointerLock({ unadjustedMovement: true })
    if (isPromise(res)) await res
    return 'raw'
  } catch {
    // Fall through to the no-argument call below.
  }
  const res: unknown = el.requestPointerLock()
  if (isPromise(res)) await res
  return 'plain'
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
  const [lookMode, setLookMode] = useState(false)
  const [lockFlavor, setLockFlavor] = useState<LockFlavor>('')
  const [sensitivity, setSensitivity] = useState(loadSensitivity)
  const [lookError, setLookError] = useState('')
  const surfaceRef = useRef<HTMLDivElement | null>(null)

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

  // Track pointer lock state; Esc exits lock in the browser and fires this
  // event, as do exitPointerLock() and window/visibility teardown.
  useEffect(() => {
    const onLockChange = () => {
      const locked = document.pointerLockElement === surfaceRef.current
      setLookMode(locked)
      if (locked) {
        setLookError('')
      } else {
        setLockFlavor('')
      }
    }
    const onLockError = () => {
      setLookError('无法捕获鼠标（Pointer Lock 被拒绝）。请确认窗口在前台后重试。')
    }
    document.addEventListener('pointerlockchange', onLockChange)
    document.addEventListener('pointerlockerror', onLockError)
    return () => {
      document.removeEventListener('pointerlockchange', onLockChange)
      document.removeEventListener('pointerlockerror', onLockError)
      if (document.pointerLockElement) document.exitPointerLock()
    }
  }, [])

  // Persist the look sensitivity across sessions.
  useEffect(() => {
    try {
      window.localStorage.setItem(SENS_KEY, String(sensitivity))
    } catch {
      // Ignore storage failures.
    }
  }, [sensitivity])

  const enterLookMode = useCallback(async () => {
    const el = surfaceRef.current
    if (!el) return
    setLookError('')
    el.focus()
    try {
      const flavor = await lockPointer(el)
      setLockFlavor(flavor)
    } catch (e) {
      setLockFlavor('')
      setLookError(`无法进入视角模式：${String(e)}`)
    }
  }, [])

  const connect = useCallback(async () => {
    setBusy(true)
    setError('')
    setNotice('')
    setLookError('')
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
    setLookError('')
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

  // Connection loss (or switching away from a live frame) must release the
  // pointer so the user is not trapped in a dead look mode.
  useEffect(() => {
    if (!live && document.pointerLockElement) document.exitPointerLock()
  }, [live])

  // Blur and hidden-tab teardown for pointer lock.
  useEffect(() => {
    if (!lookMode) return
    const exit = () => {
      if (document.pointerLockElement) document.exitPointerLock()
    }
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') exit()
    }
    window.addEventListener('blur', exit)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      window.removeEventListener('blur', exit)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [lookMode])

  const remoteInput = useRemoteInput(stats.monitorId, live, { enabled: lookMode, sensitivity })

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
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginTop: 12, flexWrap: 'wrap' }}>
            <button
              style={{ ...s.btnOff, padding: '5px 10px', fontSize: 12 }}
              onClick={() => void testRemoteInput()}
              title="通过同一条通道发出一条鼠标移动：用来分辨是前端没捕获事件还是事件没到对端"
            >
              自测发送（移到对端左上角）
            </button>
          </div>
        )}

        {connected && live && (
          <div style={{ display: 'flex', gap: 12, alignItems: 'center', marginTop: 12, flexWrap: 'wrap' }}>
            <button
              style={{
                ...(lookMode ? s.btn : s.btnOff),
                padding: '5px 10px',
                fontSize: 12,
                ...(!stats.relativeMouse ? s.btnDisabled : {}),
              }}
              onClick={() => {
                if (lookMode) {
                  if (document.pointerLockElement) document.exitPointerLock()
                } else {
                  void enterLookMode()
                }
              }}
              disabled={!stats.relativeMouse}
              title={
                stats.relativeMouse
                  ? '进入视角模式：捕获鼠标，移动鼠标转动对端镜头；按 Esc 或 Ctrl+Alt+Shift 退出'
                  : '被控端不支持相对鼠标视角模式'
              }
            >
              {lookMode ? '视角模式中' : '视角模式'}
            </button>
            <label style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12, color: '#9aa6c0' }}>
              灵敏度
              <input
                type="range"
                min={MIN_SENS}
                max={MAX_SENS}
                step={0.05}
                value={sensitivity}
                onChange={(e) => setSensitivity(Number(e.target.value))}
                style={{ width: 120 }}
              />
              <span style={{ fontVariantNumeric: 'tabular-nums', minWidth: 32 }}>
                {sensitivity.toFixed(2)}
              </span>
            </label>
            {!stats.relativeMouse && (
              <span style={{ ...s.key, fontSize: 12 }}>被控端不支持相对鼠标视角模式</span>
            )}
          </div>
        )}

        {lookError && <div style={s.err}>{lookError}</div>}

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
              ref={surfaceRef}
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
                position: 'relative',
                cursor: lookMode ? 'none' : 'crosshair',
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
              {lookMode && (
                <div
                  style={{
                    position: 'absolute',
                    left: 0,
                    right: 0,
                    top: 0,
                    padding: '8px 12px',
                    background: 'rgba(4,5,10,0.82)',
                    borderBottom: '1px solid rgba(74,124,255,0.4)',
                    color: '#dfe6ff',
                    fontSize: 12,
                    lineHeight: 1.5,
                    pointerEvents: 'none',
                  }}
                >
                  视角模式：移动鼠标转动视角，按 <b>Esc</b> 或 <b>Ctrl+Alt+Shift</b> 退出（Esc
                  不会发送到对端；要打开游戏菜单请退出后再按一次 Esc）。
                  {lockFlavor === 'plain' && (
                    <div style={{ color: '#ffd166' }}>
                      当前环境不支持原始位移，已回退普通 Pointer Lock，系统鼠标加速可能影响手感。
                    </div>
                  )}
                </div>
              )}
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
            {lookMode
              ? '视角模式：鼠标已被捕获，移动鼠标转动视角；按 Esc 或 Ctrl+Alt+Shift 退出。'
              : focused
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
          <span style={s.key}>相对鼠标</span>
          <span style={s.val}>
            {connected ? (stats.relativeMouse ? '支持' : '被控端不支持') : '—'}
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
