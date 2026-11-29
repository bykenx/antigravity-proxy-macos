# Antigravity-Proxy for macOS

> 这是一个自用项目，按个人使用环境维护，不保证在其他 macOS 版本或 Antigravity 版本上同样工作。

Antigravity-Proxy 是一个 macOS 启动器和小型本地代理桥。它让 Antigravity 的 Language Server 和 Chromium 使用你指定的 SOCKS5 或 HTTP 代理，不需要 TUN，不修改 Antigravity.app，也不需要 `sudo`。

## 功能

- 启动 Antigravity 时注入代理环境变量和 Chromium 参数。
- 在 `127.0.0.1` 上运行 HTTP CONNECT / SOCKS5 混合代理桥，转发到 `http`、`https` 或 `socks5` 上游。
- 支持上游认证、端口白名单、内网直连和连接日志。
- 提供 CLI、LaunchAgent、状态和诊断命令。
- 不修改、不重签、不注入 Antigravity.app，也不修改系统代理。

## 工作原理

```
Antigravity Proxy.app → aqp launch
   ├─ 读取配置，检查代理连通性
   ├─ 按需退出正在运行的 Antigravity
   ├─ 确保本地桥在运行（127.0.0.1:17890）
   └─ 启动 Antigravity，传入代理环境和 Chromium 参数
          Chromium / language_server ──► 127.0.0.1:17890 ──► 上游代理
          localhost ───────────────────► 直连
```

启动器直接启动 `Antigravity.app/Contents/MacOS/Antigravity`，通过 `cmd.Env` 传入 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`、`NO_PROXY`，通过 argv 传入 `--proxy-server`、`--proxy-bypass-list` 和 `--disable-quic`。App 及其子进程会继承这套环境。

本地桥只监听回环地址，负责把请求转给上游代理。它的入站协议同时支持 HTTP CONNECT 和 SOCKS5，同一端口按首字节分流。

Windows 版使用 DLL 侧载和 MinHook 注入。macOS 上没有等价的 DLL 搜索顺序，而且 Antigravity 的发布包带 Hardened Runtime，没有允许 DYLD 注入的 entitlement；走注入路线需要先重签 App，并重新处理 TCC、Keychain 和自动更新。这个项目选择在启动时传入环境，而不是修改目标进程。更多取舍见 [docs/design.md](docs/design.md)。

## 环境要求

- macOS 13 或更高版本
- 构建需要 Go 1.23 或更高版本
- 已安装 `/Applications/Antigravity.app`，或者可以通过配置指定其他路径

## 安装

在仓库根目录执行：

```bash
make build
./bin/aqp install
```

`aqp` 默认安装到 `~/.local/bin`。如果这个目录不在 PATH 中，可以使用完整路径，或把该目录加入 PATH。

安装会创建：

| 路径 | 用途 |
|:--|:--|
| `~/Library/Application Support/AntigravityProxy/config.json` | 配置，权限 0600 |
| `~/Library/Application Support/AntigravityProxy/state.json` | 桥的运行状态 |
| `~/Library/Logs/AntigravityProxy/` | CLI、桥和连接日志 |
| `~/Library/LaunchAgents/io.github.bykenx.antigravityproxy.bridge.plist` | 守护桥的 LaunchAgent |
| `~/.local/bin/aqp` | 命令行工具 |
| `~/Applications/Antigravity Proxy.app` | 启动器 |

## 使用

```bash
aqp launch
```

或者双击 `~/Applications/Antigravity Proxy.app`。

`aqp launch` 会先确认是否退出正在运行的 Antigravity，然后重新启动它。如果不想自动退出，可以加 `--no-quit` 并手动先退出 App。

只看启动计划和将要传入的环境变量：

```bash
aqp launch --dry-run
```

## 配置

```bash
aqp config path
aqp config edit
aqp config show
aqp config set proxy.port=7890 proxy.type=socks5
```

最小配置：

```json
{
  "proxy": { "host": "127.0.0.1", "port": 7890, "type": "auto" },
  "bridge": { "listen": "127.0.0.1:17890" },
  "launch": { "method": "exec" }
}
```

`proxy.type` 支持 `auto`、`socks5`、`http` 和 `https`。代理用户名和密码只保存在配置文件中，由本地桥使用，不会进入环境变量或 argv。

完整字段和默认值见 [docs/configuration.md](docs/configuration.md)。

## 命令

| 命令 | 作用 |
|:--|:--|
| `aqp install` | 安装启动器、CLI、配置和 LaunchAgent |
| `aqp uninstall` | 卸载自有文件，`--purge` 同时删除配置和日志 |
| `aqp launch` | 退出并重启 Antigravity，注入代理设置 |
| `aqp daemon` | 前台运行本地桥 |
| `aqp status` | 查看配置、桥和活跃连接状态 |
| `aqp doctor` | 检查 App、签名、配置、代理和桥 |
| `aqp config` | 查看、编辑和校验配置 |
| `aqp logs` | 查看 CLI 或桥日志 |
| `aqp stop` | 停止本地桥 |
| `aqp version` | 显示版本 |

## 覆盖范围与限制

| 流量 | 行为 |
|:--|:--|
| Language Server → Google API | 继承 `HTTP(S)_PROXY`；实际覆盖取决于 Language Server 的网络栈 |
| Chromium 的 UI、webview、下载 | 使用 `--proxy-server` 和 `--proxy-bypass-list`，默认关闭 QUIC |
| Node 主进程和更新器 | 取决于是否读取代理环境变量 |
| localhost / 127.0.0.1 | 始终直连 |
| WebRTC / UDP / QUIC | 不保证走代理 |
| 未经启动器启动的实例 | 不覆盖 |

其他限制：

- 本地桥是回环地址上的开放代理，同一用户的其他进程也可以使用；未提供同 UID 鉴权。
- `launch.method=exec` 不经过 LaunchServices 的激活流程，深链接或前台激活可能与 Finder 启动略有差异。
- `launch.method=open` 作为备选；环境变量和参数能否传递取决于 macOS 的 LaunchServices 行为。
- Antigravity 自动更新会替换 App，但不会修改本项目的文件；启动器按 bundle id 和路径识别新版本。

## 卸载

```bash
aqp uninstall
aqp uninstall --purge
```

卸载会移除启动器、CLI、LaunchAgent 和运行状态，不会修改 Antigravity.app。

## 开发

```bash
make build
make test
make vet
make fmt
```

构建产物在 `bin/aqp`。`make build` 会在仓库内使用 `.gocache` 和 `.gotmp`，两者已加入 `.gitignore`；`make clean` 会清理。

## 文档

- [docs/configuration.md](docs/configuration.md)：完整配置字段
- [docs/troubleshooting.md](docs/troubleshooting.md)：常见问题
- [docs/design.md](docs/design.md)：设计取舍、流量路径和限制


## 灵感来源

项目受 yuaotian/antigravity-proxy 的 Windows 实现启发。它用 DLL 侧载和 MinHook 在目标进程内接管 Winsock；macOS 版换了接管方式，但配置模型和要解决的问题都来自这个项目。

上游：<https://github.com/yuaotian/antigravity-proxy>

## License

BSD-2-Clause，见 [LICENSE](LICENSE)。
