# 排障

遇到问题先别急着改配置，把下面这些信息收一下，通常能少走很多弯路：

```bash
aqp version
aqp status --json
aqp doctor --json
tail -n 100 "$HOME/Library/Logs/AntigravityProxy/bridge.log"
tail -n 50 "$HOME/Library/Logs/AntigravityProxy/aqp.log"
```

下面的命令默认 `aqp` 在 PATH 里；如果没有，用 `./bin/aqp` 或 `~/.local/bin/aqp`。

## 先查这张表

| 现象 | 先看哪里 | 怎么处理 |
|:--|:--|:--|
| `Antigravity.app not found` | `app.path` | 用 `aqp config set app.path=...` 指到实际位置 |
| `bundle id mismatch` | `doctor` 的 App 栏 | 改对 `app.path` 或 `app.bundle_id` |
| `config not found` | 是否装过 | 先跑 `aqp install` |
| 配置报错 | `aqp config validate` | 检查 loopback、端口、CIDR 和 `proxy.type` |
| 配置权限不对 | 文件权限 | `chmod 600 ~/Library/Application Support/AntigravityProxy/config.json` |
| 启动器没反应 | `aqp launch` 的终端输出 | 直接运行 App 里的 `AntigravityProxy launch --from-launcher` 看日志 |
| 代理连不上 | `nc -z 127.0.0.1 7890` | 先把代理软件打开，或改 `proxy.host/port` |
| 代理认证失败 | `doctor` 的 proxy 栏 | 改用户名密码，或者把 `proxy.type` 改成 `auto` |
| 桥没在跑 | `launchctl print` | 见下面的“桥没有启动” |

## 启动

默认启动方式是 `launch.method=exec`，`aqp` 直接启动 `Antigravity.app/Contents/MacOS/Antigravity`，把环境变量和 argv 传进去。`launch.method=open` 通过 LaunchServices 启动，环境变量和参数传递受系统行为影响，通常只作为备选。

```bash
aqp config set launch.method=open
aqp config set launch.method=exec
```

如果 Antigravity 正在运行，`aqp launch` 会先问你要不要退出。点同意后，它会尝试 AppleScript 退出；失败再退回 `SIGTERM`，但不会 `kill -9`。如果 macOS 弹 Automation 授权，允许一次就好；不想处理这个提示，就把 `app.quit_running` 设成 `never`，自己先退出 App 再启动。

启动后没看到窗口，先看 `~/Library/Logs/AntigravityProxy/aqp.log` 里有没有 `launching via exec`，再确认配置里的 App 路径确实可执行。`Antigravity Proxy.app` 是 `LSUIElement`，没有 Dock 图标，出错时靠弹窗提示；也可以在终端里直接跑它的二进制看输出。

## 代理和桥

代理连不上时，`doctor` 会显示 `reachable=false`。先确认代理软件真的在监听那个端口，再用 `aqp config set proxy.host=... proxy.port=...` 改配置。`launch.on_proxy_error=direct` 的话，App 还是会启动，只是不走代理；设成 `abort` 就会直接停下。

认证失败通常是用户名密码不对，或者代理类型写反了：HTTP 代理填了 `socks5`，或者反过来。拿不准就把 `proxy.type` 设成 `auto`，让桥自己探测。

桥没起来时，可以手动加载 LaunchAgent：

```bash
launchctl bootstrap gui/$(id -u) "$HOME/Library/LaunchAgents/io.github.bykenx.antigravityproxy.bridge.plist"
```

想前台看日志，就直接跑 `aqp daemon`。端口被占用就换个 loopback 端口，`aqp config set bridge.listen=127.0.0.1:17891`，daemon 会自动重载。

如果怀疑回环地址被代理了，看一下 `bridge.jsonl`，正常不应该出现 `127.0.0.1` 且 `route=proxy` 的记录。Unix socket 使用 `$TMPDIR/aqp-<uid>-<hash>.sock` 这样的短路径，不会使用很长的 Application Support 路径。

## 卸载

```bash
aqp uninstall
aqp uninstall --purge
```

卸载不会碰 Antigravity.app。想确认的话，跑一下 `codesign --verify --deep --strict /Applications/Antigravity.app`。
