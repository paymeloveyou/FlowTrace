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
		pageTitle(c, "设置")
	}, func() {
		card(c).Children(func() {
			group(c, "来源", "本机的 mihomo、sing-box 与 v2ray/xray 内核会被自动发现，不需要改动任何客户端的配置。")
			a.proxyRow(c, d.proxy, d.status)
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
					field(c, ui.TextInput(c.Key("secret"), &a.newSecret).Placeholder("密钥（没有就留空）").Label("密钥").Password().Bind(&a.secretInput))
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

		a.quotaSettings(c)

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
// proxy whose program no source reads, it says what to do about it: where
// that program serves its API with a secret, at which address, with a
// button that writes the address into the form below; else in general.
func (a *app) proxyRow(c *ui.Context, p sysproxy.State, status []collector.Status) {
	l := lookOf(c.Theme())
	// The controller that wants a secret, unless a source at its address is
	// read by now or was added: the collector looks every few seconds, and
	// what it last found may be of before.
	secret := p.AuthAddr != ""
	connected := false
	for _, s := range status {
		connected = connected || s.Connected
		if _, at, ok := strings.Cut(s.Key, ":"); ok && strings.EqualFold(at, p.AuthAddr) && (s.Connected || !s.Local) {
			secret = false
		}
	}
	ui.Row(c.Key("proxy-mode")).Gap(gapRow).MinHeight(rowHeight).AlignItems(ui.Center).Children(func() {
		color := l.mute
		if p.Mode != sysproxy.ModeNone {
			color = l.good
		}
		dot(c, color)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, "本机代理模式").FontSize(13).SingleLine()
			note(c, p.Summary()).SingleLine()
			switch {
			case secret:
				note(c, fmt.Sprintf("发现设了密钥的本地控制接口 %s，填入地址并输入密钥即可接入。", p.AuthAddr))
			case p.ProxyEnabled && p.OwnerProcess != "" && !connected:
				note(c, "检测到系统代理但尚未连上内核：请确认客户端已开启外部控制或 gRPC 统计接口，或在下方手动添加。")
			}
		})
		if secret && primaryButton(c, "填入地址", compact).Clicked() {
			a.fillController(c, p)
		}
	})
}

// fillController writes the controller that wants a secret into the form
// for adding one by hand, as the kernel it is, and sends the focus to the
// field for the secret: the one thing left to type. What that field holds
// is selected, so that a secret typed for another controller is typed over.
func (a *app) fillController(c *ui.Context, p sysproxy.State) {
	a.newAddr, a.settingsErr = p.AuthAddr, ""
	a.newKernel = 0
	for i, k := range manualKernels {
		if k == p.AuthKernel {
			a.newKernel = i
		}
	}
	a.secretInput.SelectAll(c)
	c.Invalidate()
}

// captioned is a field of a row with what it holds said above it, taking
// grow parts of the row's width: the fields of the plan hold something from
// the start, which hides what a placeholder would say.
func captioned(c *ui.Context, caption string, grow float32, input func()) {
	ui.Column(c).Grow(grow).Basis(0).MinWidth(0).Gap(4).Children(func() {
		note(c, caption).FontSize(11).SingleLine().Padding(0, 0, 0, 4)
		ui.Row(c).Height(rowHeight).Children(input)
	})
}

// quotaSettings is the plan: whether it is counted, the pools it is of, and
// of the one that is edited its quota and the day it starts over on, what
// is used of it now, and the subscription to ask what is left of it; then
// the rates of the nodes whose names do not tell theirs, which are of every
// pool alike.
func (a *app) quotaSettings(c *ui.Context) {
	cfg := a.quotaCfg
	now := a.now()
	plan := a.chosenPlan()
	// What tells the plan's use besides this computer: its subscription as
	// it last answered, or what a kernel or a client reports of one.
	synced := plan.SubURL != "" && plan.CachedSub.Valid()
	_, reported := providerSub(a.data.subs, plan.Match)
	card(c).Gap(padding).Children(func() {
		heading(c, "套餐与倍率")
		on := cfg.Enabled
		option(c, "启用套餐配额与倍率折算",
			"在总览里显示套餐的用量：代理流量按各节点的倍率折算后计入，直连和被拒绝的流量不计。"+
				"代理客户端的订阅或 mihomo 的 proxy-providers 报告了套餐流量时会自动显示，不需要开启。",
			&on, func() { a.enableQuota(on) })

		a.quotaPools(c)

		ui.Column(c).Gap(gapItem).Children(func() {
			// The controls of a row stand on one line, under the captions.
			ui.Row(c).Gap(gapItem).AlignItems(ui.End).Children(func() {
				captioned(c, "套餐总量 (GB)", 1, func() {
					field(c, ui.TextInput(c.Key("quota-total"), &a.quotaTotalGB).Placeholder("留空则用订阅报告的总量").Label("套餐总量"))
				})
				captioned(c, "每月重置日 (1-31，0 为不重置)", 1, func() {
					field(c, ui.TextInput(c.Key("quota-day"), &a.quotaResetDay).Placeholder("1").Label("每月重置日"))
				})
				if primaryButton(c, "保存", rowHeight).Clicked() {
					a.saveQuota()
				}
			})
			note(c, planSummary(plan))
		})

		// What is used of the plan now, where nothing else tells it: said
		// once, and counted from there.
		ui.Column(c).Gap(gapItem).Children(func() {
			ui.Row(c).Gap(gapItem).AlignItems(ui.End).Children(func() {
				captioned(c, "当前已用校准 (GB)", 1, func() {
					field(c, ui.TextInput(c.Key("quota-used"), &a.quotaUsedGB).Placeholder("套餐现在已经用掉的流量，如 120.5").Label("当前已用校准"))
				})
				label := "校准"
				if a.quotaCalibrating {
					label = "校准中…"
				}
				if primaryButton(c.Key("quota-calibrate"), label, rowHeight).Disabled(a.quotaCalibrating || strings.TrimSpace(a.quotaUsedGB) == "").Clicked() {
					a.calibrateQuota()
				}
				if plan.Calibrated(now) && button(c.Key("quota-calibrate-clear"), "清除", nil, rowHeight).Clicked() {
					a.clearCalibration()
				}
			})
			note(c, calibrationNote(plan, synced || reported, now))
		})

		ui.Column(c).Gap(gapItem).Children(func() {
			ui.Row(c).Gap(gapItem).AlignItems(ui.End).Children(func() {
				captioned(c, "订阅链接（可选，只读取已用量和总量）", 1, func() {
					field(c, ui.TextInput(c.Key("quota-url"), &a.quotaSubURL).Placeholder("https://…").Label("订阅链接"))
				})
				label := "同步"
				if a.quotaSyncing {
					label = "同步中…"
				}
				if primaryButton(c, label, rowHeight).Disabled(a.quotaSyncing || strings.TrimSpace(a.quotaSubURL) == "").Clicked() {
					a.syncQuota()
				}
			})
			// What is known of the plan from elsewhere: the subscription as it
			// last answered, which goes before the rest, and what the kernels'
			// proxy providers and the clients on this computer report, found
			// without asking.
			found := reportedLines(a.data.subs, plan.Match, now)
			switch {
			case synced:
				note(c, "订阅报告："+subSummary(plan.CachedSub, now))
			case plan.SubURL != "" && plan.CachedSub.Used() > 0:
				note(c, "订阅只报告了已用 "+formatBytes(plan.CachedSub.Used())+"，没有套餐总量：请在上面填写。")
			case len(found) == 0:
				note(c, "只读取订阅回应里的 Subscription-Userinfo 流量头，不读取、不保存其中的节点。链接含有订阅令牌，只保存在本机的数据库里。")
			}
			for _, line := range found {
				note(c, line)
			}
			// The subscriptions of the clients that run and keep no plan of
			// theirs, as v2rayN, to ask with a click: their addresses are not
			// shown, and kept only once one is chosen.
			if plan.SubURL == "" {
				for i, l := range unusedLinks(a.data.links, cfg) {
					if i == maxLinks {
						break
					}
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						note(c, linkLabel(l)).Grow(1).Basis(0).MinWidth(0)
						if button(c.Key(fmt.Sprintf("quota-link-%d", i)), "用它同步", nil, rowHeight).Disabled(a.quotaSyncing).Clicked() {
							a.useLink(l)
						}
					})
				}
			}
		})

		ui.Column(c).Gap(gapItem).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, "节点倍率").FontSize(13)
				about := "节点名中的 2x、0.5x、x3、2倍 会自动识别，此处仅用于覆盖未标注或特殊节点。"
				if len(cfg.Pools) > 0 {
					note(c, about+"倍率对每个流量池都一样。")
				} else {
					note(c, about)
				}
			})
			ui.Row(c).Height(rowHeight).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				field(c, ui.TextInput(c.Key("quota-rule-word"), &a.quotaRulePat).Placeholder("节点名里的关键词，如 IEPL").Label("关键词")).Grow(2)
				field(c, ui.TextInput(c.Key("quota-rule-rate"), &a.quotaRuleMult).Placeholder("倍率，如 2").Label("倍率"))
				if primaryButton(c, "添加规则", rowHeight).Disabled(strings.TrimSpace(a.quotaRulePat) == "").Clicked() {
					a.addQuotaRule()
				}
			})
			remove := -1
			for i, r := range cfg.Rules {
				ui.Row(c.Key(fmt.Sprint("quota-rule", i))).Height(compact).Gap(gapRow).Padding(0, 0, 0, padding).AlignItems(ui.Center).Children(func() {
					ui.Text(c, r.Pattern).FontSize(13).SingleLine().TruncateMiddle().Grow(1).Basis(0).MinWidth(0)
					rateTag(c, r.Multiplier)
					if iconButton(c, iconTrash, "移除倍率规则 "+r.Pattern, compact).Clicked() {
						remove = i
					}
				})
			}
			if remove >= 0 {
				a.removeQuotaRule(remove)
				c.Invalidate()
			}
		})
		if a.quotaSyncErr != "" {
			ui.Text(c, a.quotaSyncErr).FontSize(12).TextColor(c.Theme().Danger)
		}
	})
}

// quotaPools is the pools the plan is counted as: none at first, when the
// plan is one, which a button makes two. Of several, each is a pill, which
// chooses the one the fields of the card edit; under them its name and the
// words its nodes are known by, and a button that removes it.
func (a *app) quotaPools(c *ui.Context) {
	cfg := a.quotaCfg
	chosen := a.chosenPool()
	ui.Column(c).Gap(gapItem).Children(func() {
		ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "多流量池").FontSize(13)
				switch {
				case len(cfg.Pools) == 0:
					note(c, "有几家机场或几份套餐时，可以分成几个流量池，各按节点名里的关键词分别计量。")
				case !cfg.Enabled:
					note(c, "各流量池按节点名里的关键词分别计量；打开上面的开关后，它们才在总览里各自显示。")
				default:
					note(c, "各流量池按节点名里的关键词分别计量，在总览里各有一张卡片。下面的各项属于选中的流量池。")
				}
			})
			if len(cfg.Pools) == 0 && button(c.Key("quota-pool-first"), "+ 新增流量池", nil, compact).Clicked() {
				a.addQuotaPool()
				c.Invalidate()
			}
		})
		if len(cfg.Pools) == 0 {
			return
		}
		choose, add := "", false
		ui.Row(c).Gap(gapItem).Wrap().AlignItems(ui.Center).Children(func() {
			for i, p := range cfg.Pools {
				if pill(c, "quota-pool-"+p.ID, poolTitle(p, i), p.ID == chosen).Label("流量池 "+poolTitle(p, i)).Clicked() && p.ID != chosen {
					choose = p.ID
				}
			}
			add = len(cfg.Pools) < quotaPoolsMost && button(c.Key("quota-pool-add"), "+ 新增流量池", nil, compact).Clicked()
		})
		remove := false
		ui.Row(c).Gap(gapItem).AlignItems(ui.End).Children(func() {
			captioned(c, "池名称（显示在总览的卡片上）", 1, func() {
				field(c, ui.TextInput(c.Key("quota-pool-name"), &a.quotaPoolName).Placeholder("如 ZGO").Label("池名称"))
			})
			captioned(c, "节点关键词（逗号分隔，留空为全部节点）", 2, func() {
				field(c, ui.TextInput(c.Key("quota-pool-match"), &a.quotaPoolMatch).Placeholder("节点名里的词，如 zgo, 香港").Label("节点关键词"))
			})
			if len(cfg.Pools) > 1 {
				i := max(poolAt(cfg, chosen), 0)
				remove = iconButton(c.Key("quota-pool-remove"), iconTrash, "移除流量池 "+poolTitle(cfg.Pools[i], i), rowHeight).Clicked()
			}
		})
		// The pools change once they are all built: what is built reads them.
		switch {
		case remove:
			a.removeQuotaPool(chosen)
		case add:
			a.addQuotaPool()
		case choose != "":
			a.chooseQuotaPool(choose)
		default:
			return
		}
		c.Invalidate()
	})
}

// pill is one of a few to choose among, on a card: a drop of bright glass
// where it is the one chosen, and quiet where it is not.
func pill(c *ui.Context, key any, label string, chosen bool) ui.Element {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c.Key(key)).Height(compact).Padding(0, compact*0.45).Radius(compact / 2).Shrink(0).MaxWidth(220).
		AlignItems(ui.Center).Justify(ui.Center).Role(ui.RoleTab).AccessSelected(chosen)
	switch {
	case chosen:
		applyLiquidDrop(b, l, compact/2)
	case b.Hovered():
		applyRecessedWell(b, l, compact/2).Background(l.faint)
	default:
		applyRecessedWell(b, l, compact/2)
	}
	b.Children(func() {
		text := ui.Text(c, label).FontSize(12).SingleLine().TruncateMiddle().MinWidth(0)
		if chosen {
			text.FontWeight(600)
		} else {
			text.TextColor(l.mute)
		}
	})
	return b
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
