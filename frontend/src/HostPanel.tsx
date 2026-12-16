import { useCallback, useEffect, useState } from 'react'
import { Service } from '../bindings/github.com/mogu/remotedesk/internal/app'
import type { PreviewStats, Status } from '../bindings/github.com/mogu/remotedesk/internal/app'
import { Pill, s } from './ui'

// HostPanel is the "被控端" role: it exposes this machine to viewers.
export default function HostPanel({ status, onChange }: { status: Status | null; onChange: () => void }) {
  const [port, setPort] = useState(5900)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [lanIPs, setLanIPs] = useState<string[]>([])
  const [stream, setStream] = useState<PreviewStats | null>(null)

  useEffect(() => {
    Service.LANAddresses()
      .then((v) => setLanIPs(v ?? []))
      .catch(() => setLanIPs([]))
  }, [])

  // The stream is started automatically when a viewer connects, so the page has
  // to poll to show which display is going out.
  useEffect(() => {
    let alive = true
    const tick = () => {
      Service.PreviewStats()
        .then((v) => {
          if (alive) setStream(v ?? null)
        })
        .catch(() => {})
    }
    tick()
    const timer = window.setInterval(tick, 1000)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [])

  const running = status?.hostRunning ?? false
  const sessions = (status?.sessions ?? []).filter((x) => x.role === 0)

  const toggle = useCallback(async () => {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      if (running) {
        await Service.StopHost()
        setNotice('已停止监听')
      } else {
        const code = await Service.StartHost(port)
        setNotice(`开始监听，配对码 ${code}`)
      }
      onChange()
    } catch (e) {
      setError(String(e))
    } finally {
      setBusy(false)
    }
  }, [running, port, onChange])

  const rotate = useCallback(async () => {
    try {
      const code = await Service.GeneratePairingCode(6)
      setNotice(`配对码已更新：${code}`)
      onChange()
    } catch (e) {
      setError(String(e))
    }
  }, [onChange])

  const toggleInput = useCallback(async () => {
    try {
      await Service.SetInputEnabled(!(status?.inputEnabled ?? true))
      onChange()
    } catch (e) {
      setError(String(e))
    }
  }, [status?.inputEnabled, onChange])

  const toggleClipboard = useCallback(async () => {
    try {
      await Service.SetClipboardEnabled(!(status?.clipboardEnabled ?? true))
      onChange()
    } catch (e) {
      setError(String(e))
    }
  }, [status?.clipboardEnabled, onChange])

  const testInject = useCallback(async () => {
    setError('')
    setNotice('')
    try {
      await Service.TestInject()
      setNotice('已让本机注入器把鼠标移到左上角；没动的话是注入被拦（杀软/权限）')
    } catch (e) {
      setError(String(e))
    }
  }, [])

  const copyFingerprint = useCallback(() => {
    const fp = status?.localFingerprint
    if (!fp) return
    void navigator.clipboard?.writeText(fp)
    setNotice('指纹已复制')
  }, [status?.localFingerprint])

  return (
    <div style={s.grid}>
      <div style={s.card}>
        <h2 style={{ margin: '0 0 6px', fontSize: 16 }}>被控端（本机）</h2>
        <p style={{ ...s.hint, marginTop: 0 }}>
          启动后，同一局域网内的控制端输入配对码即可连入。连接走 TLS 1.3，对端通过证书指纹识别。
        </p>

        <div style={s.controls}>
          <span style={s.key}>端口</span>
          <input
            style={{ ...s.input, width: 90 }}
            type="number"
            min={1}
            max={65535}
            value={port}
            onChange={(e) => setPort(Number(e.target.value))}
            disabled={running}
          />
          <button
            style={running ? { ...s.btnOff } : { ...s.btn, ...(busy ? s.btnDisabled : {}) }}
            onClick={() => void toggle()}
            disabled={busy}
          >
            {running ? '停止监听' : '开始监听'}
          </button>
          {running && (
            <button style={s.btnOff} onClick={() => void rotate()}>
              更换配对码
            </button>
          )}
        </div>

        {error && <div style={s.err}>{error}</div>}
        {notice && !error && <div style={s.ok}>{notice}</div>}

        <div style={{ marginTop: 18 }}>
          <div style={s.row}>
            <span style={s.key}>监听状态</span>
            <span style={s.val}>
              <Pill tone={running ? 'on' : 'off'}>{running ? '监听中' : '未启动'}</Pill>
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>监听地址</span>
            <span style={s.val}>{status?.hostAddr || '—'}</span>
          </div>
          <div style={s.row}>
            <span style={s.key}>已连接</span>
            <span style={s.val}>{sessions.length}</span>
          </div>
          <div style={s.row}>
            <span style={s.key}>远程操作</span>
            <span style={s.val}>
              {status?.inputAvailable === false ? (
                <Pill tone="off">本平台不支持</Pill>
              ) : status?.inputEnabled ? (
                <Pill tone="on">允许控制</Pill>
              ) : (
                <Pill tone="warn">仅观看</Pill>
              )}
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>远程输入</span>
            <span style={s.val}>
              {status?.inputAvailable === false
                ? '本平台不支持注入'
                : (status?.inputReceived ?? 0) === 0
                  ? '尚未收到任何事件'
                  : `收到 ${status?.inputReceived ?? 0} · 注入 ${status?.inputInjected ?? 0} · 忽略 ${status?.inputIgnored ?? 0} · 失败 ${status?.inputInjectErrors ?? 0}`}
            </span>
          </div>
          {status?.inputLastError ? <div style={{ ...s.hint, color: '#ff9a9a' }}>{status.inputLastError}</div> : null}
          <div style={s.row}>
            <span style={s.key}>正在传输</span>
            <span style={s.val}>
              {stream?.running
                ? `显示器 #${stream.monitorId} · ${stream.width}×${stream.height} · ${stream.fps.toFixed(1)} fps`
                : '未采集'}
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>剪贴板同步</span>
            <span style={s.val}>
              {status?.clipboardAvailable === false ? (
                <Pill tone="off">本平台不支持</Pill>
              ) : status?.clipboardEnabled ? (
                <Pill tone="on">已开启</Pill>
              ) : (
                <Pill tone="warn">已关闭</Pill>
              )}
            </span>
          </div>
          <div style={s.row}>
            <span style={s.key}>控制端填写</span>
            <span style={s.val}>
              {lanIPs.length > 0 ? `${lanIPs[0]}:${port}` : '—'}
            </span>
          </div>
        </div>

        <div style={s.controls}>
          <button
            style={status?.inputEnabled ? s.btnOff : s.btn}
            onClick={() => void toggleInput()}
            disabled={status?.inputAvailable === false}
          >
            {status?.inputEnabled ? '暂停远程操作' : '允许远程操作'}
          </button>
          <button
            style={{ ...s.btnOff, padding: '5px 10px', fontSize: 12 }}
            onClick={() => void testInject()}
            disabled={status?.inputAvailable === false}
            title="不走网络，直接调用本机注入器把鼠标移到左上角：用来分辨是注入被拦还是事件没到"
          >
            自测注入
          </button>
        </div>
        <div style={s.hint}>
          关掉后画面照常传输，但本机不再接受对端的键鼠事件。适合"给对方看，不让他动"的场景。
        </div>

        <div style={s.controls}>
          <button
            style={status?.clipboardEnabled ? s.btnOff : s.btn}
            onClick={() => void toggleClipboard()}
            disabled={status?.clipboardAvailable === false}
          >
            {status?.clipboardEnabled ? '暂停剪贴板同步' : '开启剪贴板同步'}
          </button>
        </div>
        <div style={s.hint}>
          文本双向同步（先复制即生效）。连接建立前剪贴板里已有的内容不会被推过去；图片、文件不在同步范围内。
        </div>

        {running && status?.pairingCode && (
          <>
            <div style={{ ...s.key, marginTop: 18 }}>配对码</div>
            <div style={s.code}>{status.pairingCode}</div>
            <div style={s.hint}>
              在控制端输入 {lanIPs.length > 0 ? `${lanIPs[0]}:${port}` : '本机 IP'} 和这 6 位数字即可连接。更换配对码不影响已建立的会话。
            </div>
          </>
        )}
      </div>

      <div style={s.card}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <span style={s.key}>本机证书指纹</span>
          <button style={{ ...s.btnOff, padding: '4px 10px', fontSize: 11 }} onClick={copyFingerprint}>
            复制
          </button>
        </div>
        <div style={{ ...s.mono, marginTop: 8 }}>
          {status?.localFingerprint || '尚未生成'}
        </div>
        <div style={s.hint}>控制端首次连接时会记录该指纹（TOFU），之后指纹变化会拒绝连接。</div>

        <div style={{ ...s.key, marginTop: 18 }}>推流</div>
        <div style={s.hint}>
          {sessions.length > 0
            ? '有控制端连接，正在按默认档位（1080p / q65 / 15fps）推流。想换画质可在「本机预览」页先手动开始预览并选择档位。'
            : '有控制端连接时自动开始推流，最后一个连接断开后自动停止。'}
        </div>

        <div style={{ ...s.key, marginTop: 18 }}>在线会话</div>
        {sessions.length === 0 ? (
          <div style={s.hint}>暂无控制端连接</div>
        ) : (
          sessions.map((x) => (
            <div key={x.id} style={s.peer}>
              <div style={{ fontWeight: 600 }}>{x.peerName || '未知设备'}</div>
              <div style={s.hint}>
                {x.peer} · {x.peerPlatform || '—'}
              </div>
              <div style={s.mono}>{x.fingerprint}</div>
            </div>
          ))
        )}
      </div>
    </div>
  )
}
