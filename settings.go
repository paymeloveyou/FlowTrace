package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/sysproxy"
)

// ---- Sources and settings ----

func (a *app) settings(c *ui.Context) {
	l := lookOf(c.Theme())
	d := &a.data
	a.frame(c, true, func() {
		pageTitle(c, "来源与设置")
	}, func() {
		card(c).Children(func() {
			group(c, "来源", "本机的 mihomo、sing-box 与 v2ray/xray 内核会被自动发现，不需要改动任何客户端的配置。")
			proxyRow(c, d.proxy, d.status)
			if len(d.status) == 0 {
				ui.Text(c, "还没有发现内核。客户端启动后会自动连接。").FontSize(13).TextColor(l.mute)
			}
			for _, s := range d.status {
				a.sourceRow(c, s)
			}
		})

		card(c).Children(func() {
			group(c, "手动添加", "只开了端口的客户端、设了密钥的本机 sing-box、路由器或另一台电脑上的内核：选择内核类型，填好外部控制地址和密钥。"+
				"v2ray / xray 填 API（gRPC 统计接口）的地址，不需要密钥。")
			// The kernels have a row of their own: beside the fields, three of
			// them leave too little of a narrow window to type an address in.
			ui.Row(c).Children(func() {
				segmented(c, "manual-kernel", &a.newKernel, compact, manualKernelNames...).Label("内核类型")
			})
			ui.Row(c).Height(rowHeight).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				if a.manualKernel() == collector.KernelV2Ray {
					field(c, ui.TextInput(c.Key("addr"), &a.newAddr).Placeholder("127.0.0.1:10085").Label("控制器地址"))
					// The API takes no secret: a field of its own, which holds
					// nothing, and leaves a secret typed for another kernel
					// where it is.
					field(c, ui.TextInput(c.Key("no-secret"), &a.noSecret).Placeholder("gRPC 无需密钥").Label("密钥").Disabled(true))
				} else {
					field(c, ui.TextInput(c.Key("addr"), &a.newAddr).Placeholder("192.168.1.1:9090").Label("控制器地址"))
					field(c, ui.TextInput(c.Key("secret"), &a.newSecret).Placeholder("密钥（没有就留空）").Label("密钥").Password())
				}
				if primaryButton(c, "添加", rowHeight).Disabled(strings.TrimSpace(a.newAddr) == "").Clicked() {
					a.addManual()
				}
			})
			if a.settingsErr != "" {
				ui.Text(c, a.settingsErr).FontSize(12).TextColor(c.Theme().Danger)
			}
		})

		card(c).Gap(padding).Children(func() {
			heading(c, "选项")
			choice(c, "外观", "窗口用浅色还是深色的玻璃；跟随系统时，随 Windows 的“选择模式”变化。",
				"appearance", &a.appearance, appearanceNames)
			a.process = a.col.ProcessTracking()
			option(c, "按进程统计",
				"开启后，FlowTrace 会在 mihomo 内核运行时把 find-process-mode 设为 always，只对之后新建的连接生效；"+
					"内核重载配置后会自动再设一次，关闭时恢复原值。不会改动任何配置文件。"+
					"sing-box 不能在运行时切换：它自己的配置开启了 route.find_process 就会报告进程，不受这个开关影响。"+
					"v2ray / xray 只报告各出站的总流量，没有进程。",
				&a.process, func() { a.col.SetProcessTracking(a.process) })
			if a.openAtLogin != nil {
				a.login = a.openAtLogin()
				option(c, "开机自启", "登录 Windows 后在后台开始记录，只显示托盘图标。", &a.login, func() {
					if err := a.setOpenAtLogin(a.login); err != nil {
						a.settingsErr = "设置开机自启失败：" + err.Error()
					}
				})
			}
			// Windows asking for less motion settles it: the switch shows
			// it, and cannot undo it.
			system := c.Preferences().ReduceMotion
			calm := a.calm || system
			help := "图表直接显示，不再描线展开；切换选项时不再滑动。"
			changed := func() { a.setCalm(calm) }
			if system {
				help += "Windows 已关闭“动画效果”，所以现在已经是这样。"
				changed = nil
			} else {
				help += "Windows 关闭“动画效果”时也会这样。"
			}
			option(c, "减少动态效果", help, &calm, changed)
		})

		card(c).Children(func() {
			heading(c, "数据")
			ui.Column(c).Gap(gapItem).Children(func() {
				fact(c, "数据库大小", formatBytes(d.dbSize))
				if d.hasFirst {
					fact(c, "最早的记录", d.first.Format("2006 年 1 月 2 日"))
				}
				fact(c, "保存方式", "最近 90 天按小时，更早的合并为按天，长期保留")
			})
			ui.Row(c).Height(compact).Gap(gapRow).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.path).FontSize(12).TextColor(l.mute).Selectable().TruncateMiddle().Grow(1).Basis(0).MinWidth(0)
				if a.openFolder != nil && button(c, "打开所在文件夹", iconFolder, compact).Clicked() {
					a.openFolder(a.path)
				}
			})
		})

		card(c).Children(func() {
			heading(c, "关于")
			note(c, "图标来自 Kubai Icons，使用 MIT 许可。")
		})
		a.errorLine(c)
	})
}

// group names a card of settings and says what it is for.
func group(c *ui.Context, title, about string) {
	ui.Column(c).Gap(4).Children(func() {
		heading(c, title)
		note(c, about)
	})
}

// field gives a text input the height and the corners of the row of
// controls it stands in, and makes it a well sunk into its card, which a
// ring of the glass's cyan lights while it is typed in.
func field(c *ui.Context, input ui.Element) ui.Element {
	l := lookOf(c.Theme())
	applyRecessedWell(input.Height(rowHeight).Padding(0, padding).Grow(1).Basis(0), l, rowHeight/2)
	if input.FocusWithin() {
		input.Border(1, l.proxy).Shadow(0, 0, 0, 3, l.proxy.Alpha(0.22))
	}
	return input
}

// fact is a thing to know: its name at one edge, its value at the other.
func fact(c *ui.Context, name, value string) {
	ui.Row(c).Gap(padding).AlignItems(ui.Center).Children(func() {
		note(c, name).NoWrap()
		ui.Spacer(c)
		num(c, value).FontSize(12)
	})
}

// choice is a setting that is one of a few: what it is at one edge, the
// choices at the other.
func choice(c *ui.Context, title, help string, key any, value *int, names []string) {
	ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
			ui.Text(c, title).FontSize(13)
			note(c, help)
		})
		segmented(c, key, value, compact, names...).Label(title)
	})
}

// option is a setting that is on or off: what it does at one edge, its
// switch at the other. Without changed, it cannot be changed here.
func option(c *ui.Context, title, help string, on *bool, changed func()) {
	ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
			if ui.Text(c, title).FontSize(13).Clicked() && changed != nil {
				*on = !*on
				changed()
			}
			note(c, help)
		})
		sw := ui.Switch(c.Key(title), on).Label(title).Disabled(changed == nil)
		if sw.Changed() && changed != nil {
			changed()
		}
	})
}

func (a *app) sourceRow(c *ui.Context, s collector.Status) {
	l := lookOf(c.Theme())
	ui.Row(c.Key(s.Key)).Gap(gapRow).MinHeight(rowHeight).AlignItems(ui.Center).Children(func() {
		color, state := l.mute, "未运行"
		switch {
		case s.Connected && s.Aggregate:
			// A kernel that counts by outbound has no connections to count.
			color, state = l.good, "已连接，按出站统计"
		case s.Connected:
			color, state = l.good, fmt.Sprintf("已连接，%d 条连接", s.Open)
		case !s.Local && s.Err != "":
			color, state = c.Theme().Danger, "连不上："+s.Err
		}
		dot(c, color)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				ui.Text(c, s.Name).FontSize(13).SingleLine()
				if kernel := kernelVersion(s); kernel != "" {
					note(c, kernel).FontSize(11).NoWrap()
				}
			})
			detail := state
			if s.Local {
				detail = "本机自动发现，" + detail
			}
			if s.Connected && s.ProcessMode != "" {
				detail += "，find-process-mode: " + s.ProcessMode
			}
			note(c, detail).SingleLine()
		})
		if !s.Local {
			// By its label, which a sing-box's and a v2ray's start with: a
			// mihomo at the same address is removed by another button.
			if iconButton(c, iconTrash, "移除 "+sourceLabel(s.Key), compact).Clicked() {
				a.removeManual(s.Key)
			}
		}
	})
}

// proxyRow says how this computer sends its traffic to a proxy: through
// the system proxy, a virtual adapter, both or neither. With a system
// proxy whose program no source reads, it says what to do about it.
func proxyRow(c *ui.Context, p sysproxy.State, status []collector.Status) {
	l := lookOf(c.Theme())
	ui.Row(c.Key("proxy-mode")).Gap(gapRow).MinHeight(rowHeight).AlignItems(ui.Center).Children(func() {
		color := l.mute
		if p.Mode != sysproxy.ModeNone {
			color = l.good
		}
		dot(c, color)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, "本机代理模式").FontSize(13).SingleLine()
			note(c, p.Summary()).SingleLine()
			connected := false
			for _, s := range status {
				connected = connected || s.Connected
			}
			if p.ProxyEnabled && p.OwnerProcess != "" && !connected {
				note(c, "检测到系统代理但尚未连上内核：请确认客户端已开启外部控制或 gRPC 统计接口，或在下方手动添加。")
			}
		})
	})
}

// manualKernels are the kernels a controller added by hand may be, and
// manualKernelNames what the settings call them. A v2ray and an Xray are
// one choice: which of the two answers at the address tells itself.
var (
	manualKernels     = []string{collector.KernelMihomo, collector.KernelSingBox, collector.KernelV2Ray}
	manualKernelNames = []string{"mihomo", "sing-box", "v2ray / xray"}
)

// manualKernel is the kernel chosen for the controller to add.
func (a *app) manualKernel() string {
	return manualKernels[min(max(a.newKernel, 0), len(manualKernels)-1)]
}

func (a *app) addManual() {
	m := collector.Manual{
		Kernel: a.manualKernel(),
		Addr:   strings.TrimSpace(a.newAddr),
		Secret: a.newSecret,
	}
	if m.Kernel == collector.KernelV2Ray {
		m.Secret = "" // its API takes none
	}
	// A source is a kernel at an address: the other kernel at the same
	// address is another, and the address written otherwise is not.
	key := collector.ManualKey(m)
	list := a.col.Manual()
	for _, have := range list {
		if strings.EqualFold(collector.ManualKey(have), key) {
			a.settingsErr = "这个地址已经添加过了。"
			return
		}
	}
	for _, s := range a.col.Status() {
		if s.Local && strings.EqualFold(s.Key, key) {
			a.settingsErr = "这个内核已经在本机自动发现，不需要再添加。"
			return
		}
	}
	a.col.SetManual(append(list, m))
	a.newAddr, a.newSecret, a.settingsErr = "", "", ""
	a.refreshSoon()
}

func (a *app) removeManual(key string) {
	var kept []collector.Manual
	for _, m := range a.col.Manual() {
		if collector.ManualKey(m) != key {
			kept = append(kept, m)
		}
	}
	a.col.SetManual(kept)
	a.refreshSoon()
}

// refreshSoon asks again once the collector has had the time to act on a
// change of its sources.
func (a *app) refreshSoon() {
	a.ask(true)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		a.update(func() { a.ask(true) })
	}()
}
