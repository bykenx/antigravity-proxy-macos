# 配置参考

配置文件在 `~/Library/Application Support/AntigravityProxy/config.json`，权限是 0600。下面的命令默认 `aqp` 在 PATH 里；如果没有，用 `./bin/aqp` 或 `~/.local/bin/aqp`。

大多数时候只需要改 `proxy` 和 `app` 两节。改 `proxy.*` 或 `bridge.*` 后，`aqp config set` 会给运行中的 daemon 发 `SIGHUP`；改启动相关的项，下一次 `aqp launch` 才生效。

## 先看一份完整配置

```json
{
  "proxy": {
    "host": "127.0.0.1",
    "port": 7890,
    "type": "auto",
    "username": "",
    "password": ""
  },
  "app": {
    "bundle_id": "com.google.antigravity",
    "path": "/Applications/Antigravity.app",
    "quit_running": "prompt"
  },
  "bridge": {
    "enabled": true,
    "listen": "127.0.0.1:17890",
    "dial_timeout_ms": 10000,
    "handshake_timeout_ms": 10000,
    "idle_timeout_ms": 300000
  },
  "chromium": {
    "disable_quic": true,
    "force_webrtc_non_proxied_udp": false
  },
  "proxy_rules": {
    "allowed_ports": [80, 443, 3478],
    "disallowed_action": "direct",
    "use_default_private": true,
    "bypass_domains": ["localhost", "*.local"],
    "bypass_cidrs": [
      "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12",
      "192.168.0.0/16", "169.254.0.0/16",
      "::1/128", "fe80::/10", "fc00::/7"
    ]
  },
  "launch": {
    "method": "exec",
    "on_proxy_error": "direct",
    "notify": true,
    "wait_for_start_ms": 5000
  },
  "logging": {
    "level": "info",
    "max_size_mb": 5,
    "files": 3
  },
  "doctor": {
    "probe_target": ""
  }
}
```

## 代理

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `host` / `port` | `127.0.0.1:7890` | 上游代理的地址和端口 |
| `type` | `auto` | `auto` 会先试 SOCKS5，不行再按 HTTP；也可以直接写 `socks5`、`http` 或 `https` |
| `username` / `password` | 空 | HTTP Basic 或 SOCKS5 RFC1929 认证；只存在配置文件里，不会进环境变量或 argv |

`https` 表示先和代理建立 TLS 再发 CONNECT，证书校验默认开启。

## Antigravity

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `bundle_id` | `com.google.antigravity` | 用来校验检测到的 App |
| `path` | `/Applications/Antigravity.app` | 找不到时会回退到 `~/Applications/Antigravity.app` |
| `quit_running` | `prompt` | `prompt` 弹窗确认，`auto` 直接退出，`never` 发现已运行就报错 |

`aqp launch --no-quit` 会临时覆盖成“不退出”。

## 本地桥

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `enabled` | `true` | 关掉后直接用上游代理 URL |
| `listen` | `127.0.0.1:17890` | 只允许 loopback；端口写 0 表示让系统分配 |
| `dial_timeout_ms` | `10000` | 连接上游或目标时的超时 |
| `handshake_timeout_ms` | `10000` | CONNECT、SOCKS5、TLS 握手超时 |
| `idle_timeout_ms` | `300000` | 隧道空闲多久后断开 |

## 路由规则

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `allowed_ports` | `[80,443,3478]` | 端口白名单；空数组表示所有端口都走代理 |
| `disallowed_action` | `direct` | 白名单外的端口是直连还是阻断 |
| `use_default_private` | `true` | 自动把 RFC1918、链路本地和回环加入直连 |
| `bypass_domains` | `["localhost","*.local"]` | 支持 `*.example.com` 和精确域名 |
| `bypass_cidrs` | 见示例 | CIDR 或裸 IP；回环始终直连 |

域名不会在本地解析，HTTP CONNECT 和 SOCKS5 会把域名交给上游，所以 `bypass_cidrs` 主要对 IP 字面量有用。

## 启动

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `method` | `exec` | `exec` 直接 spawn 主可执行文件；`open` 通过 LaunchServices 启动，环境变量和参数的传递受系统行为影响，通常作为备选 |
| `on_proxy_error` | `direct` | 代理不可达时，直连启动还是直接中止 |
| `notify` | `true` | 回退或出错时弹不弹窗 |
| `wait_for_start_ms` | `5000` | 启动后等多久确认进程出现 |

## 其他

| 字段 | 默认 | 说明 |
|:--|:--|:--|
| `chromium.disable_quic` | `true` | 给 Chromium 加 `--disable-quic`，避免 QUIC 绕过代理 |
| `chromium.force_webrtc_non_proxied_udp` | `false` | 加 WebRTC 的 UDP 策略，可能影响远程控制，默认不开 |
| `logging.level` | `info` | `debug` / `info` / `warn` / `error` |
| `logging.max_size_mb` / `files` | `5` / `3` | 单个日志的大小上限和保留个数 |
| `doctor.probe_target` | 空 | 可选 `host:port`，让 `doctor` 真的通过代理 CONNECT 一次 |

## 改配置

```bash
aqp config set proxy.port=7890 proxy.type=socks5
aqp config set proxy_rules.allowed_ports=80,443,3478
aqp config set proxy_rules.bypass_domains='localhost,*.local'
aqp config set launch.method=exec
aqp config set launch.on_proxy_error=abort
```

`aqp config show` 能看到完整的 JSON（密码会显示成 `***`），`aqp config validate` 会在保存前检查合法性。

## 运行时文件

| 路径 | 用途 |
|:--|:--|
| `~/Library/Application Support/AntigravityProxy/config.json` | 配置 |
| `~/Library/Application Support/AntigravityProxy/state.json` | daemon 的 PID、端口和最后错误 |
| `$TMPDIR/aqp-<uid>-<hash>.sock` | 短路径 Unix socket，绕开 macOS 的 104 字节限制 |
| `~/Library/Logs/AntigravityProxy/aqp.log` | CLI 和启动日志 |
| `~/Library/Logs/AntigravityProxy/bridge.log` | 桥的文本日志 |
| `~/Library/Logs/AntigravityProxy/bridge.jsonl` | 每一条连接一行 JSON |

## 和 Windows 配置的关系

`proxy` 和 `proxy_rules` 里的同名字段可以直接沿用。`fake_ip`、`target_processes`、`child_injection` 这些 Windows 专有字段不会报错，但在 macOS 上不起作用。

配置文件的权限必须是 0600，`aqp doctor` 会检查这一点。
