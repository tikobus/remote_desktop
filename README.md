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
- 🚧 **M3 远程画面**（代码完成，待双机联调）：Host 把采集到的帧按 `VideoFrameHeader + JPEG` 推给控制端，控制端把收到的帧喂进本机 `preview.Hub`，用同一个回环 MJPEG 通道渲染；每连接一个深度 1 的队列，落后就丢帧而不是拖慢采集。
- 🚧 **M4 键鼠控制**（代码完成，待双机联调）：控制端点击画面即可接管鼠标与键盘，坐标归一化后按被控端显示器几何还原；鼠标移动按帧合并，按键点击不丢弃；被控端可随时「暂停远程操作」而不断流。
- 🚧 **M5 多显示器切换**（代码完成，待双机联调）：被控端把显示器列表发给控制端，控制端画面上一排显示器按钮，点一下就让被控端换到那块屏采集，画质/帧率保持不变。
- 🚧 **M5 剪贴板文本同步**（代码完成，待双机联调）：`GetClipboardSequenceNumber` 轮询本地剪贴板变更，文本经 `MsgClipboard` 双向同步；写入后记住内容抑制回声，连接前已有的剪贴板不补发，超过 256 KB 与图片/文件不同步。

> 当前已具备 MVP 的核心能力：**看到并操作另一台 Windows 机器**（剪贴板同步仍在 M5）。

## 目录结构

```
.
├── main.go                 # Wails 入口
├── internal/
│   ├── app/                # 暴露给前端的 Wails 服务
│   ├── auth/               # 配对码生成/校验
│   ├── capture/            # 屏幕采集（windows: GDI BitBlt；other: 占位）
│   ├── clipboard/          # 剪贴板文本读写（windows）+ 同步器（跨平台）
│   ├── config/             # 配置
│   ├── encode/             # JPEG 编码 + 缩放
│   ├── input/              # 键鼠注入（Windows SendInput + SetCursorPos）
│   ├── host/               # 被控端运行时（accept 循环、握手、保活、推流扇出）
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

## 双机联调

两台 Windows 机器上的一次性完整验证清单见 [`docs/联调清单.md`](docs/联调清单.md)：
冒烟 → 画面 → 键鼠 → 剪贴板 → 多显示器 → 10 分钟稳定性 → 排障顺序 → 问题记录格式。

日志位置（GUI 程序没有控制台，日志同时写文件）：

```
%APPDATA%\RemoteDesk\remotedesk.log      # 超过 8 MB 归档为 remotedesk.log.old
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

## 在 Windows 上验证 M3（远程画面）

沿用 M2 的两台机器：

1. A 机「被控端」点「开始监听」，B 机「控制端」输入地址 + 配对码连接。
2. 连上后 **A 会自动开始采集推流**（不需要手动点预览）；B 的「控制端」页出现对方桌面，下方显示分辨率、接收帧率、单帧大小、累计字节与 RTT。
3. B 点「断开」后，A 的推流自动停止。

画面链路：

```
A: GDI 采集 → JPEG 编码 → preview.Hub（本地预览）→ Host.BroadcastVideo → TLS socket
B: TLS socket → Viewer 读帧 → preview.Hub → 回环 MJPEG → <img>
```

调优与排障：

- 默认档位 1080p / q65 / 15fps，约 **3–4 MB/s**，千兆有线没问题；弱 WiFi 会卡顿，可在 A 的「本机预览」页手动选「流畅 720p」后再让 B 连入（手动开的预览不会被自动关闭）。
- B 显示「已连接，但还没有收到画面」→ A 没采集到内容：检查 A 是否选了空显示器、是否被 UAC 安全桌面挡着。
- B 画面卡住但 RTT 正常 → 网络带宽不足或 JPEG 解码跟不上（每帧约 10–30 ms 编码，x86 上更慢）。

## 在 Windows 上验证 M4（键鼠控制）

继续用 M2/M3 的两台机器：

1. B 连上 A 后，**点一下画面**（边框变蓝表示已获得焦点）。
2. 在 B 上移动鼠标、单击/双击/右键、滚动滚轮、输入文字、按方向键与 `Ctrl+C`/`Alt+Tab` 组合键，检查 A 的反应。
3. 在 A 的「被控端」页点「暂停远程操作」，此时 A 的鼠标不再响应 B，但 B 仍能看到画面；再点「允许远程操作」恢复。

实现要点：

- 坐标：B 把鼠标位置归一化到 [0,1]，A 按监控器矩形换算成像素后 `SetCursorPos`，多显示器也能对准。
- 键位：B 发 `KeyboardEvent.code`（物理位置），`frontend/src/keys.ts` 映射成 Windows VK，与键盘布局无关；表里没有的键直接丢弃。
- 节流：鼠标移动按 `requestAnimationFrame` 合并，按键与点击不合并。
- 卡键保护：B 失焦、断开或画面失效时会释放所有按下的键和鼠标键。

限制（属于 Windows 的设计，不是 bug）：

- `Ctrl+Alt+Del`、`Win` 键由本地系统截获，无法转发。
- 注入不到管理员权限窗口或 UAC 安全桌面（UIPI 拦截），表现为点击无反应。
- 中文/日文等 IME 组合输入暂不支持。

## 在 Windows 上验证 M5（剪贴板同步）

1. A 作被控端、B 作控制端连上后，在 B 里复制一段文字（记事本 Ctrl+C），到 A 上 Ctrl+V，应当能粘贴出来。
2. 反向验证：在 A 上复制，到 B 上粘贴。
3. 在 A 的「被控端」页点「暂停剪贴板同步」，再复制就只留在本机了。

## 在 Windows 上验证 M5（多显示器）

1. A 接两台显示器，A 启动监听、B 连上，画面右上区域会出现显示器按钮（只有一台显示器时不显示）。
2. 在 B 上点另一个显示器按钮，B 的画面应切换到那块屏；A 的「被控端」页「正在传输」一行同步变化。
3. 切过去之后在 B 上点击画面，鼠标要落在**那块屏**上（坐标映射跟着一起换）。
4. 在 A 上点「暂停远程操作」后，B 再点显示器按钮应当无效（拒绝在被控端不知情时换画面）。

实现要点：

- 用 `GetClipboardSequenceNumber` 轮询变更（400ms），不创建隐藏窗口挂 `WM_CLIPBOARDUPDATE`，省掉一条消息循环。
- 文本走 `MsgClipboard`；收到对端文本后写入本地，并记住"内容和序列号"，这样自己写入引起的变化不会被当成新变更再发回去（否则会 A→B→A 无限循环）。
- 连接建立前剪贴板里已有的内容不补发；超过 256 KB 的文本、图片和文件不同步。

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

覆盖：协议帧与视频帧编解码、配对码、JPEG 编码、预览 Hub 与回环媒体服务器、TLS 指纹校验、Host↔Viewer 握手（错误配对码/空配对码/主动断开）、`Service` 端到端连接、远程输入端到端（模拟注入器验证鼠标/按键/滚轮落点与暂停开关）、**远程画面端到端**（假采集器 → 编码 → TLS → 控制端 Hub → MJPEG 端点）、按需起流与断开自动停流、宿主消失后控制端状态回收、**剪贴板端到端**（内存剪贴板双向同步、关闭开关后不外泄、连接前文本不补发、无回声循环）。

## 致谢

感谢 [LewisOrton/tailremote](https://github.com/LewisOrton/tailremote) 的开源实现，本项目的远程画面传输与视频流优化参考了它的设计思路。

## 说明

- `go build ./...` 会尝试编译 `build/ios` 等平台辅助包而报错，这是模板目录所致；请使用 `wails3 task build` 或 `go build .`。
- 所有功能（屏幕采集、输入注入、剪贴板）**只在 Windows 上实现与验证**；非 Windows 平台仅保留可编译占位（返回 `ErrUnsupported`），方便在 macOS 上开发 UI 与协议层。
