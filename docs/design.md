# 设计说明

本文说明 macOS 版的接管方式、为什么不采用进程内注入，以及各条网络路径的覆盖边界。

## 目标

Windows 版通过 DLL 侧载和 MinHook 在目标进程内劫持 Winsock，让 Antigravity 的流量经过代理。macOS 版不修改 Antigravity.app，而是在启动时把代理环境带进 App，并用一个只监听回环地址的本地桥完成协议转换。

这样做的代价是只能影响经启动器启动的进程；换来的是不需要重签、不需要 TUN、不需要管理员权限，App 更新也不会破坏补丁。

## 为什么不做进程内注入

macOS 没有 Windows 那种“同目录同名 DLL 优先加载”的机制。MinHook 的对应物是 dyld interpose 或 `DYLD_INSERT_LIBRARIES`，但前提是目标进程允许加载外部 dylib。

Antigravity 的发布包带 Hardened Runtime，主程序、Electron Helper 和 `language_server` 的 CodeDirectory 都带 `runtime` 标记。它们的 entitlements 包含 `allow-jit`、音频/摄像头和 AppleEvents，但没有 `com.apple.security.cs.allow-dyld-environment-variables`，也没有 `com.apple.security.cs.disable-library-validation`。

这意味着：

- 不重签时，系统会忽略 `DYLD_INSERT_LIBRARIES`；
- 即使注入成功，库校验也会拒绝非同一 Team ID 签名的 dylib；
- 要绕过这两点，必须修改 App 的签名，并重新处理 TCC、Keychain 和自动更新。

代价太大，所以这个项目不在目标进程里做 hook。

## 整体结构

```
Antigravity Proxy.app → aqp launch
   ├─ 读取配置，检查代理连通性
   ├─ 按需退出正在运行的 Antigravity
   ├─ 确保本地桥在运行（127.0.0.1:17890）
   └─ 启动 Antigravity，传入代理环境和 Chromium 参数
          Chromium / language_server ──► 127.0.0.1:17890 ──► 上游代理
          localhost ───────────────────► 直连
```

启动器直接启动 `Antigravity.app/Contents/MacOS/Antigravity`，通过 `cmd.Env` 传入 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 和 `NO_PROXY`，通过 argv 传入 `--proxy-server`、`--proxy-bypass-list` 和 `--disable-quic`。App 的子进程会继承这些环境变量。

本地桥用 Go 实现，入站同时支持 HTTP CONNECT 和 SOCKS5，同一端口按首字节分流。出站支持 `http`、`https` 和 `socks5` 上游，也可以由 `auto` 探测。桥只监听回环地址，不处理非回环连接。

## 与 Windows 版的能力对应

| 能力 | Windows 版 | macOS 版 |
|:--|:--|:--|
| 进入目标进程 | DLL 侧载 | 启动器 exec 主可执行文件 |
| 连接重定向 | MinHook 接管 Winsock | 客户端直接使用本地桥 |
| DNS / FakeIP | `getaddrinfo` + FakeIP | 不需要；CONNECT 和 SOCKS5 直接携带域名 |
| 代理协议 | 进程内 SOCKS5 / HTTP | 桥内实现 |
| 子进程传播 | `CreateProcessW` 注入 | 环境变量继承；Chromium 参数统一覆盖 |
| 内网和端口策略 | routing / allowed_ports | 桥的 bypass / allowed_ports |
| UDP / QUIC | SOCKS5 UDP Associate | 不保证；Chromium 默认关闭 QUIC |
| App 更新后的修复 | 补回被删除的 DLL | 不修改 App，更新不会破坏本方案 |

## 目标进程

**Language Server** 是 Go 程序。App 用 `{...process.env, ...loginShellEnv}` 启动它，所以启动器传入的代理变量会进入它的环境。它最终是否使用代理，取决于自身的 HTTP/gRPC 客户端；不同版本可能有差异。

**Chromium** 接受 `--proxy-server` 和 `--proxy-bypass-list`。App 只在 BeyondCorp PAC 场景下调用 `setProxy`，普通消费级环境不会覆盖这两个参数。

**启动方式** 默认是 `launch.method=exec`，直接启动主可执行文件并传入环境变量和参数。`launch.method=open` 使用 `open --env/--args` 作为备选；LaunchServices 对环境和参数的传递受运行环境影响，不如直接启动稳定。

## 路由

桥在转发前会做一次路由判断：

- 回环地址、代理自身地址和本地桥地址直接连接，避免死循环；
- 命中 `proxy_rules.bypass_domains` 或 `bypass_cidrs` 的目标直接连接；
- 端口不在 `allowed_ports` 中时，按 `disallowed_action` 选择直连或阻断；
- 其余目标交给上游代理。

域名不会在本地解析。HTTP CONNECT 和 SOCKS5 会把域名原样交给上游，由代理侧完成 DNS。

## 限制

- 只影响经启动器启动的 Antigravity 实例；从 Dock 或 Spotlight 直接启动的实例不会带代理环境。
- Language Server 的 gRPC 覆盖范围取决于其自身实现，没有逐接口保证。
- WebRTC、UDP 和 QUIC 不保证走代理；Chromium 默认关闭 QUIC，但 WebRTC 仍可能直连。
- 本地桥是回环地址上的开放代理，同一用户的其他进程也可以使用；未提供同 UID 鉴权。
- 直接启动主可执行文件不经过 LaunchServices 激活流程，深链接和前台激活行为可能与 Finder 启动不同。

## 其他方案

如果确实需要覆盖不读取环境变量的进程，可以考虑：

- 只重签 `language_server`，加入允许 DYLD 和关闭库校验的 entitlement，再用 dylib interpose `connect`、`getaddrinfo`、`sendto`、`recvfrom`；
- 重签整个 App 并注入，覆盖 Chromium 和 Helper；
- 使用 Network Extension 的 `NETransparentProxyProvider` 按 bundle id 接管 TCP/UDP。

这些方案都需要额外的签名、权限或系统扩展授权，不包含在当前实现中。
