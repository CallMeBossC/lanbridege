# LANBridge

一款轻量、零中心服务器的 **macOS / Windows / Linux** 三端互通局域网高速文件与剪贴板互传工具，基于 **Go + Wails v2** 与原生 Web 前端构建。

---

## 核心特性

- **三端互通 & 双通道稳定发现**：同时采用自研轻量 UDP 局域网广播/组播心跳（端口 `53318/UDP`）与 mDNS（`_lanbridge._tcp`）双通道发现同一局域网下的 macOS、Windows、Linux 设备，结合 HTTPS 主动存活校验防误删与三端虚拟网卡过滤，支持手动输入 `IP:端口` 连接。
- **一键刷新网络 & 换网感知**：切换 Wi-Fi / 局域网后可点击 `🔄` 一键重新检测本机 IP 并同步扫描新网络设备；后台也会自动感知本机 IP 变化并重新广播。
- **大文件流式分片 & 断点续传**：4MB 固定分片 + 64KB 流式缓冲，支持多文件、整个文件夹拖拽发送、发送限速（MB/s）、以及发送失败/取消/拒收后一键**重发**（自动追踪接收方换网后的最新 IP）。
- **永久设备分组（10 分钟防撞车加入口令）**：
  - 在任意一台设备打开设置 → **生成加入口令（10 分钟有效）**，获得随机码 `LB-XXXX-XXXX`。
  - 另外的设备输入口令加入后即**永久绑定同一分组**，10 分钟后口令自动失效但已加入设备永久有效。
  - 同分组设备在左侧列表置顶高亮、与「其他设备」分区隔开，支持「仅看我的」一键筛选；**同时依然可以与局域网内的其他人正常互传**。
- **剪贴板 / 文本链接互传**：
  - 主界面支持在 **传文件** 与 **传文本 / 剪贴板** 之间切换，支持直接输入或一键发送当前系统剪贴板。
  - 可在设置中开启 **「同分组自动同步系统剪贴板」**：仅同分组设备发来的内容会自动写入本机剪贴板（防陌生人覆盖），其他设备发来的则弹出通知并在记录中手动复制；自动识别 `http/https` 链接并支持一键浏览器打开。
- **详细传输日志 & 桌面通知**：
  - 本地持久化记录每次传输的开始时间、总耗时、发送方与接收方设备名/地址、文件清单、大小、状态与失败原因。
  - 收到文件或剪贴板内容时，左侧列表自动将发送方置顶高亮，并触发三端原生系统桌面通知。
- **HTTPS 加密传输**：每台设备首次启动自动生成 ECDSA P-256 自签名 TLS 证书并展示 SHA-256 指纹。

---

## 安装指南

请前往仓库的 [Releases 页面](https://github.com/CallMeBossC/lanbridege/releases) 下载对应平台的安装包：

### 1. macOS（Apple Silicon `arm64`）

1. 下载 `LANBridge.zip` 并解压，得到 `LANBridge.app`。
2. 将 `LANBridge.app` 拖入「应用程序（Applications）」文件夹。
3. **首次打开说明**：由于应用未经过 Apple 公证（Notarization），如果系统提示「无法打开，因为无法验证开发者」或「已损坏」，请在终端执行：
   ```bash
   xattr -cr /Applications/LANBridge.app
   ```
   或在 **系统设置 → 隐私与安全性** 中点击「仍要打开」。

### 2. Windows（`x64`）

1. 下载 `LANBridge-amd64-installer.exe`。
2. 双击运行安装向导，按提示完成安装即可。
3. 应用基于 Microsoft Edge WebView2 运行（Windows 11 默认自带；旧版 Windows 10 若缺少运行库，安装程序会自动引导安装）。

### 3. Linux（`x86_64`）

1. 下载 `LANBridge-linux-amd64`，赋予可执行权限并运行：
   ```bash
   chmod +x ./LANBridge-linux-amd64
   ./LANBridge-linux-amd64
   ```
2. **运行时依赖**：需确保系统已安装 GTK3 与 WebKit2GTK 4.0（以及用于桌面通知的 `libnotify-bin`，可选）：
   ```bash
   # Ubuntu / Debian
   sudo apt update
   sudo apt install -y libgtk-3-0 libwebkit2gtk-4.0-37 libnotify-bin
   ```

---

## 快速使用

1. **确保三端处于同一局域网**，各自启动 LANBridge（默认监听端口 `53317/TCP`，mDNS 端口 `5353/UDP`）。
2. **（可选）将自己的多台设备编入「我的分组」**：
   - 设备 A 打开左下角 **设置** → 点击 **生成加入口令（10 分钟有效）**。
   - 设备 B / C 在设置中输入该 `LB-XXXX-XXXX` 口令 → 点击 **加入分组**。
   - 加入成功后永久有效，左侧设备列表会自动将你的设备置顶到「我的分组」。
3. **发送文件 / 文本**：
   - 在左侧点击目标设备（或点击「手动连接 IP」）。
   - **传文件**：拖拽文件/文件夹到右侧区域，或点击「选择文件 / 选择文件夹」，确认后点 **开始发送**。
   - **传文本 / 链接**：切换到「📋 传文本 / 剪贴板」，输入内容或点 **发送当前剪贴板**（快捷键 `Ctrl/Cmd + Enter`）。
4. **切换网络后重连**：若更换了 Wi-Fi 导致本机或对方 IP 变化，点击左上角或设备列表旁的 `🔄` 刷新按钮即可立即重新广播并扫描。

### 常见防火墙放行

若局域网内互相发现不到或传输超时，请检查本机防火墙是否放行：
- **TCP `53317`**（默认 P2P HTTPS 传输端口，可在设置/配置文件中调整）
- **UDP `53318`**（LANBridge 局域网主动发现与心跳）
- **UDP `5353`**（mDNS 局域网设备发现）

---

## 本地开发与三端构建

### 环境要求

- **Go** `1.22+`（本工程兼容 Go `1.26` / `1.27`）
- **Wails CLI v2**：
  ```bash
  go install github.com/wailsapp/wails/v2/cmd/wails@latest
  ```
- **macOS**：Xcode Command Line Tools
- **Windows 安装包交叉编译（在 macOS/Linux 上）**：安装 `nsis`（如 `brew install nsis`）
- **Linux 编译**：`gcc`、`pkg-config`、`libgtk-3-dev`、`libwebkit2gtk-4.0-dev`（也可通过 Docker Ubuntu 22.04 容器编译）

### 常用命令

```bash
cd lanbridge_gui

# 运行单元测试
go test -v ./...

# 本地开发热调试
wails dev

# 构建 macOS (.app)
wails build -platform darwin/arm64

# 构建 Windows 安装包 (.exe)
wails build -platform windows/amd64 -nsis
```
