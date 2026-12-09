import { useCallback, useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import { Pill, s } from './ui'

// ViewerPanel is the "控制端" role: it dials another RemoteDesk host.
// M2 delivers the authenticated channel; M3 will render frames here and M4 will
// forward mouse/keyboard events.
export default function ViewerPanel({ status, onChange }: { status: Status | null; onChange: () => void }) {
  const [addr, setAddr] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  // Prefill the port from config so users only type the host part.
  useEffect(() => {
    if (addr === '' && status?.config?.port) {
      setAddr(`192.168.1.10:${status.config.port}`)
    }
  }, [addr, status?.config?.port])

  const connected = status?.viewerConnected ?? false
  const sessions = (status?.sessions ?? []).filter((x) => x.role === 1)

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

  return (
    <div style={s.grid}>
      <div style={s.card}>
        <h2 style={{ margin: '0 0 6px', fontSize: 16 }}>控制端</h2>
        <p style={{ ...s.hint, marginTop: 0 }}>
          输入被控端的 IP（默认端口会自动补上）和对方显示的 6 位配对码。
        </p>

        <div style={s.controls}>
          <input
            style={{ ...s.input, flex: 1, minWidth: 180 }}
            placeholder="192.168.1.10:5900"
            value={addr}
            onChange={(e) => setAddr(e.target.value)}
            disabled={connected}
          />
          <input
            style={{ ...s.input, width: 130 }}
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
              连接
            </button>
          )}
        </div>

        {error && <div style={s.err}>{error}</div>}
        {notice && !error && <div style={s.ok}>{notice}</div>}

        <div style={{ marginTop: 18 }}>
          <div style={s.row}>
            <span style={s.key}>连接状态</span>
            <span style={s.val}>
              <Pill tone={connected ? 'on' : 'off'}>{connected ? '已连接' : '未连接'}</Pill>
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>对端名称</span>
            <span style={s.val}>{status?.viewerPeer || '—'}</span>
          </div>
          <div style={s.row}>
            <span style={s.key}>往返延迟</span>
            <span style={s.val}>
              {connected ? (status?.viewerLatencyMs ?? 0) + ' ms' : '—'}
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>对端指纹</span>
            <span style={{ ...s.mono, textAlign: 'right' }}>{sessions[0]?.fingerprint || '—'}</span>
          </div>
        </div>

        <div style={s.hint}>
          M2 只建立加密通道并测量延迟；画面串流（M3）和键鼠注入（M4）尚未接入，因此这里暂时看不到对方桌面。
        </div>
      </div>

      <div style={s.card}>
        <div style={s.key}>连接检查清单</div>
        <div style={s.hint}>
          1. 两台机器在同一子网，或路由可达。
          <br />
          2. 被控端点「开始监听」，Windows 防火墙放行该端口。
          <br />
          3. 控制端输入的配对码与被控端显示的一致。
          <br />
          4. 首次连接会记录对方证书指纹；指纹变化说明对方换机器或重装了系统。
        </div>
      </div>
    </div>
  )
}
