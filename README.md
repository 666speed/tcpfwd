# tcpfwd

Ubuntu 24.04 的 TCP 端口转发工具。用 `zf` 管理多个监听端口和目标 IP。所有端口、所有并发连接共用一份 TLS SNI 白名单和一组带宽上限。两项功能都可单独关闭。

## 一键安装

在运行 systemd 的 Ubuntu 24.04 服务器上执行，支持 amd64 和 arm64。已登录 root 时可省略 `sudo`。需要 `curl` 和访问 GitHub 的网络。

```bash
curl -fsSL https://raw.githubusercontent.com/666speed/tcpfwd/main/install.sh | sudo bash
```

安装器会从 [GitHub Releases](https://github.com/666speed/tcpfwd/releases) 下载对应架构的程序，按脚本内置的 SHA-256 校验，然后启动服务并设置开机自启。服务器无需安装 Go。要先审阅脚本，可以下载后再运行。

```bash
curl -fSL https://raw.githubusercontent.com/666speed/tcpfwd/main/install.sh -o install.sh
less install.sh
sudo bash install.sh
```

安装完成后，在服务器终端输入以下命令即可打开中文菜单。普通用户会通过 sudo 提权。

```bash
zf
```

菜单按终端宽度显示单列或双列，按回车刷新当前上限，输入 `0` 或 `q` 退出。完成操作后按回车即可返回菜单。支持彩色终端，也可以用 `sudo env NO_COLOR=1 zf` 关闭颜色。

![zf 菜单预览，使用示例端口及限速数据](docs/menu.png)

**从 v1.0.0 升级** 只需重新执行安装命令。已有端口、监听地址和白名单会保留，服务重启时连接需重连。请留意，原来只匹配单个域名的 `example.org` 规则现在也会允许该域名的所有层级子域名。

### 首次设置示例

| 提示 | 示例输入 | 效果 |
| --- | --- | --- |
| 监听端口 | `8443,9443` | 同时创建两条规则 |
| 目标 IP | `192.0.2.10` | 文档示例地址，换成实际后端 IP |
| 目标端口 | `443,10443` | 8443 对应 443，9443 对应 10443。只填 `443` 时两条都转到 443 |
| 主域名 | `example.org` | 全局放行主域名和各级子域名。多个主域名用逗号分隔，输入 `-` 关闭过滤 |
| 全局限速 | `80-100` | 在区间内动态调整。填 `90` 使用固定值，填 `0` 不限速 |
| 切换间隔 | `30` | 每个方向的更新周期，单位为秒 |
| 模式 | `each` | 上下行各有独立上限。选 `total` 让两个方向共用一个总上限 |

新建规则默认监听全部 IPv4 接口（`0.0.0.0`），向导从监听端口开始。用 `zf add` 继续添加不同目标 IP。若要只在本机监听或使用 IPv6 监听，请在 JSON 中填写 `127.0.0.1:8443` 或 `[::]:8443`，用 `zf apply 文件路径` 导入。编辑现有规则会保留原监听地址。请在云安全组和主机防火墙中按需放行监听端口。脚本保留原有 BBR、内核参数和防火墙规则。

## 带宽怎么算

上行指客户端发往目标的流量，下行指目标回传给客户端的流量。按转发的 TCP 数据计量，1 Mbps 等于 1,000,000 bit/s。各端口共用上限，增加端口或连接数量不会将额度翻倍。

- **each（默认）** 在 `80-100` 内分别随机选取两个不同的整数。假设上行上限为 86 Mbps、下行为 94 Mbps，全部端口合计最多可同时转发约 86 Mbps 上行和 94 Mbps 下行。默认每个方向每 30 秒切换一次，两方向错开 15 秒。区间仅有两个整数时每周期交换两个值。固定速率模式下，两个方向使用相同的固定上限。
- **total** 上下行共用一个额度。例如总上限为 90 Mbps，只有下行时可全部用于下行。双向同时传输时合计约 90 Mbps。
- **0** 关闭全局限速，所有端口均不限速。

动态切换不重启服务，已有连接同步生效。每个方向的上限可以不同，实际吞吐仍取决于需求、链路、CPU、丢包和采样周期，可能相同或同时为零。程序不生成额外流量。

**如果提供商按服务器网卡统计，建议先选 `total` 并留出余量。** 当客户端和目标共用一张网卡，转发的数据会先接收再发出。两个方向各传 90 Mbps 时，网卡的发送与接收可能各接近 180 Mbps，此外还有协议头、重传和其他进程的流量。服务商的计量办法可能不同，动态限速不能保证免于服务商限速。

## SNI 过滤范围

全局白名单开启后，所有监听端口都必须先收到有效的 TLS ClientHello。域名匹配通过后才连接固定目标，握手原样转发，无需在转发机配置证书。非 TLS、无 SNI、域名不匹配、读取超时或超出检查长度的连接会关闭。普通 TCP 服务请用 `zf sni` 输入 `-`。

- 填写 `example.org` 会放行 `example.org`、`a.example.org`、`a.b.example.org` 等。按完整域名标签匹配，`notexample.org`、`example.org.evil` 均会被拒绝。大小写不敏感，国际化域名用 Punycode。
- 旧式写法 `*.example.org` 仍只匹配一层子域名，不含主域名。单标签规则只精确匹配。请填写实际使用的主域名，避免填写 `co.uk` 等公共后缀。
- [SNI](https://www.rfc-editor.org/rfc/rfc6066.html#section-3) 由客户端声明，不能代替用户认证或来源 IP 访问控制。程序只检查首次握手中可见的域名，不解密业务流量。启用 [ECH](https://www.rfc-editor.org/rfc/rfc9849.html) 时仅可依据外层可见信息判断。
- 同一白名单适用于每个后端，域名不参与选择后端。目标服务看到的 TCP 来源为转发机地址。仅支持 TCP，不转发 UDP 或 QUIC。

## 日常管理

| 命令 | 用途 |
| --- | --- |
| `zf` | 中文菜单，显示规则、服务状态和当前限速 |
| `zf add` / `zf edit` / `zf delete` | 新增、编辑、删除端口映射 |
| `zf sni` / `zf rate` | 修改全局白名单或限速 |
| `zf list` / `zf status` | 查看配置或运行状态，包括当前上限、连接数、累计流量和失败计数 |
| `zf logs` | 最近日志 |
| `zf stop` / `zf start` | 停用并取消开机自启，或启动并启用开机自启 |
| `zf restart` | 检查配置后重启 |
| `zf check 文件路径` / `zf apply 文件路径` | 检查或导入 JSON 配置 |
| `zf version` / `zf uninstall` | 查看版本或卸载程序，卸载保留配置 |

手动修改配置并应用会重启运行中的服务，现有连接需要重连。菜单修改会先校验，若新配置启动失败则尝试恢复原配置。重新执行安装命令会保留原配置并启用服务。配置文件位于 `/etc/tcpfwd/config.json`，仅保存在本机。批量配置时建议复制 [配置示例](config.example.json)，编辑副本后执行 `zf apply 文件路径`。

服务使用 systemd 动态用户，异常退出后自动重启。所有端口合计最多 4096 条活动连接，实际容量取决于主机资源。TLS 预读上限 128 KiB，超时 5 秒，连接目标超时 8 秒，双向空闲约 30 分钟后关闭连接。

## 本地构建与验证

Go 1.22+，仅使用标准库。构建脚本和集成测试还需要 Bash、Python 3、OpenSSL。打包时会更新仓库根目录的 `install.sh` 并在 `dist/` 生成两种架构的程序和校验文件。

```bash
go test -race ./...
go vet ./...
bash packaging/build.sh v1.1.0
bin=dist/tcpfwd-linux-$(dpkg --print-architecture)
python3 tests/integration.py "$bin"
python3 tests/load.py "$bin"
python3 tests/load.py "$bin" --mode total
```

本地安装可执行 `sudo bash install.sh dist`。在干净的 Ubuntu 24.04 测试机上运行 `sudo bash tests/install.sh` 可验证 systemd 启停、菜单操作、配置回滚与卸载，测试会临时安装服务并使用本机回环端口。
