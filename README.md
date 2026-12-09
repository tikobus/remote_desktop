# RemoteDesk

局域网远程桌面控制软件。同一程序同时具备 **被控端（Host / 服务端）** 与 **控制端（Viewer / 客户端）** 能力。

- **支持平台**：**仅 Windows**（控制端与被控端都是 Windows 程序）。macOS / Linux 当前不计划，macOS 仅作为开发/交叉编译主机。
- **GUI**：Wails v3（v3.1.0）+ React + TypeScript。
- **传输**：局域网 TCP + 长度前缀帧；M2 接入 TLS 1.3。
- **编码**：M1 先用 JPEG/WebP，后续 H.264 硬件编码。

开发计划与架构详见 [`docs/开发计划.md`](docs/开发计划.md)。

## 当前进度

- ✅ **M0 项目骨架**：Wails v3 工程、`internal/` 分层、协议帧、配对码、会话管理、Wails 服务绑定、单元测试、Windows 交叉编译验证。

## 目录结构

```
.
├── main.go                 # Wails 入口
├── internal/
│   ├── app/                # 暴露给前端的 Wails 服务
│   ├── auth/               # 配对码生成/校验
│   ├── capture/            # 屏幕采集（windows / other 分平台）
│   ├── config/             # 配置
│   ├── input/              # 键鼠注入（windows / other 分平台）
│   ├── protocol/           # 线上帧格式与消息定义
│   ├── session/            # 会话管理
│   └── transport/          # TCP 监听/拨号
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
go test ./internal/...
```

## 说明

- `go build ./...` 会尝试编译 `build/ios` 等平台辅助包而报错，这是模板目录所致；请使用 `wails3 task build` 或 `go build .`。
- 所有功能（屏幕采集、输入注入、剪贴板）**只在 Windows 上实现与验证**；非 Windows 平台仅保留可编译占位（返回 `ErrUnsupported`），方便在 macOS 上开发 UI 与协议层。
