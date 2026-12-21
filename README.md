<h1 align="center">
  <img src="resources/icon.png" width="96" alt=""><br>
  FlowTrace
</h1>

<p align="center">
  <b>See where your proxy traffic goes.</b><br>
  A Windows tray app that keeps a ledger of what the mihomo, sing-box and v2ray / Xray kernels on your computer carry,<br>
  and shows it by domain, policy group, node, rule and process: live, and for as long as you keep it.
</p>

<p align="center">
  English · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src="docs/images/en-flow.png" alt="The live flow: domains to policy groups to nodes, as it happens">
</p>

<table>
  <tr>
    <td width="50%"><img src="docs/images/en-overview.png" alt="Overview"></td>
    <td width="50%"><img src="docs/images/en-treemap.png" alt="Ranking as a treemap"></td>
  </tr>
  <tr>
    <td align="center">Overview: now, today, this month, and where it went</td>
    <td align="center">Ranking: by group, rule, domain, host, node or process</td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/images/en-history.png" alt="History"></td>
    <td width="50%"><img src="docs/images/en-ranking.png" alt="Ranking as a list"></td>
  </tr>
  <tr>
    <td align="center">History: a year of days, month by month</td>
    <td align="center">Every name with its trend, totals and connections</td>
  </tr>
</table>

## Features

- 🔌 **Nothing to configure.** FlowTrace finds the kernels running on this computer by itself: mihomo (Clash.Meta) over its named pipe or controller port, sing-box through its Clash API, v2ray and Xray through their gRPC stats API. No client's config is touched, and it works beside clients such as Clash Verge Rev, Clash Party and Sparkle.
- 🌊 **Live flow.** Every connection as it moves, from domain to policy group to exit node, with the busiest connections underneath. Give the flow the whole window with one click, shrink it to a small panel and keep it on top.
- 📊 **Overview at a glance.** Speed over the last five minutes, today against yesterday at the same hour, this month against last with a projection to month end, the proxy / direct split by exit node, traffic by hour of the day, and a treemap of where it went.
- 🏆 **Ranking you can drill into.** Rank by group, rule, domain, host, node or process over any range, as a list, a treemap or small trends; open a name to see what is inside it (a group's domains, a domain's processes…), and search.
- 🗓️ **History that keeps.** A calendar of the past year, and totals by month, by week and by weekday. Traffic is kept by the hour for 90 days and by the day after that, in a small SQLite file, for as long as you like.
- 🔀 **Flow over time.** A Sankey of the traffic of today, the last 7 or the last 30 days: group → node, rule → group, domain → node or process → node.
- 🧭 **Knows how your traffic leaves.** Tells whether this computer uses the system proxy, a PAC script or a TUN adapter, and when a local controller wants a secret, where it is.
- 🖥️ **Remote kernels too.** Add a kernel on a router or another computer by its controller address (and secret).
- 🪶 **Light.** It lives in the notification area. With the window closed it keeps recording, and gives its memory back.
- 🌐 **Chinese and English**, light and dark glass, and less motion when Windows asks for it.

## Download

Get the latest installer, `flowtrace-setup-<version>-amd64.exe`, from **[Releases](https://github.com/paymeloveyou/FlowTrace/releases/latest)**.

- Windows 10 or 11, x64.
- Run it and FlowTrace sits in the notification area. Click the icon to open the window; right-click it to open at login or quit.

## Getting started

1. Start your proxy client as usual. Within a few seconds FlowTrace shows it at the bottom of the sidebar, with the kernel and its version.
2. If nothing shows, open **Settings → Source**. It tells you how this computer reaches its proxy, and, for a kernel whose controller wants a secret, its address: click **Fill in address** and type the secret.
3. For a kernel elsewhere, choose its type under **Add manually** and enter its controller address: the external controller of mihomo or sing-box (`192.168.1.1:9090`), or the gRPC API of v2ray / Xray (`127.0.0.1:10085`).

### Counting by process

mihomo reports which program opened a connection only while its `find-process-mode` allows it. Turn on **Settings → Count by process** and FlowTrace sets it to `always` on the running kernel. This applies to new connections, is set again when the kernel reloads its config, and goes back to what it was when you turn it off. No config file is changed. sing-box reports processes when its own config turns on `route.find_process`; v2ray and Xray report traffic by outbound only.

### Command line

| Flag | What it does |
|---|---|
| `-hidden` | Start in the notification area without opening the window. |
| `-quit` | Ask the FlowTrace that is running to quit. |
| `-data <dir>` | Keep the database in another directory instead of `%AppData%\FlowTrace`. |

## How it works

FlowTrace asks each kernel for its open connections about twice a second, the same `/connections` list the dashboards read, and counts what each connection carried since the last time. It files those bytes under the connection's domain, host, policy group, rule, exit node and process, by the hour. A v2ray or Xray kernel tells only how much each outbound carried, so for those FlowTrace counts by outbound.

## Privacy

Everything stays on your computer. FlowTrace talks only to the kernels' controllers, on this computer or at the addresses you add. It sends nothing anywhere else: no telemetry, no update checks, no accounts. The ledger is `flowtrace.db` in `%AppData%\FlowTrace` (or the `-data` directory); **Settings → Data** shows its size and opens its folder.

## Building from source

FlowTrace is written in Go with [MyGo](https://github.com/egoist/mygo), whose native UI it draws its window with. You need the Go version in `go.mod`.

```sh
git clone https://github.com/paymeloveyou/FlowTrace.git
cd FlowTrace
go tool mygo dev          # run it, rebuilding as you edit
go tool mygo build        # build/windows-amd64/FlowTrace.exe and the installer
go test ./...             # the tests, the interface's included, headless
```

To check the collector against a running kernel without the interface:

```sh
go run ./cmd/flowtrace-collect -db test.db -for 3m
go run ./cmd/flowtrace-collect -kernel sing-box -addr 127.0.0.1:29091 -secret s -for 3m
```

## Acknowledgements

- [Magpie](https://github.com/yetone/magpie), whose gateway routing concept inspired FlowTrace's live flow view.
- [MyGo](https://github.com/egoist/mygo), the framework FlowTrace is built on.
- [Kubai Icons](assets/kubai), under the MIT license.
- The kernels whose numbers FlowTrace reads: [mihomo](https://github.com/MetaCubeX/mihomo), [sing-box](https://github.com/SagerNet/sing-box), [Xray](https://github.com/XTLS/Xray-core) and [v2ray](https://github.com/v2fly/v2ray-core).

## License

FlowTrace is released under the [MIT License](LICENSE).
