# RemoteDesk

局域网远程桌面控制软件。同一程序同时具备 **被控端（Host / 服务端）** 与 **控制端（Viewer / 客户端）** 能力。

- **支持平台**：**仅 Windows**（控制端与被控端都是 Windows 程序）。macOS / Linux 当前不计划，macOS 仅作为开发/交叉编译主机。
- **GUI**：Wails v3（v3.1.0）+ React + TypeScript。
- **传输**：局域网 TCP + TLS 1.3，长度前缀帧；对端通过证书指纹识别（TOFU）。
- **编码**：M1 先用 JPEG/WebP，后续 H.264 硬件编码。

开发计划与架构详见 [`docs/开发计划.md`](docs/开发计划.md)。

## 当前进度

- ✅ **M0 项目骨架**：Wails v3 工程、`internal/` 分层、协议帧、配对码、会话管理、Wails 服务绑定、单元测试、Windows 交叉编译验证。
- 🚧 **M1 本机回环**（代码完成，待 Windows 实机验证）：GDI BitBlt 采集 → JPEG 编码 → MJPEG 推流 → 前端 `<img>` 实时预览，UI 显示 fps / 采集 ms / 编码 ms / 帧大小。
- 🚧 **M2 网络与认证**（代码完成，待双机联调）：TLS 1.3 加密通道、HELLO/AUTH 握手、配对码校验、PING/PONG 心跳与 RTT 测量；UI 分为「本机预览 / 被控端 / 控制端」三页。

> 当前**还看不到/控不了对方屏幕**：M2 只建立加密通道与心跳，远程画面（M3）与键鼠注入（M4）尚未接入。

## 目录结构

```
.
├── main.go                 # Wails 入口
├── internal/
│   ├── app/                # 暴露给前端的 Wails 服务
│   ├── auth/               # 配对码生成/校验
│   ├── capture/            # 屏幕采集（windows: GDI BitBlt；other: 占位）
│   ├── config/             # 配置
│   ├── encode/             # JPEG 编码 + 缩放
│   ├── input/              # 键鼠注入（windows / other 分平台）
│   ├── host/               # 被控端运行时（accept 循环、握手、保活）
│   ├── preview/            # MJPEG 推流 Hub + 回环媒体服务器
│   ├── protocol/           # 线上帧格式与消息定义
│   ├── session/            # 会话管理 + HELLO/AUTH 握手
│   ├── transport/          # TLS 1.3 监听/拨号、指纹、带写锁的帧读写
│   └── viewer/             # 控制端运行时（拨号、握手、心跳/RTT）
├── frontend/               # React + TS UI（Wails 自动生成 bindings）
├── build/                  # Wails 各平台构建配置
└── docs/                   # 开发计划
```

## 环境要求

- Go 1.26+
- Node.js 20+ / npm
- Wails v3 CLI：`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`
- Windows 实机或 VM（运行与联调）；macOS 上可交叉编译出 `.exe`

## 构建

### 从 macOS 交叉编译 Windows（CGO=0，无需 Docker）

```bash
# 通用 64 位 Windows
wails3 task build GOOS=windows ARCH=amd64

# Windows on ARM
wails3 task build GOOS=windows ARCH=arm64
```

产物：`bin/remotedesk.exe`（或 `bin/remotedesk-arm64.exe`）。

### 在 Windows 上本地构建

```powershell
wails3 task build
```

### 开发模式（热重载）

```bash
wails3 dev
```

## 在 Windows 上验证 M1（本机预览）

1. 运行 `bin/remotedesk.exe`（或 `wails3 dev`）。
2. 选择显示器与画质预设，点击「开始预览」，右侧面板会显示 `fps / 采集耗时 / 编码耗时 / 帧大小`。
3. 采集链路：GDI `BitBlt` + `GetDIBits` → JPEG 编码（可选缩放）→ MJPEG 推流 → 前端 `<img>` 渲染。

帧从采集循环经 `internal/preview` 的 Hub 送到一个 **只绑定 127.0.0.1 的独立 HTTP 监听**（随机端口 + 随机 16 位 hex token），启动时会把完整 URL 打到日志里：

```
preview stream: http://127.0.0.1:51234/preview/3f9a.../stream
```

| 端点 | 说明 |
| --- | --- |
| `GET /preview/<token>/stream` | `multipart/x-mixed-replace` MJPEG 流 |
| `GET /preview/<token>/frame.jpg` | 最近一帧的 JPEG（未开始采集时返回 503） |

> 为什么不走 Wails asset server：Wails v3 在 Windows 上的响应写入器会把整个响应体缓存在内存里、handler 返回后才交给 WebView2（`internal/assetserver/webview/responsewriter_windows.go` 里明确注明不支持流式），MJPEG 这种无限响应永远渲染不出来。WebView2 对非 `wails.localhost` 的请求会回落到系统网络栈，所以 127.0.0.1 独立端口可以正常流式显示。

> 性能基线（Apple M2 实测，仅参考）：1080p@q70 单帧编码约 27 ms，0.5 缩放约 10 ms。因此默认档位为 1080p@15fps，追求高帧率请选「流畅 720p」。

## 在 Windows 上验证 M2（两台机器连通）

准备两台 Windows 机器（或一台物理机 + 一台 VM，注意 VM 网络要能互通）：

1. 两台都运行 `bin/remotedesk.exe`。
2. **A 机（被控端）**：切到「被控端」页 → 确认端口 5900 → 点「开始监听」。页面会显示 6 位配对码和本机证书指纹。
3. **B 机（控制端）**：切到「控制端」页 → 输入 `A的IP:5900` 和 A 显示的配对码 → 点「连接」。
4. 连接成功后：B 机显示对端名称/指纹/往返延迟；A 机「在线会话」里出现 B 机的设备名与指纹。

排障要点：

- 首次在 A 上监听时 Windows 防火墙会弹窗，需要允许私有网络访问；否则 B 会连接超时。
- 连不上先测端口：`Test-NetConnection A的IP -Port 5900`。
- 配对码错误时 A 的日志会打印 `invalid pairing code`，B 会收到明确错误。
- 证书指纹在 `%AppData%\RemoteDesk\tls\` 下（`cert.pem` / `key.pem`），删除后重建成新身份，B 端会看到指纹变化。

安全模型（当前）：

- **TLS 1.3**，自签 ECDSA 证书，不做 CA 信任链 —— 对端身份就是证书 SHA-256 指纹。
- **TOFU（首次信任）**：B 首次连接记录 A 的指纹，`transport.Dial` 传入预期指纹即可拒绝被替换的主机。
- **配对码**：6 位数字，`crypto/rand` 生成、常量时间比较；空配对码时被控端拒绝一切连接。
- 尚未实现：已知设备持久化、失败次数限制、IP 白名单、连接授权弹窗（配置项已预留）。

## 发布（GitHub Releases）

打 tag 即自动构建并发布：

```bash
git tag v0.1.0
git push origin v0.1.0
```

或到 Actions 页面手动运行 `Release` 工作流并填写 tag。

发布的产物：

| 平台 | 文件 |
| --- | --- |
| Windows x64 | `RemoteDesk-windows-amd64.exe` |
| Windows ARM64 | `RemoteDesk-windows-arm64.exe` |
| 校验 | `SHA256SUMS.txt` |

## 持续集成

- `.github/workflows/ci.yml`：push/PR 时跑 `go vet`、竞态单测、前端构建与 Windows 交叉编译校验。
- `.github/workflows/release.yml`：tag `v*` 或手动触发，构建 Windows x64/ARM64 产物并发布 Release。

CI 关键点：Windows 目标代码为纯 Go，`CGO_ENABLED=0` 即可在 Ubuntu runner 上交叉编译；Wails CLI 也以 `CGO_ENABLED=0` 安装，无需 GTK/WebKit 依赖。

## 测试

```bash
go test ./internal/...            # 含真实 TLS over loopback 的 e2e 测试
go test ./internal/... -race
```

覆盖：协议帧、配对码、JPEG 编码、预览 Hub 与回环媒体服务器、TLS 指纹校验、Host↔Viewer 握手（错误配对码/空配对码/主动断开）、`Service` 端到端连接。

## 说明

- `go build ./...` 会尝试编译 `build/ios` 等平台辅助包而报错，这是模板目录所致；请使用 `wails3 task build` 或 `go build .`。
- 所有功能（屏幕采集、输入注入、剪贴板）**只在 Windows 上实现与验证**；非 Windows 平台仅保留可编译占位（返回 `ErrUnsupported`），方便在 macOS 上开发 UI 与协议层。
