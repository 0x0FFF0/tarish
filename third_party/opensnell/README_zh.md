# OpenSnell

[English](README.md) | 简体中文

OpenSnell 是 Snell 代理协议 **v4**、**v5** 和 **v6** 的 Go 实现，包含服务端与
客户端。下文列出的所有路径都已经过验证，可与官方 Surge `snell-server`
（v5.0.1、v6.0.0 的 b1/b2/b3/b4 各个 beta、rc/rc2 候选版以及 v6.0.0 正式版）端到端互通。

当前的重点是 **Snell v6.0.0** 正式版（即原样转正的 rc2 二进制）—— 线路与 b2/b3/b4 完全相同。b3 新增了 `mode`
设置（`default` / `unshaped` / `unsafe-raw`），rc 修复了 UDP 转发开始时头几个包
可能被截断的问题，rc2 则在客户端访问被 `dns-ip-preference` 禁用的 IP 族地址时
返回清晰的报错。v6.0.0 还支持逗号分隔的多个 `listen` 地址，并要求 PSK 为 12–255
字节。关于 v4/v5 与各个 v6 版本之间的区别以及该如何选择，请见
**[协议版本](#协议版本)**。

Snell v5 的 UDP/QUIC 代理模式目前只在**服务端**实现；如果要为下游应用启用
HTTP/3 加速，请将 OpenSnell 服务端搭配 **Surge** 客户端，或任何支持 v5 的
客户端使用。

> **想要官方 Surge `snell-server` 没有的功能？**
> [`alpha`](https://github.com/missuo/opensnell/tree/alpha) 分支会跟随
> `main`，并在此基础上加入不属于 Surge 标准行为的实验扩展。目前包含
> `tcp-brutal` 拥塞控制。`main` 保持与官方服务端的严格互通性；
> `alpha` 用于承载 Surge 官方未提供的扩展功能。

### 为什么不支持 v1 / v2 / v3？

本项目有意不再支持早期 Snell 协议。它们的流帧格式早于 v4 的 padding/AEAD
重设计，如今在线路上已经很容易被指纹识别。尤其是 v1/v2/v3 的流量模式已经
无法可靠穿越 GFW，因此不建议用于新的部署。如果你仍有暂时不能下线的 v1/v2
旧环境，可以使用同类项目 [open-snell](https://github.com/icpz/open-snell)
及其分支；这些项目仍然实现了旧版本。本代码库只聚焦当前 Surge
`snell-server` 所使用的 v4 / v5 / v6 线路协议。

## 功能矩阵

v4/v5 与 v6 在控制面上差异较大，因此分成两张表 —— 最显著的是 **v6 移除了
`http`/`tls` obfs 层**（由其内建的整形逻辑取代）**以及 v5 的 QUIC 代理模式**，
同时新增了 `mode` 选择器。

### Snell v4 / v5

| 路径                                  | `snell-server` | `snell-client` |
| ------------------------------------- | -------------- | -------------- |
| TCP CONNECT                           | ✅             | ✅             |
| 可复用的 TCP CONNECT（`CommandConnectV2`） | ✅        | ✅             |
| UDP-over-TCP（snell datagram）        | ✅             | ✅             |
| `http` / `tls` obfs                   | ✅             | ✅             |
| Dynamic Record Sizing（v5）           | ✅             | ✅             |
| `egress-interface`                    | ✅             | —              |
| `ipv6` 出站地址族开关                 | ✅             | —              |
| 自定义上游 DNS（`dns = …`）           | ✅             | —              |
| TCP Fast Open（仅 Linux）             | ✅             | ✅             |
| **QUIC 代理模式**                     | ✅             | 使用 Surge     |

### Snell v6（b1 / b2 / b3 / b4 / rc / rc2 / v6.0.0）

| 路径                                  | `snell-server` | `snell-client` |
| ------------------------------------- | -------------- | -------------- |
| TCP CONNECT                           | ✅             | ✅             |
| 可复用的 TCP CONNECT（`CommandConnectV2`） | ✅        | ✅             |
| UDP-over-TCP（snell datagram）        | ✅             | ✅             |
| **`mode`**（default / unshaped / unsafe-raw，b3） | ✅  | ✅             |
| 始终运行最新 v6 版本（v6.0.0）       | ✅             | ✅             |
| 多地址 `listen`（v6.0.0）             | ✅             | —              |
| 内建逐帧整形（default 模式）          | ✅             | ✅             |
| `dns-ip-preference` 含 `ipv4-only`/`ipv6-only` 拒绝（rc2） | ✅ | — |
| `egress-interface`                    | ✅             | —              |
| `dns-ip-preference` / 自定义 DNS      | ✅             | —              |
| TCP Fast Open（仅 Linux）             | ✅             | ✅             |
| `http` / `tls` obfs                   | — *（v6 已移除）* | — *（v6 已移除）* |
| QUIC 代理模式                         | — *（仅 v5）*  | — *（仅 v5）*  |

## 协议版本

Snell 有两代线路协议，而 v6 在正式版 v6.0.0 之前发布了四个 beta（b1–b4）和两个候选版
（rc、rc2）—— 只有 b1 与其余**线路互不兼容**，b2/b3/b4/rc/rc2/v6.0.0 共用同一套线路。客户端与服务端
必须就版本达成一致（从 v6.0.0b3 起还要就 `mode` 一致）。下面是完整的版本图景以及
该如何选择。

### v4 / v5 —— 最初的 AEAD 线路

v4 和 v5 共用**同一套 TCP 线路格式**：每个方向一个 16 字节 salt，随后是
AES-128-GCM 帧（`Argon2id` 密钥），每帧带 padding 以及 padding↔密文交换以做
流量整形混淆。v5 增加了 **Dynamic Record Sizing**（帧大小逐步放大）和服务端的
**QUIC 代理模式**；在 TCP 线路上 v4 客户端与 v5 客户端无法区分。这是**默认**项 ——
在客户端用 `version = v4` 或 `version = v5` 选择；服务端在不加 `--v6*` 标志时
即说 v5。

### v6 —— 由 PSK 派生的混淆线路

v6 保持 v4/v5 的*内层*请求/响应协议不变，但把**外层**帧换成了完全由 PSK 派生的
逐部署 profile：salt 不再作为前缀发送，而是散布进一个置换后的区域；每一帧前面
都有一段随机 header-AAD；数据帧带有确定性的 padding 密钥流以及 padding↔密文交换。
加密（`Argon2id` → AES-128-GCM）与内层协议相对 v4/v5 没有变化。

存在七个版本；只有 b1 的线路独立 —— b2/b3/b4/rc/rc2/v6.0.0 共用同一套线路。二进制
**只运行最新版**——`--v6`（服务端）/ `version = v6`（客户端）始终说 v6.0.0：

| 版本 | 线路上改了什么 | 二进制是否可选 | 状态 |
| ---- | -------------- | -------------- | ---- |
| **b1** | 首个 v6：整形 PRF 用 keyed-**BLAKE2b**；CPU 重，在官方 C 服务端上单核受限 | 否 | 已放弃（代码保留供参考/测试） |
| **b2** | 整形 PRF 换成快速整数哈希（wyhash + splitmix64）；静态二进制；多核。**PSK 派生值与 b1 不同** | 否（其线路 == 默认 b2+ 线路） | 已被取代 |
| **b3** | **线路与 b2 完全相同**，外加新的 `mode` 选择器（见下） | 否（其线路 == v6.0.0） | 已被取代 |
| **b4** | **线路与 b3 完全相同** —— 纯二进制改动：依赖库刷新、移除 UPX 自解压壳（现在以非压缩形态发布，约 2.85 MB）、修复 UDP 转发 | 否（其线路 == v6.0.0） | 已被取代 |
| **rc** | **线路与 b4 完全相同** —— 修复 UDP 转发开始时头几个包可能被截断的 bug（服务端内部） | 否（其线路 == v6.0.0） | 已被取代 |
| **rc2** | **线路与 rc 完全相同** —— 当客户端访问被 `dns-ip-preference`（`ipv4-only` / `ipv6-only`）禁用族的 IP 字面量目标时，返回清晰的 `IPvN target is disabled by server configuration` 报错 | 否（其线路 == v6.0.0） | 已被取代 |
| **v6.0.0** | **rc2 二进制原样转正**（sha256 完全相同）。OpenSnell 也对齐了它的配置处理：多地址 `listen`、PSK 必须为 12–255 字节 | **是** —— `--v6` / `version = v6` | **当前 / 唯一可选** |

理由：b1 线路不兼容且已过时，b2→v6.0.0 的 default 线路逐字节相同，所以除了最新版
没有理由运行别的。因此二进制只暴露一个 v6 选择器，始终跟随最新版（今天是 v6.0.0；
之后的版本发布时，`--v6` 就跟随它）。b1 与 b2 的派生算法仍保留在包里
（`v6_profile.go` / `v6b2_profile.go`，由测试覆盖），只是**故意不**从 CLI 暴露。
客户端配置里旧的 `version = v6b1` / `v6b2` 会被接受，但给出弃用警告并按最新线路运行。

我们通过直接静态分析官方 rc/rc2 的 Linux 二进制（自 b4 起以非压缩形态发布）确认线路
未变：所有具辨识度的 b2-profile 常量 —— 24 字节种子前缀、七个族常量、PRF/splitmix
魔数 —— 在 rc 与 rc2 中逐字节一致；rc→rc2 的差异只是新增的 IPv4/IPv6 禁用报错字符串。
随后对官方 `snell-server v6.0.0rc2`（2026-08-07 构建）实测：我方客户端可通过它完成
真实的 TCP（HTTPS）与 UDP-over-TCP 请求（本机回环与跨主机均可），我方服务端也复现了
rc2 的禁用族拒绝行为。

### v6.0.0b3 的 `mode`

b3 唯一新增的就是一个 `mode` 开关，用来选择施加多少混淆/加密层。它**两端必须
一致**（留空 = `default`）：

| `mode` | 加密 | 混淆 | 线路上 | 适用场景 |
| ------ | ---- | ---- | ------ | -------- |
| `default` | AES-128-GCM | 完整（b2 整形线路） | salt 散布 + header-AAD + padding/交换 | 常规使用 —— 抗 GFW |
| `unshaped` | AES-128-GCM | 无 | 明文 16 字节 salt + 纯 AEAD 帧；“看起来完全随机”，快约 10% | 想要最大吞吐且只需要加密 |
| `unsafe-raw` | 无 | 无 | 明文按长度分帧；无 salt/tag | **仅**用于本就安全的网络（内网 / 嵌套隧道） |

在 `snell-server` 和 `snell-client` 两端，用配置文件的 `mode` 键**或** `--mode`
启动参数设置（参数覆盖配置文件）。每个 mode 的逐字节线路规格见
[`docs/snell-v6b3-mode.md`](docs/snell-v6b3-mode.md)。

> **兼容性说明：** `default` 模式在 b2/b3/b4/rc/rc2/v6.0.0 之间逐字节一致，因此 v6
> 客户端与 b3/b4/rc/rc2/**v6.0.0** 的 `default` 服务端无需改任何配置即可互通 —— 已对官方 **rc2**
> 服务端实测验证（TCP HTTPS + UDP-over-TCP，本机回环与跨主机），包括握手包在线路上
> 与 b2 大小完全一致。b4/rc/rc2 都是纯二进制 / bug 修复版（依赖刷新、移除 UPX、修复
> UDP 转发截断、以及 rc2 的禁用族报错），线路上没有任何变化。

## 安装

### 一键安装服务端（Linux + systemd）

```sh
bash <(curl -fsSL https://s.ee/opensnell)
```

交互式安装器会：

- 让你选择 **OpenSnell**（默认，GPLv3，支持所有平台）或
  **官方 Surge `snell-server v5.0.1`**（闭源，仅 Linux）。
- 如果 PSK 留空，使用 `openssl` 自动生成随机 PSK。
- 如果端口留空，在 `10000–60000` 范围内随机选择一个未占用端口。
- 写入 `/etc/snell/snell-server.conf`，安装 systemd unit
  （`snell-server.service`），在 UFW / firewalld 已启用时自动放行端口，
  并启动服务。
- 再次运行时可使用 `reconfigure`、`update`、`uninstall`、`start`、`stop`、
  `restart`、`status` 或 `info`；详见 `./install.sh help`。

### Docker / Docker Compose

服务端镜像发布在 GHCR：`ghcr.io/missuo/opensnell-server`
（多架构：`linux/amd64` 与 `linux/arm64`）。所有配置都通过环境变量传入，
入口脚本会在启动时将其渲染为 `snell-server.conf`。如果 `SNELL_PSK`
留空，容器首次启动时会自动生成随机 PSK 并打印到日志。

```yaml
# compose.yaml
services:
  snell-server:
    image: ghcr.io/missuo/opensnell-server:latest
    container_name: snell-server
    restart: unless-stopped
    ports:
      - "2333:2333/tcp"
      - "2333:2333/udp"
    environment:
      SNELL_LISTEN: "0.0.0.0:2333"
      SNELL_PSK: ""           # 留空则自动生成
      SNELL_OBFS: "off"
      SNELL_UDP: "true"
      SNELL_QUIC: "true"
      SNELL_IPV6: "true"
      SNELL_TFO: "false"
      # SNELL_EGRESS_INTERFACE: "eth0"
      # SNELL_DNS: "1.1.1.1, 8.8.8.8"
```

```sh
docker compose up -d
docker compose logs snell-server   # 留空 PSK 时，从日志里取自动生成的值
```

也可以直接用 `docker run`：

```sh
docker run -d --name snell-server --restart unless-stopped \
  -p 2333:2333/tcp -p 2333:2333/udp \
  -e SNELL_PSK=your-shared-secret \
  ghcr.io/missuo/opensnell-server:latest
```

带 tag 的版本可以使用 `:1.0.3`、`:1.0`、`:1` 等。

### 从源码构建

```sh
go build -o snell-server ./cmd/snell-server
go build -o snell-client ./cmd/snell-client
```

也可以直接安装：

```sh
go install github.com/missuo/opensnell/cmd/snell-server@latest
go install github.com/missuo/opensnell/cmd/snell-client@latest
```

## 服务端配置

`snell-server.conf` 通过 `-c <path>` 传入。所有配置项都位于 `[snell-server]`
段内。线路版本由 **`--v6` 启动参数**（运行最新 v6 版本，即 v6.0.0）选择，而非配置文件。

### 极简配置（v5 / v6 通用）

```ini
[snell-server]
listen = 0.0.0.0:2333
psk = your-shared-secret
```

以 v5（默认）或 v6（`--v6`）运行 —— 见下方 [运行](#运行)。大多数部署只需要这些。

### 全部参数

每个键都标注了它适用的线路。**填了另一条线路专用的键会给出警告并忽略**（服务端
照常启动运行），因此一份配置可以在不同版本间共用。标签：`[both]` = v4/v5 + v6，
`[v5]` = 仅 v4/v5，`[v6]` = 仅 v6。

```ini
[snell-server]

; [both] 必填。监听地址。0.0.0.0:<port> 接受任意来源，127.0.0.1:<port> 用于
; 反代后端，[::]:<port> 用于双栈入站。多个地址用逗号分隔，
; 例如 0.0.0.0:2333,[::]:2333。
listen = 0.0.0.0:2333

; [both] 必填。预共享密钥，原始 UTF-8（不做 base64），需与客户端一致。
; v6 下长度必须为 12–255 字节（否则服务端拒绝启动）。
psk = your-shared-secret

; [v6] 加密模式。默认 `default`。必须与客户端一致。也可用 --mode 设置
; （参数覆盖该键）。
;   default     — 混淆 + AES（b2→v6.0.0 整形线路）
;   unshaped    — 仅 AES，不做混淆（快约 10%，“看起来完全随机”）
;   unsafe-raw  — 不加密也不混淆，明文分帧；仅用于本就安全的网络（内网 / 嵌套隧道）
mode = default

; [v5] 混淆层：off | http | tls。默认 off。v6 有自己的内建整形并移除了该层
; （在 v6 下会被忽略并警告）。
obfs = off

; [both] 接受客户端的 UDP-over-TCP（snell 的 datagram-in-stream）。默认 true。
udp = true

; [v5] QUIC 代理模式。默认 true。监听 UDP/<port> 并转发包裹的 QUIC，用于
; 配合 Surge（`block-quic=off`）做 HTTP/3 加速。v6 没有 QUIC 信封，
; 因此在 v6 下被忽略（不开 UDP 监听）。
quic = true

; [both] 把所有出站 socket 绑定到指定网卡（Linux 用 SO_BINDTODEVICE，
; macOS 用 IP_BOUND_IF）。默认留空（主机默认路由）。
egress-interface =

; [both] 出站 DNS 结果的 IP 偏好（v6 的规范键；别名 `ipv-preference`）。
; 控制上游拨号偏好/限制 IPv4 还是 IPv6。取值：
; default | prefer-ipv4 | prefer-ipv6 | ipv4-only | ipv6-only。
; `prefer-ipv4` / `prefer-ipv6` 会优先尝试首选族、失败再回退到另一族；
; `ipv4-only` / `ipv6-only` 只用一个族，且客户端访问被禁用族的 IP 字面量目标时，
; 会收到清晰的 "IPvN target is disabled by server configuration" 报错
; （snell-server v6.0.0rc2）。`default` 交由解析器决定顺序。
; 官方的别名也接受：first-result = default、ipv4-preferred = prefer-ipv4、
; ipv6-preferred = prefer-ipv6、only-ipv4 = ipv4-only、only-ipv6 = ipv6-only。
dns-ip-preference = default

; [both] `dns-ip-preference` 的已弃用布尔别名，保留以兼容 v5 时代：
; false => ipv4-only，true => default。两者都设时以 `dns-ip-preference` 为准。
; 只影响出站；入站由 `listen` 决定。
ipv6 = true

; [both] 解析目标域名用的上游 DNS，逗号分隔。默认留空（系统解析器）。
; 每项是带可选 :port 的 IP。
dns =

; [both] TCP Fast Open（RFC 7413），仅 Linux。默认 false。为每条新 TCP 省一个
; RTT。需要 `sysctl -w net.ipv4.tcp_fastopen=3`。其他平台为空操作。
tfo = false
```

### 运行

```sh
./snell-server -c snell-server.conf            # v5（默认），info 日志
./snell-server -c snell-server.conf -v         # v5，debug 日志
./snell-server -c snell-server.conf --v6       # v6（最新版，v6.0.0）
./snell-server -c snell-server.conf --v6 --mode unshaped   # v6（最新版，v6.0.0）unshaped 模式
```

v6 严格通过 `--v6` 显式开启（没有对应配置键）；不加标志时服务端说 v5。`--v6`
始终运行最新 v6 版本（v6.0.0）—— 见 [协议版本](#协议版本)。`--mode` 作用于 v6 线路，
且必须与客户端一致。

一个最小的 systemd unit 可以写成：

```ini
[Unit]
Description=OpenSnell server
After=network.target

[Service]
ExecStart=/usr/local/bin/snell-server -c /etc/snell/snell-server.conf
Restart=on-failure
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
```

## 客户端配置

`snell-client.conf` 会暴露一个本地 **SOCKS5** 代理（TCP CONNECT 加
UDP ASSOCIATE），并把每个接收到的请求都通过 snell 服务端建立隧道。
如需使用 QUIC/HTTP-3，请使用 Surge 作为前端；本客户端面向已经支持
SOCKS5 的工具，例如 `curl --socks5-hostname`、浏览器代理设置、
应用内 SOCKS5 接口等。

### 极简配置（v5 / v6 通用）

```ini
[snell-client]
listen = 127.0.0.1:1080
server = your-server.example.com:2333
psk = your-shared-secret
version = v5          ; 或 v6 走 Snell v6 线路
```

### 全部参数

约定与服务端相同：每个键标注 `[both]`、`[v5]`（仅 v4/v5）或 `[v6]`（仅 v6），
**填了另一条线路专用的键会给出警告并忽略**。

```ini
[snell-client]

; [both] 必填。本地 SOCKS5 监听地址。除非确实要暴露到局域网，否则绑定 127.0.0.1。
listen = 127.0.0.1:1080

; [both] 必填。远端 snell 服务端，host:port。
server = your-server.example.com:2333

; [both] 必填。预共享密钥，必须与服务端 `psk` 逐字节一致。
psk = your-shared-secret

; [both] 此客户端使用的线路。默认 v5。必须与服务端一致。
;   v4 — 明确声明为 v4 客户端
;   v5 — 明确声明为 v5 客户端（v4 与 v5 共用一套 TCP 线路，故为信息性）
;   v6 — Snell v6（始终为最新版，v6.0.0）；与下方 `mode` 搭配
; （旧的 v6b1 / v6b2 仍被接受，但已弃用 —— 会按最新 v6 运行。）
version = v5

; [v6] 加密模式。默认 `default`。必须与服务端一致。也可用 --mode 设置
; （参数覆盖该键）。
;   default     — 混淆 + AES（b2→v6.0.0 整形线路）
;   unshaped    — 仅 AES，不做混淆（快约 10%）
;   unsafe-raw  — 不加密也不混淆（仅用于安全网络）
mode = default

; [v5] 混淆层：off | http | tls。默认 off。必须与服务端一致。v6 移除了该层
; （由内建整形取代）—— 在 v6 下会被忽略并警告。
obfs = off

; [v5] http/tls 混淆层使用的 Host header / SNI。默认复用 server 主机名。
obfs-host = bing.com

; [both] 在多个 SOCKS5 请求间复用上游 TCP（snell 的 CommandConnectV2）。
; 默认 false。短 HTTP 请求建议启用。
reuse = true

; [both] 出站拨号启用 TCP Fast Open。默认 false。仅 Linux —— 内核 sysctl
; 要求见服务端 `tfo` 说明。
tfo = false

; [both] 本地 SOCKS5 监听的用户名/密码认证（RFC 1929）。两项都留空（默认）时监听不需要
; 认证 —— 绑定在 127.0.0.1 时没问题。两项都设置则要求凭据；只要 `listen` 不是回环地址，
; 或经 NAT 端口转发可达，就应该设置。只设其中一项属于配置错误。凭据以常量时间比较；密码就是
; 普通的共享密钥（不解析 `@` 后缀等任何带内语法）。SOCKS5 本身不认证 UDP 数据报，因此 UDP
; ASSOCIATE 的中继只绑定在客户端连到监听时用的地址上，并且只服务该客户端的源地址。
username =
password =
```

### 运行

```sh
./snell-client -c snell-client.conf            # info 级别日志
./snell-client -c snell-client.conf -v         # debug 级别日志
./snell-client -c snell-client.conf --mode unshaped   # 覆盖配置文件里的 `mode`
```

版本（`v4` / `v5` / `v6`）和 `mode` 通常写在配置文件里；`--mode` 是可选的覆盖项。
两者都必须与服务端一致 —— 见 [协议版本](#协议版本)。

### 端到端冒烟测试示例

```sh
# 另开一个终端，并确保 snell-client 正在 127.0.0.1:1080 上运行：
curl -sS --socks5-hostname 127.0.0.1:1080 https://www.cloudflare.com/cdn-cgi/trace
# 预期响应正文中的 `ip=` 行会显示 snell-server 的出口 IP。
```

## 将 OpenSnell 服务端与 Surge 配合使用（推荐用于 QUIC/HTTP-3）

在 Surge 配置中，将该服务端添加为 snell 代理，设置 `version=5`，
并关闭 Surge 针对每条连接的 QUIC 阻断：

```ini
[Proxy]
my-snell = snell, your-server.example.com, 2333, psk=your-shared-secret, version=5, tfo=true, block-quic=off
```

当 Surge 通过 `my-snell` 分发 HTTP/3 连接时，它会把最初 1 到 2 个
QUIC Initial 数据包包裹在 snell 信封里。该信封包含目标 SNI/host，
因此这些信息不会在线路上明文暴露。之后的其余数据包会以原始 QUIC
形式转发，由 `snell-server` 的 `ServeQUIC` 循环处理。

## 协议说明

### TCP 帧布局（v4 / v5）

- **密钥派生**：`argon2id(psk_utf8, salt, t=3, m=8 KiB, p=1)` →
  32 字节；前 16 字节作为 AES-128-GCM 密钥。
- 每个方向都有一个 16 字节随机 salt，在第一帧之前发送一次。
- 每帧包含一个 7 字节明文头
  `[type=4, 0, 0, padLen_be, payloadLen_be]`，该头会被 AEAD 密封
  （nonce=N），随后是 `padLen` 字节 padding，以及被 AEAD 密封的 payload
  （nonce=N+1）。nonce 计数器是一个 12 字节小端递增值。
- padding 区域中偶数索引处的字节会与 payload 密文开头的字节交换
  （见 `swapPadding`），因此原始 padding 字节不会在线路上连续出现。
- 每条流的第一帧都会额外携带一段 `0x100..0x1FF` 字节的 padding，
  其长度会被选择到让 salt+padding+ciphertext 的整体 0/1 比例落在
  “自然”的范围内；后续帧会将最大 payload 从较小的初始值逐步提高到
  `MaxPayloadLength`，并在空闲 30 秒后重置。这就是 v5 的
  **Dynamic Record Sizing** 优化。

### QUIC 信封布局（仅 v5，客户端 → 服务端，一条流的第一个数据包）

```
[salt(16B random)]
[AEAD-Seal(K, nonce=0, [0x04, 0, 0, padLen_be, payloadLen_be]) || 16B tag]
[padding(padLen)]
[AEAD-Seal(K, nonce=1, request_header || inner_QUIC_packet) || 16B tag]

request_header = [0x01, 0x01, 0x00, hostlen, host, port_be]
K              = Argon2id(psk_utf8, salt, 3, 8 KiB, 1, 32)[:16]
AEAD           = AES-128-GCM
```

服务端解码第一个信封并记录 `(client_src, upstream)` 映射后，两个方向上的
后续 UDP 数据包都会以**原始 QUIC**形式转发，不再附加任何 snell 帧封装。

该格式是通过抓取 Surge 客户端产生的真实 HTTP/3 流量，并使用配置中的 PSK
解密后，与官方 Surge `snell-server v5.0.1` 对照逆向得到的。详见
`components/snell/quic.go` 和 `components/snell/quic_test.go`；单元测试中
包含一个真实抓取到的 1359 字节信封作为 fixture。

## 性能

我们在两台同机房 Linux 主机上，将 OpenSnell 与官方 `snell-server v5.0.1`
（也就是 Surge 客户端背后的那份闭源二进制）做了基准对比：其中一台主机在
不同端口上**同时**运行两个服务端，让两边共用同一条上游链路、同一套内核和
同一份 CDN 冷却状态；另一台主机运行两个 snell-client 实例，分别指向这两个
服务端。所有流量都通过 SOCKS5，经 `curl --socks5-hostname` 访问同一个上游 URL。

### 测试方法

测试分三组依次进行（从不同时运行）。每个被测对象之间都会停顿几秒，避免上游
CDN 对其中一方限速：

1. **延迟** — 对一个极小端点连续请求 50 次
   （`cloudflare.com/cdn-cgi/trace`，响应约 200 B）。通过 `curl -w`
   测量 `time_connect`、TTFB 和总耗时。
2. **并发吞吐** — 以 N = 2、4、8 路并行下载一个 10 MB 文件。聚合 MB/s =
   总字节数 ÷ 墙钟时间。
3. **抓包分析** — 每个变体各下载一次 10 MB 文件，同时在服务端侧运行
   `tcpdump`，统计满载 TCP segment 与空 ACK 的数量。

### 官方二进制实际是什么

我们反汇编了官方 `snell-server-v5.0.1-linux-amd64`（1.2 MB，静态链接，
section headers 已剥离）。字符串分析显示它由 **GCC** 构建，链接了
**libuv**（curl 与 Node.js 使用的同一套异步 I/O 库），并使用 **OpenSSL**
的 AES-NI GCM 实现（其中可以看到特征字符串 `GCM module for x86_64`）。
简而言之，它是 **C/C++ + libuv + OpenSSL**。这一点很重要，因为 libuv
会把整个代理运行在单个 event-loop 线程上：没有按连接分配的 goroutine，
没有 GMP 调度，也没有 GC。

### 初次结果（OpenSnell v1.0.1）

| 指标                                         | OpenSnell v1.0.1 | 官方 v5.0.1   | Δ           |
| -------------------------------------------- | ---------------: | ------------: | ----------- |
| TTFB 中位数                                  |       噪声范围内 |    噪声范围内 | ~0          |
| 单流吞吐                                    |             持平 |          持平 | ~0          |
| **N = 8 并发吞吐**                           |    **6.49 MB/s** | **8.46 MB/s** | **−30 %**   |
| 一次 10 MB 传输中的空 ACK 数                 |             1444 |          1084 | **+33 %**   |

单流吞吐和延迟已经与官方服务端基本一致，差距主要集中在并发吞吐上。

### 根因

`v4Reader.readFrame()` 反序列化每个 snell 帧时会进行**两次独立的
`io.ReadFull` 调用**：一次读取 23 字节的 AEAD 帧头，一次读取 padding +
payload + tag。而底层 `net.Conn` 当时是直接读取，没有用户态缓冲。按典型
帧大小约 1.5 KB 计算，一次 10 MB 传输会经过约 7300 个帧，因此每个方向需要
大约 **14000 次 `recv()` 系统调用**。

由此带来两个结果：

1. **空 ACK 增多。** Linux 在应用层大块排空接收缓冲区时会延迟 ACK，
   但如果应用层不断进行小读，内核就会更积极地发送 ACK。每帧两个 syscall
   意味着大量小读，也就破坏了 delayed-ACK，导致线路上的空 ACK 比 C 参考实现
   多约 33%。
2. **并发吞吐下降。** 每条 snell 连接会运行两个 goroutine（每个方向一个）。
   N = 8 个并发 SOCKS5 会话意味着 16 个 goroutine，它们都在执行大量小 syscall，
   并通过 Go runtime 调度切换。libuv 没有这部分开销；它的单个 epoll 驱动线程
   可以以满速吸收新的 TCP 数据。

### 修复

只改一行：

```go
// components/snell/v4.go — initReader()
c.r = &v4Reader{Reader: bufio.NewReaderSize(c.Conn, 64*1024), aead: aead}
```

64 KB 的读缓冲可以让一次 `recv()` 把约 40 个最大尺寸的 snell 帧拉入用户态，
使读取路径上的系统调用数量大约减少 **90 倍**。这个改动对线路格式完全透明：
v4 帧解析器看到的仍是同一条字节流，只是这些字节通过更少的系统调用送达。

### OpenSnell v1.0.2 之后

| 指标                                         | OpenSnell v1.0.2 | 官方 v5.0.1    | Δ           |
| -------------------------------------------- | ---------------: | -------------: | ----------- |
| TTFB 中位数                                  |          17.9 ms |        17.1 ms | +4.7 %      |
| TTFB p95                                     |          25.4 ms |        24.5 ms | +3.7 %      |
| N = 2 吞吐                                   |      43.48 MB/s  |    44.44 MB/s  | −2.2 %      |
| **N = 8 吞吐**                               |   **47.34 MB/s** | **48.19 MB/s** | **−1.8 %**  |
| 一次 10 MB 传输中的空 ACK 数                 |             2596 |           2343 | **+10.8 %** |

并发吞吐差距从 **−30 %** 收敛到 **−1.8 %**，空 ACK 超出量也从 **+33 %**
降到 **+10.8 %**。剩余约 11% 的 ACK 差异和约 2% 的吞吐差异，很可能来自
Go runtime 相对手写 C event loop 的额外开销，并且已经低于真实工作负载中的
可感知噪声。

### 结论

在 Surge 已公开的 snell v5 线路协议上，OpenSnell 的 `snell-server` 在并发
场景下可以达到官方 C 参考实现**约 98% 的性能**，延迟表现则**几乎不可区分**。
这次 bufio 修复在 `components/snell/v4.go` 中只有 `+9/−1` 行；它也说明，
缩小与原生 C/libuv 实现之间的差距时，最值得剖析的往往是读取路径，而不只是
应用层逻辑。

### v6：结论反转

Snell v6 引入了一层**强制的、非常吃 CPU 的逐帧整形**（一段 BLAKE2b padding
keystream——一个 ~700 B 的 pad 要算约 22 次哈希——外加 padding↔密文交织，
再叠加 AES-GCM）。为了量出这层整形的代价，我们在同样两台同机房主机上
（RTT 1.2 ms）**把 v5 和 v6 并排重测**：一台主机同时跑全部四个 server（官方
和 OpenSnell，各自的 v5 与 v6），另一台跑 OpenSnell client 分别指向它们，
经 SOCKS5 下载一个本地 10 MB 文件。3 轮，每轮 8/8 全部下完。

| 并发吞吐              | v5 官方 | v5 OpenSnell | v6 官方 | v6 OpenSnell |
| -------------------- | ------: | -----------: | ------: | -----------: |
| N = 2                | 48.4 MB/s | 47.5 MB/s | 25.4 MB/s | 46.8 MB/s |
| N = 4                | 49.4 MB/s | 49.2 MB/s | 27.1 MB/s | 51.2 MB/s |
| **N = 8**            | **50.5 MB/s** | **50.9 MB/s** | **27.1 MB/s** | **49.5 MB/s** |
| 延迟中位数（小请求） | 3.76 ms | 4.17 ms | 3.15 ms | 2.93 ms |

**在 v5 下，四个数字全都压在同一条 ~50 MB/s 的天花板上**——v5 没有整形，
两边都被链路限速，完全一致。真正把它们拉开的是开启 v6：官方 `snell-v6`
（**v6.0.0b1**）**把一个核打满到 100%**（它是单线程 libuv，此时 CPU 卡在
整形上），吞吐**腰斩到 ~27 MB/s**，N = 2/4/8 一律如此。OpenSnell 的 Go
server 把连接铺到所有核上，**吸收掉同样的整形开销，仍然顶在 v5 的
~50 MB/s 天花板上**。单流延迟受 RTT 主导（~3–4 ms），四者之间无法区分。
（Beta 2 修复的正是这个单核瓶颈——见下文。）

**注意：** 这是**多核**下的结果，v6 这次的优势完全来自 Go 调度把更重的逐帧
加密铺到多个核上。单核主机上两边都会卡在同一个核上，官方手写 C 大概率又会
反超——所以这应理解为「OpenSnell 把 v6 整形扩展到了多核」，而不是
「OpenSnell 每核的加密更快」。

OpenSnell 发出的是与官方**逐字节一致**的 v6 padding（长度、确定性 keystream
内容、以及块/周期交织，全部从 PSK 闭式推导——见 `docs/snell-v6-wire.md` 和
`components/snell/v6_shape.go`），因此其线缆与官方服务端不可区分，并能被未经
修改的 `snell-server v6.0.0b1` 接受。

### v6.0.0b2：官方服务端修复了单核瓶颈

Beta 2（2026 年 6 月）正好解决了上面 b1 的问题。对二进制的逆向（见
`docs/snell-v6b2-derivation.md`）显示有三处改动，且都**不触及** v4/v5 的
**内层**协议与 AES-128-GCM / Argon2id 加密：

1. **静态链接**——b1 动态依赖 `libsodium`、OpenSSL `libcrypto`、`libuv`、
   `c-ares`（就是那些"额外依赖"）；b2 把它们全部打进二进制（137 KB → 2.8 MB），
   开箱即跑。
2. **profile 的 PRF 从 keyed-BLAKE2b 换成了快速整数哈希**（wyhash + splitmix64）
   ——干掉了 b1 每帧 BLAKE2b 的成本中心。
3. **多核**——libuv 1.33 → 1.48（io_uring），多个事件循环 worker 用
   `SO_REUSEPORT` 绑定并按核分布。

**⚠️ b2 与 b1 线格式不兼容**——换了 PRF 后，每个由 PSK 推导出来的值都变了。
b2 线路正是 `--v6` / `version = v6` 现在所说的（b3 与它逐字节相同，只是加了
`mode`），因此 b1 和显式的 b2 选择器都不再由二进制暴露（其派生代码保留供
参考/测试，见 [协议版本](#协议版本)）。已对未修改的 `snell-server v6.0.0b2`
端到端验证（200 KB echo 经它逐字节往返一致）。

在两台同机房主机上对全部五个服务端做了测速（server = 4 核，client = 2 核，
~3 ms RTT），由 OpenSnell 客户端分别驱动。

**真实场景（受网络限速 ~52 MB/s），N = 8 并发：**

|          | v5 官方 | **b1** 官方 | **b2** 官方 | v5 OpenSnell | v6 OpenSnell (b2) |
| -------- | ------: | ----------: | ----------: | -----------: | ----------------: |
| 吞吐     | 52.6 MB/s | **29.8 MB/s** |   51.0 MB/s |    52.6 MB/s |          50.9 MB/s |
| 服务端 CPU | 6 %   | **62 %（单核）** |       10 % |       18 %   |        **9 %**     |
| 峰值 RSS  |   10 MB |        17 MB |        11 MB |       15 MB  |            13 MB  |

b1 是唯一一个达不到 ~52 MB/s 链路天花板的——它在 ~30 MB/s 就把一个核烧满了。
b2 以 **~10% CPU** 顶到天花板，OpenSnell 的 v6 服务端现在与之持平，只用 **9%**
（在零分配热路径重构之前是 22%）。

**本机压测（去掉网络上限，服务端绑定 2 核，单个 client 核驱动）：**

|          | **b1** 官方 | **b2** 官方 | v6 OpenSnell (b2) | v5 官方 |
| -------- | ----------: | ----------: | ----------------: | ------: |
| 吞吐     | **~48 MB/s** |   ~465 MB/s |          ~560 MB/s | ~530 MB/s |
| 服务端 CPU | **~99%（单核）** |     ~90 % |            ~80 %  |    ~50 % |
| 峰值 RSS  |       15 MB |       13 MB |             14 MB |    12 MB |

吞吐在这里**受 client 限制**（单个 client 核先饱和，所以 b2 / v6 / v5 都顶到同一个
测试台天花板），有意义的单服务端指标是**服务端 CPU**。b1 例外——它单核饱和在
~48 MB/s，给再多核也到不了天花板。

**核心结论：** 靠**零分配热路径**，OpenSnell 的服务端现在在吞吐和 CPU 上都追平官方
b2。帧的 writer/reader 在一个复用的每连接 buffer 里就地完成 AEAD seal/open，一个
16 KB 帧不再被"先分配再拷贝两遍"——稳态每帧分配从约 7 次降到 **0**。背靠背实测，
这把 OpenSnell 服务端从（旧版本）**~128% 单核 + 25 MB RSS** 降到 **~80% + 14 MB**，
同等吞吐下每字节 CPU 大致减半，与手写 C 的 b2 持平。官方 v5 最省（~50%），因为它
完全没有逐帧整形层。延迟受 RTT 主导（~3 ms），五者一致。

对 b2，OpenSnell 也逆向并发送官方 padding——小帧和大帧全部逐字节精确。盐散布、
header-AAD 尺寸、三种 swap 模式（含 mode 2 的按轮 keyed 相位）、write-target 分桶
策略（含 mode 2 的逐帧抖动）以及 padding 长度的封顶值，全部逐字节一致：在覆盖所有
swap-mode 与 write-mode 的 24 个 PSK 上，我们对每一帧预测的 padLen 都与官方服务端
实际发出的 padLen 完全相同（692/692），且 24 个 PSK 都能完整 HTTP 互通。OpenSnell
的 b2 流量在线路上与官方服务端字节级不可区分。详见 `docs/snell-v6b2-derivation.md`。

### v6.0.0b3：`mode` 选择器（不改线路 / 加密）

Beta 3（2026 年 6 月）**没有**改动 b2 的加密或整形 —— 它的 `default` 模式与 b2
逐字节一致（已实测验证：我方 b2-profile 客户端无需改动即可与 b3 `default`
服务端互通，且握手包在线路上与 b2 大小相同）。b3 的贡献是 `mode` 开关，让你在
混淆与吞吐之间权衡：

- `default` —— 完整整形线路（== b2）。抗 GFW；常规选择。
- `unshaped` —— 去掉盐散布、header-AAD 与 padding/交换，只剩纯 AES-128-GCM 帧。
  Surge 文档称其**快约 10%**；“加密流量看起来完全随机”。
- `unsafe-raw` —— 完全去掉加密（明文按长度分帧）。仅用于本就安全的网络。

两个新模式都已逆向，并在全部三种模式下对官方 `snell-server v6.0.0b3` 实测验证。
每个 mode 的逐字节线路规格见 `docs/snell-v6b3-mode.md`。

### v6.0.0b4：纯二进制改动，线路与 b3 完全相同

Beta 4（2026 年 6 月）是一次**纯二进制**发布 —— 它的 changelog 只有三条，没有
一条触及线路：修复 UDP 转发（服务端内部健壮性）、刷新依赖库、移除 **UPX** 自解压
壳（因此 b4 以非压缩形态发布，约 2.85 MB，而 b3 是 UPX 压缩的约 1.25 MB —— 对日后
逆向反而是好事）。加密、帧结构与流量整形相对 b2/b3 没有任何变化。

已对官方 b4 服务端实测确认：我方 v6 客户端无需任何改动即可互通 —— 24 个 PSK 的
TCP 300 KB 多帧回环（24/24），以及 UDP-over-TCP，其中 b4 在线路上可观测的 UDP
行为与 b2 逐字节一致（同样约 7180 字节的代理数据报上限，超出后处理也一致）。因此
所谓的 UDP 转发"修复"没有给 OpenSnell 带来任何需要适配的变化。

### v6.0.0rc / rc2：bug 修复与更清晰的报错（不改线路 / 加密）

两个候选版都逐字节保持 b2 线路。我们直接静态分析官方 Linux 二进制（自 b4 起以非压缩
形态发布）加以确认：所有具辨识度的 b2-profile 常量 —— 24 字节 BLAKE2b 种子前缀
（`8d41a7…77ac`）、七个族常量、wyhash/splitmix PRF 魔数 —— 在 `rc`（2026-07-21）与
`rc2`（2026-08-07）中逐字节一致；整个 `rc → rc2` 字符串表差异只有构建日期与新增的
IPv4/IPv6 禁用报错字符串。

- **rc** 修复了一个服务端内部 bug：*UDP 转发刚开始时头几个包可能被截断*。OpenSnell
  的 UDP 中继每个数据报读取一个完整 snell 帧到 max-payload 大小的缓冲区，因此从不
  存在这种截断，无需改动。已通过官方 rc2 服务端的实时 DNS-over-UDP 往返验证（本机
  回环与跨主机）。
- **rc2** 在客户端 CONNECT（或发送 UDP 数据报）到被 `dns-ip-preference` **禁用族的
  IP 字面量目标**时，返回清晰的拒绝报错。`ipv4-only` 下 IPv6 字面量会被以 `IPv6
  target is disabled by server configuration` 拒绝；`ipv6-only` 下 IPv4 字面量得到
  对称的报错 —— 不再是之前那种晦涩的拨号失败。OpenSnell 服务端现在同样如此
  （`components/snell/server.go`），并已对官方 rc2 服务端实测对齐（官方日志
  `IPv6 target …:80 rejected: IPv6 is disabled by server configuration`，我方日志等价
  且返回同样的客户端报错字符串）。

已对官方 `snell-server v6.0.0rc2` 实测互通：我方 v6 客户端可通过它完成真实的 HTTPS
与 UDP-over-TCP 请求（本机回环与跨主机），我方服务端也复现了 rc2 的禁用族拒绝行为。
`--v6` / `version = v6` 在正式版发布前报告 `v6.0.0rc2`。

### v6.0.0：正式版（rc2 原样转正）

正式版 **v6.0.0** 的下载包（`snell-server-v6.0.0-*.zip`）与 rc2 二进制逐字节相同
（sha256 一致，均为 *2026-08-07* 构建），因此线路以及上面 rc2 的行为全部沿用。已对它在
三种 `mode` 下重新实测：TCP（每种模式 16 个 PSK，600 KB 多帧下载，开/关 reuse 都测）、
UDP-over-TCP，以及服务端每一帧的 padding 长度（1325/1325 与我们的模型一致）。另外还跨
公网复测过（西雅图服务端 ↔ 洛杉矶客户端，每种模式 20 MB 下行 / 3 MB 上行加 UDP）。

该二进制有两项配置行为是 rc2 对齐时没覆盖到的，OpenSnell 现已对齐：

- **多地址 `listen`**：`listen = 0.0.0.0:7177,[::]:7177` 会绑定逗号分隔的每个地址。
  配置多个地址时，IPv4 与 IPv6 字面量各自只绑定自己的协议族，因此 `0.0.0.0` 和
  `[::]` 可以用同一个端口。
- **PSK 长度**：在 v6 线路上，`psk` 短于 12 或长于 255 字节时服务端拒绝启动，与官方
  一致。v5 不受影响。

`--v6` / `version = v6` 现在报告 `v6.0.0`。

### v6.0.0：互通性加固（与官方二进制的差分审计）

后续又做了一次差分审计——把 OpenSnell 和官方 `snell-server v6.0.0` 并排运行，用逐帧
客户端和真实的 Surge v6 客户端对打——发现并修复了下列行为，使 OpenSnell 与官方二进制
一致：

- **带 padding 的半关闭（`default` 模式）**。官方服务端和 Surge 客户端都会给零块半关闭
  帧加 padding：`[header-AAD][加密头 padLen=N, payLen=0][N 字节 padding]`，没有加密负载，
  只有头消耗一个 nonce。OpenSnell 的读取端此前会拒绝带 padding 的零块，这**静默破坏了
  reuse**：OpenSnell 客户端对官方服务端其实从未真正复用连接，而 OpenSnell 服务端在第一个
  请求后就断开 Surge 的 `reuse=true` 连接（"Read stream EOF"）。现在读取端会消费这段
  padding，写入端也会**发出**它。它的长度用的是去掉负载 tag 的数据帧整形模型，在抓到的大多数
  半关闭帧上与官方 `padLen` 一致；小的半关闭帧仍可能不同（与数据帧模型在小帧上的缺口相同）。
  互通不依赖它。`unshaped` / `unsafe-raw` 的半关闭帧仍然不带 padding。
  **两端需要一起升级**：这次改动之前的 OpenSnell 会拒收带 padding 的半关闭帧（"snell v6 zero
  chunk with padding"），所以旧版 OpenSnell 客户端连新版 OpenSnell 服务端（或反过来）时，每次
  半关闭都会报错，reuse 也会失效。官方服务端和 Surge 客户端不受影响。
- **客户端 reuse 真正生效**。SOCKS 中继会把每个响应读到 EOF，这一步已经消费了服务端的零块。
  连接池里的连接在 `Close` 时却还在等*第二个*零块，500 ms 超时后直接丢弃连接，所以
  `reuse = true` 其实从未复用过，每个请求还平白多了 500 ms。现在会记住零块已经出现过。v6 下连接池
  也不再把一条连接限制为两次会话（这个上限来自 v5.0.1 服务端）：官方 v6.0.0 服务端在同一条连接
  上连续服务了 5/5 次会话，帧序号和 chunk 斜坡跨会话延续，与 OpenSnell 完全一致。
- **空闲超时**。未能完成有效请求的连接会在 10 秒后被丢弃，与官方服务端的空闲握手关闭一致
  （此前这类连接会被无限期挂住）。reuse 连接在两次会话之间空闲超过 3 分钟会被丢弃，这是官方
  服务端的取值（实测 180 秒）。
- **`dns-ip-preference` 别名**。按官方拼写接受 `first-result`、`ipv4-preferred`、
  `ipv6-preferred`、`only-ipv4`、`only-ipv6`（此前会被静默当作 `default`）。
- **上游错误码**。失败时回报官方的紧凑错误码和简短消息，而不是原始 errno 和 Go 冗长的报错
  文本（均与官方二进制实机对照过）：`6` 连接被拒，`5` 连接超时，`100` DNS Failed，`1` 通用及
  被禁用族。上游接受连接后一个字节都没发就关闭时，正常关闭回 `255` "end of file"（reuse 会话上是 `101`
  "Remote EOF"），RST 回 `4` "connection reset by peer"（此前会被当作已建立但为空的隧道）。
- **上游连接超时**。不再有应用层的连接超时（原来是 5 秒并回 `1`）：和官方一样，黑洞目标会等内核
  放弃（Linux 上 SYN 重试约 130 秒）后回 `5`。仍可通过 `ServerConfig.DialTimeout` 显式设置。
- **分帧大小（已解决）**。流式写入端完整复现官方 v6.0.0 的 `chunk-*` 策略：`chunk-initial`
  斜坡起点、每帧 `chunk-step` 递增并钳制在 `chunk-max`、第 0 帧的 `chunk-first` 钳制、模式 1
  的 `chunk-bucket` 选桶、模式 2 的抖动，一次被切成两帧及以上的写入结束后斜坡额外前进一步，以及零块本身也让斜坡前进一步。
  服务端读上游的批大小也与官方一致，为 256 KiB。与官方服务端做实机差分，所有受控写入序列在
  `(payLen, padLen)` 上逐帧一致。详见 `docs/snell-v6-wire.md`。

仍保留一处有意的差异：只配一个地址时，`listen = 0.0.0.0:<port>` 保持 Go 的双栈绑定，而官方
只绑 IPv4。绑定的地址族在线路上看不到，收窄它会让现有部署升级后静默丢掉 IPv6 客户端。

`--license` 会打印 GPLv3 声明。`--wizard` 和 `--systemd` socket activation 故意未实现
（随附的 `install.sh` 负责生成配置，附带的 systemd 单元用 `Type=simple`）。独立的 `PING`
命令会回一个 pong（官方会直接关闭连接）；这个回复无害，且更兼容 mihomo 式的健康检查。

## 与真实 Surge `snell-server` 的互通性

已针对 `snell-server v5.0.1 (Nov 19 2025)` 完成测试：

| 路径                                      | 结果                                             |
| ----------------------------------------- | ------------------------------------------------ |
| 我方客户端 → 真实服务端，TCP              | ✅ 10/10                                         |
| 我方客户端 → 真实服务端，UDP-over-TCP     | ✅ DNS 往返成功                                  |
| 我方客户端 → 真实服务端，复用             | ✅ 30 次串行 + 20 次并发                         |
| 我方服务端，QUIC 模式，真实 Surge 信封    | ✅ 基于真实抓包的单元测试通过                    |
| HTTP/3 → 我方服务端 → Cloudflare          | ✅ 5/5（`ip=` 回显我方服务端，`sni=plaintext`） |

## 参考资料

- [MetaCubeX/mihomo#2816](https://github.com/MetaCubeX/mihomo/pull/2816) —
  较早的 Snell v5 逆向提案，后来因 #2817 而关闭；其中对 AEAD 帧布局和
  padding 交错算法的描述，是本实现的起点。
- [MetaCubeX/mihomo#2817](https://github.com/MetaCubeX/mihomo/pull/2817) —
  mihomo 合并的 Snell v4/v5 outbound + inbound 实现；本项目的 TCP 协议层
  移植自该实现，并改造为独立的服务端/客户端，同时移除了 v1/v2/v3 支持。
- [Surge snell release notes](https://kb.nssurge.com/surge-knowledge-base/release-notes/snell) —
  上游按版本发布的功能列表。

## 许可证

GPLv3 — 见 [LICENSE.md](LICENSE.md)。obfs、socks5 和 buffer-pool 的部分代码
来自 open-snell / clash 项目。
