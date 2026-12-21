<h1 align="center">
  <img src="resources/icon.png" width="96" alt=""><br>
  FlowTrace
</h1>

<p align="center">
  <b>看清代理流量去了哪里。</b><br>
  一个 Windows 托盘程序：记下本机 mihomo、sing-box、v2ray / Xray 内核经手的每一份流量，<br>
  按域名、策略组、节点、规则和进程展示，既能看此刻，也能翻看很久以前。
</p>

<p align="center">
  <a href="README.md">English</a> · 简体中文
</p>

<p align="center">
  <img src="docs/images/zh-flow.png" alt="实时流向：域名 → 策略组 → 节点">
</p>

<table>
  <tr>
    <td width="50%"><img src="docs/images/zh-overview.png" alt="总览"></td>
    <td width="50%"><img src="docs/images/zh-treemap.png" alt="排行·树图"></td>
  </tr>
  <tr>
    <td align="center">总览：此刻、今天、本月，以及流量去向</td>
    <td align="center">排行：按策略组、规则、域名、主机名、节点或进程</td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/images/zh-history.png" alt="历史"></td>
    <td width="50%"><img src="docs/images/zh-ranking.png" alt="排行·列表"></td>
  </tr>
  <tr>
    <td align="center">历史：一整年的每一天，逐月汇总</td>
    <td align="center">每个名称的走势、合计和连接数</td>
  </tr>
</table>

## 功能

- 🔌 **不用配置。** 自动发现本机运行的内核：mihomo（Clash.Meta）走命名管道或控制端口，sing-box 走它的 Clash API，v2ray 和 Xray 走 gRPC 统计接口。不改动任何客户端的配置，可以和 Clash Verge Rev、Clash Party、Sparkle 等客户端同时使用。
- 🌊 **实时流向。** 每条连接从域名到策略组再到出口节点，此刻怎么走一目了然，下方列出最忙的连接。一键让流向卡片独占窗口，缩成小面板并置顶。
- 📊 **总览。** 近 5 分钟的速度、今天与昨天同一时刻的对比、本月与上月的对比及月底预估、各出口节点的代理与直连占比、一天中各小时的流量，以及流量去向的树图。
- 🏆 **可以层层展开的排行。** 任选时间范围，按策略组、规则、域名、主机名、节点或进程排行，可用列表、树图或走势查看；点进任意一项看它里面的明细（某个策略组的域名、某个域名的进程……），也可以搜索。
- 🗓️ **长期保存的历史。** 过去一年的流量日历，以及按月、按周、按星期几的汇总。最近 90 天按小时保存，更早的合并为按天，存放在一个小小的 SQLite 文件里，想留多久留多久。
- 🔀 **累计流向。** 今天、近 7 天或近 30 天的桑基图：策略组 → 节点、规则 → 策略组、域名 → 节点、进程 → 节点。
- 🧭 **知道流量怎么出去。** 显示本机用的是系统代理、PAC 脚本还是 TUN 虚拟网卡；发现设了密钥的本地控制接口时，告诉你它的地址。
- 🖥️ **也能读远程内核。** 填入路由器或另一台电脑上内核的控制地址（和密钥）即可接入。
- 🪶 **轻量。** 常驻托盘；关掉窗口后照常记录，并把内存还给系统。
- 🌐 **中文与英文**界面，浅色与深色玻璃外观；Windows 关闭动画效果时自动减少动效。

## 下载

在 **[Releases](https://github.com/paymeloveyou/FlowTrace/releases/latest)** 下载最新的安装包 `flowtrace-setup-<版本>-amd64.exe`。

- 需要 Windows 10 或 11（x64）。
- 安装后 FlowTrace 会出现在托盘区。单击图标打开窗口；右键可以设置开机自启或退出。

## 开始使用

1. 照常启动代理客户端。几秒钟内，侧栏底部就会出现它的名称、内核和版本。
2. 如果没有出现，打开 **设置 → 来源**。这里会显示本机的代理方式；如果某个内核的控制接口设了密钥，这里会给出它的地址，点 **填入地址**，再输入密钥即可。
3. 要接入别处的内核，在 **手动添加** 里选择内核类型，填入控制地址：mihomo 或 sing-box 填外部控制地址（如 `192.168.1.1:9090`），v2ray / Xray 填 gRPC API 地址（如 `127.0.0.1:10085`）。

### 按进程统计

mihomo 只有在 `find-process-mode` 允许时才会报告连接来自哪个程序。打开 **设置 → 按进程统计**，FlowTrace 会在内核运行时把它设为 `always`：只对之后新建的连接生效，内核重载配置后会自动再设一次，关闭时恢复原值，不会改动任何配置文件。sing-box 需要在它自己的配置里开启 `route.find_process`；v2ray 和 Xray 只按出站统计。

### 命令行参数

| 参数 | 作用 |
|---|---|
| `-hidden` | 启动后只显示托盘图标，不打开窗口。 |
| `-quit` | 让正在运行的 FlowTrace 退出。 |
| `-data <目录>` | 把数据库放在指定目录，而不是 `%AppData%\FlowTrace`。 |

## 工作原理

FlowTrace 大约每半秒向每个内核读取一次当前连接，也就是各种面板读取的那份 `/connections` 列表，算出每条连接自上次以来新增的流量，再按小时记到这条连接的域名、主机名、策略组、规则、出口节点和进程名下。v2ray 和 Xray 只报告每个出站的总流量，所以对它们按出站统计。

## 隐私

所有数据都留在你的电脑上。FlowTrace 只和内核的控制接口通信：本机的，或者你手动添加的地址。除此之外不向任何地方发送数据：没有遥测，不检查更新，也不需要账号。数据保存在 `%AppData%\FlowTrace` 下的 `flowtrace.db`（或 `-data` 指定的目录），**设置 → 数据** 里可以看到它的大小并打开所在文件夹。

## 从源码构建

FlowTrace 用 Go 编写，窗口由 [MyGo](https://github.com/egoist/mygo) 的原生 UI 绘制。需要 `go.mod` 里写明的 Go 版本。

```sh
git clone https://github.com/paymeloveyou/FlowTrace.git
cd FlowTrace
go tool mygo dev          # 运行，修改代码后自动重新构建
go tool mygo build        # 生成 build/windows-amd64/FlowTrace.exe 和安装包
go test ./...             # 运行测试，界面测试也是无头运行的
```

不打开界面，直接拿正在运行的内核检验采集器：

```sh
go run ./cmd/flowtrace-collect -db test.db -for 3m
go run ./cmd/flowtrace-collect -kernel sing-box -addr 127.0.0.1:29091 -secret s -for 3m
```

## 致谢

- [Magpie](https://github.com/yetone/magpie)：FlowTrace 的实时流向概念借鉴了其网关分流的思路。
- [MyGo](https://github.com/egoist/mygo)：FlowTrace 所用的框架。
- [Kubai Icons](assets/kubai)：图标，MIT 许可。
- FlowTrace 读取其数据的内核：[mihomo](https://github.com/MetaCubeX/mihomo)、[sing-box](https://github.com/SagerNet/sing-box)、[Xray](https://github.com/XTLS/Xray-core) 和 [v2ray](https://github.com/v2fly/v2ray-core)。

## 许可

FlowTrace 基于 [MIT 许可证](LICENSE) 开源。
