# tcpfwd

Ubuntu 24.04 的 TCP 端口转发工具。用 `zf` 管理多个监听端口和目标 IP。所有端口的所有连接共用一份 TLS SNI 白名单和一个全局带宽上限。两项功能都可单独关闭。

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

进入菜单、切换设置页和按回车返回时会清空当前屏幕，保留终端回滚记录与 Shell 命令历史。结果和报错会一直显示到你返回菜单。按回车刷新当前上限，输入 `0` 或 `q` 退出。菜单自动适应终端宽度。可用 `sudo env NO_COLOR=1 zf` 关闭颜色。非交互执行时不会发送清屏指令。

![zf 菜单预览，使用示例端口及限速数据](docs/menu.png)

### 更新已有安装

**重新执行原安装命令即可更新，无需先卸载。** 安装器保留端口、目标、白名单、限速设置和原有启停状态，在原路径替换程序。校验失败时保留旧文件，若启动失败则尝试恢复。执行结束后清理本次产生的临时文件和回滚副本。

- 已是当前版本且程序、菜单、服务文件与配置一致时，直接跳过下载和重启。
- 从官方 v1.2.0 更新到 v1.2.1 时，若服务文件和配置无需变更，现有转发连接保持运行，输入 `zf` 即可使用新菜单。运行中的进程在下次正常启动时载入新程序。
- 更早的版本会自动迁移到全局合计限速，原来关闭限速的配置继续保持关闭。运行中的服务如需重启，已有连接需要重连。从 v1.0.0 升级时，请留意普通域名规则从 v1.1.0 开始也允许该域名的所有层级子域名。

如果只想替换 `zf` 菜单，已安装官方 v1.2.0 或 v1.2.1 时也可使用以下命令。此操作不修改转发程序、服务或配置，`zf version` 仍显示原程序版本。

```bash
curl -fsSL https://raw.githubusercontent.com/666speed/tcpfwd/v1.2.1/install.sh | sudo bash -s -- --menu-only
```

### 首次设置示例

| 提示 | 示例输入 | 效果 |
| --- | --- | --- |
| 监听端口 | `8443,9443` | 同时创建两条规则 |
| 目标 IP | `192.0.2.10` | 文档示例地址，换成实际后端 IP |
| 目标端口 | `443,10443` | 8443 对应 443，9443 对应 10443。只填 `443` 时两条都转到 443 |
| 主域名 | `example.org` | 全局放行主域名和各级子域名。多个主域名用逗号分隔，输入 `-` 关闭过滤 |
| 全局限速 | `80-100` | 在区间内动态调整。填 `90` 使用固定值，填 `0` 不限速 |
| 切换间隔 | `30` | 全局上限的更新周期，单位为秒 |

新建规则默认监听全部 IPv4 接口（`0.0.0.0`），向导从监听端口开始。用 `zf add` 继续添加不同目标 IP。若要只在本机监听或使用 IPv6 监听，请在 JSON 中填写 `127.0.0.1:8443` 或 `[::]:8443`，用 `zf apply 文件路径` 导入。编辑现有规则会保留原监听地址。请在云安全组和主机防火墙中按需放行监听端口。脚本保留原有 BBR、内核参数和防火墙规则。

## 带宽怎么算

**全局用量 = 所有客户端上传到目标的数据速率 + 所有目标回传给客户端的数据速率。** 同一份数据在转发机上先收后发，程序只计一次。1 Mbps 等于 1,000,000 bit/s。所有端口和连接共用一个额度，单一方向可独享全部额度。

| 客户端上传 | 客户端下载 | 程序合计 | 同一网卡接收 | 同一网卡发送 |
| ---: | ---: | ---: | ---: | ---: |
| 0 Mbps | 200 Mbps | 200 Mbps | 约 200 Mbps | 约 200 Mbps |
| 50 Mbps | 150 Mbps | 200 Mbps | 约 200 Mbps | 约 200 Mbps |
| 100 Mbps | 100 Mbps | 200 Mbps | 约 200 Mbps | 约 200 Mbps |

表中忽略协议开销、重传和其他进程流量。对于同时支持接收 200 Mbps 和发送 200 Mbps 的单网卡转发机，转发 200 Mbps 业务数据就会占用两个方向各约 200 Mbps，无需填 400。为协议开销和其他业务留出余量，可以从 `160-190` 开始。如果服务商限制的是网卡收发相加共 200 Mbps，可从 `80-95` 开始。

用 `zf rate` 输入区间（默认 `80-100`），程序每隔指定秒数在区间内随机换一个整数上限。自动切换对已有连接生效，无需重启。也可输入固定值或用 `0` 关闭限速。实际流量由需求和线路决定。程序不生成额外流量，也无法保证服务商不会限速。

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

手动修改配置并应用会重启运行中的服务，现有连接需要重连。菜单修改会先校验，若新配置启动失败则尝试恢复原配置。配置文件位于 `/etc/tcpfwd/config.json`，仅保存在本机。批量配置时建议复制 [配置示例](config.example.json)，编辑副本后执行 `zf apply 文件路径`。

服务使用 systemd 动态用户，异常退出后自动重启。所有端口合计最多 4096 条活动连接，实际容量取决于主机资源。TLS 预读上限 128 KiB，超时 5 秒，连接目标超时 8 秒，双向空闲约 30 分钟后关闭连接。

## 本地构建与验证

Go 1.22+，仅使用标准库。构建脚本和集成测试还需要 Bash、Python 3、OpenSSL。打包时会更新仓库根目录的 `install.sh` 并在 `dist/` 生成两种架构的程序和校验文件。

```bash
go test -race ./...
go vet ./...
bash packaging/build.sh v1.2.1
bin=dist/tcpfwd-linux-$(dpkg --print-architecture)
python3 tests/integration.py "$bin"
python3 tests/load.py "$bin"
python3 tests/share.py "$bin"
```

本地安装可执行 `sudo bash install.sh dist`。在干净的 Ubuntu 24.04 测试机上运行 `sudo bash tests/install.sh` 可验证 systemd 启停、菜单操作、配置回滚与卸载，测试会临时安装服务并使用本机回环端口。
