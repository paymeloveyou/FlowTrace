// FlowTrace keeps a ledger of what the proxy kernels on this computer
// carry: it sits in the notification area, reads every mihomo and sing-box
// kernel it finds twice a second, and shows the traffic by category, node,
// domain and process in a window that opens from its icon.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	// MyGo's own words, its calendars' and menus', in Chinese.
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
)

const appName = "FlowTrace"

// shell is the app around the window: the tray icon, and the window while
// it is open. All of it is read and changed on the main thread.
type shell struct {
	app      *app
	st       *store.Store
	col      *collector.Collector
	tray     *mygo.Tray
	win      *mygo.Window
	stopTick context.CancelFunc
	// own is false when the data is elsewhere than its usual place, as in
	// a trial run: the system's settings are then left alone.
	own bool
	// lean is whether the icon is all that shows, and the heap is kept
	// close to what is live (trayGC); windowGC is the percent the process
	// had before, which the window gets back.
	lean     bool
	windowGC int
}

// trayGC is the garbage collector's percent while the window is closed:
// the heap grows a quarter past what is live before it is collected, not
// twice as large, as little is made then.
const trayGC = 25

// setLean keeps the heap lean while the window is closed, and gives it
// its usual room while it shows.
func (s *shell) setLean(on bool) {
	switch {
	case on && !s.lean:
		s.windowGC = debug.SetGCPercent(trayGC)
	case !on && s.lean:
		debug.SetGCPercent(s.windowGC)
	}
	s.lean = on
}

// isUnseen reports whether nothing of the open window shows (unseen).
func (a *app) isUnseen() bool { return a.unseen != nil && a.unseen() }

// forget drops what the window showed, to be read again when it opens:
// the answer, the rows listed, the live flow and the rows in view. The
// treemap's zoom goes with them: the tiles it remembers were of that answer.
// So do the tiles expanded in place in it, and what was read to show inside
// each.
func (a *app) forget() {
	a.data = data{}
	a.list = listing{}
	a.live = liveState{}
	a.inView, a.inViewKey = nil, ""
	a.mapZoom.clear()
	a.mapExp.clear()
}

func main() {
	dataDir := flag.String("data", "", "keep the database in this directory instead of the user's")
	hidden := flag.Bool("hidden", false, "start without opening the window")
	quit := flag.Bool("quit", false, "ask the FlowTrace that is running to quit")
	flag.Parse()

	if !mygo.App.RequestSingleInstanceLock() {
		return // the one running opens its window, or quits
	}
	if *quit {
		return // none was running
	}
	mygo.App.SetName(appName)

	dir, own := *dataDir, false
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		dir, own = filepath.Join(base, appName), true
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	logFile := openLog(filepath.Join(dir, "flowtrace.log"))
	if logFile != nil {
		defer logFile.Close()
		log.SetOutput(logFile)
	}

	path := filepath.Join(dir, "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		fatal(tr("打不开数据库 ", "Cannot open the database ") + path + tr("：\n", ":\n") + err.Error())
	}
	col, err := collector.New(collector.Options{Store: st, Logf: log.Printf})
	if err != nil {
		fatal(tr("读不了设置：\n", "Cannot read the settings:\n") + err.Error())
	}

	// The collector runs from here to the end, whether a window is open
	// or not.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { col.Run(ctx); close(done) }()
	stop := sync.OnceFunc(func() {
		cancel()
		<-done
		st.Close()
	})

	s := &shell{st: st, col: col, own: own}
	s.app = newApp(st, col, path)
	s.app.update = func(fn func()) {
		mygo.RunOnMain(func() {
			fn()
			if s.win != nil {
				s.win.Invalidate()
			} else {
				// An answer that came once the window closed is kept for
				// no one.
				s.app.forget()
			}
		})
	}
	s.app.openFolder = func(p string) { mygo.Shell.ShowItemInFolder(p) }
	// The appearance chosen is the app's: the window's buttons and the
	// menus are drawn in it too. Set before the app runs, it starts in it.
	s.app.applyAppearance = func(appearance int) {
		mygo.Theme.SetSource([]mygo.ThemeSource{mygo.ThemeSystem, mygo.ThemeLight, mygo.ThemeDark}[appearance])
	}
	s.app.applyAppearance(s.app.appearance)
	if own {
		s.app.openAtLogin = mygo.App.OpenAtLogin
		s.app.setOpenAtLogin = mygo.App.SetOpenAtLogin
	}

	// Closing the window leaves the icon, and the collector running.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		for _, arg := range args {
			if arg == "-quit" || arg == "--quit" {
				mygo.App.Quit()
				return
			}
		}
		s.open()
	})
	// The system may end the process as soon as this returns, at logout.
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { stop() })
	// The interface speaks Chinese or English, as the user reads, or as
	// the settings chose: MyGo keeps the choice, and says when the
	// language changes.
	mygo.App.SetLanguages("en", "zh-Hans")
	s.app.setLocale = mygo.App.SetLocale
	mygo.App.OnLocaleChanged(func(locale string) {
		s.app.speaks(locale)
		if s.win != nil {
			s.win.Invalidate()
		}
	})
	mygo.App.WhenReady(func() {
		s.app.language = languageOf(mygo.App.ChosenLocale())
		s.app.languageKept = s.app.language
		s.app.speaks(mygo.App.Locale())
		s.ready(*hidden)
	})
	if err := mygo.App.Run(); err != nil {
		log.Print(err)
	}
	stop()
}

// openLog opens the log, starting it over once it is large.
func openLog(path string) *os.File {
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	return f
}

// fatal tells the user why FlowTrace cannot start, then exits.
func fatal(msg string) {
	log.Print(msg)
	mygo.App.WhenReady(func() {
		mygo.Dialog.Message(mygo.MessageOptions{Title: appName, Message: msg})
		mygo.App.Exit(1)
	})
	mygo.App.Run()
	os.Exit(1)
}

func (s *shell) ready(hidden bool) {
	var err error
	s.tray, err = mygo.NewTray(mygo.TrayOptions{ID: "flowtrace", Icon: trayIcon(), ToolTip: appName})
	if err != nil {
		// Without an icon there is no way back to a closed window, nor to
		// quit: the window stays the way in.
		log.Print("tray: ", err)
	} else {
		s.tray.OnClick(s.open)
		s.tray.OnRightClick(s.menu)
		mygo.App.OnWillQuit(func(*mygo.QuitEvent) { s.tray.Destroy() })
		go s.tooltips()
	}

	// The first time it runs, FlowTrace sets itself to start with the
	// session: a ledger with days missing is of little use. The setting
	// stays the user's from then on.
	if s.own && mygo.App.IsPackaged() {
		if v, _ := s.st.Setting("login-offered"); v == "" {
			if err := mygo.App.SetOpenAtLogin(true); err != nil {
				log.Print("open at login: ", err)
			}
			s.st.SetSetting("login-offered", "1")
		}
	}

	// Started with the session, it stays in the notification area.
	if s.tray == nil || !(hidden || mygo.App.WasOpenedAtLogin()) {
		s.open()
	} else {
		s.setLean(true)
	}
}

// The window's least size, with its pages; and while the live flow's card
// has it alone, which reads at a panel's size.
const (
	windowMinW, windowMinH = 860, 600
	soloMinW, soloMinH     = 520, 340
)

// atLeast makes a window that is smaller than its usual least size that
// size, where the user sizes it.
func atLeast(win *mygo.Window) {
	if win.IsMaximized() || win.IsFullScreen() {
		return
	}
	if w, h := win.Size(); w < windowMinW || h < windowMinH {
		win.SetSize(max(w, windowMinW), max(h, windowMinH))
	}
}

// open shows the window, making it if it is closed. The window lives only
// while it shows: closed, it holds no memory and draws nothing.
func (s *shell) open() {
	if s.win != nil {
		if s.win.IsMinimized() {
			s.win.Restore()
		}
		s.win.Show()
		s.win.Focus()
		return
	}
	s.setLean(false)
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     "FlowTrace",
		Width:     1060,
		Height:    740,
		MinWidth:  windowMinW,
		MinHeight: windowMinH,
		StateKey:  "main",
		// The view draws to the top of the window, under its buttons: the
		// window is one field of color for the glass to lie on.
		TitleBarStyle: mygo.TitleBarHidden,
		Content:       ui.View(s.app.view),
	})
	win := s.win
	// A window that was left small, while a card had it alone, opens at
	// its usual least size: it opens with its pages.
	s.app.solo, s.app.pinned = false, false
	atLeast(win)
	// While a card has it alone it may be as small as a panel beside the
	// others, and over them; given back, it is its usual least size again.
	s.app.soloWindow = func(on bool) {
		if s.win != win {
			return
		}
		if on {
			win.SetMinimumSize(soloMinW, soloMinH)
			return
		}
		win.SetMinimumSize(windowMinW, windowMinH)
		atLeast(win)
	}
	s.app.pinWindow = func(on bool) {
		if s.win == win {
			win.SetAlwaysOnTop(on)
		}
	}
	// While some of it shows, the live rate moves every second, and the
	// numbers of the store follow the traffic every few. Where nothing of it
	// shows, minimized or under other windows, it draws nothing, as what
	// moves in it only moves to be looked at; it draws at once when it shows
	// again.
	var unseen atomic.Bool
	s.app.unseen = unseen.Load
	tick := func() {
		if s.win != win || !win.IsVisible() || win.IsMinimized() || unseen.Load() {
			return
		}
		now := time.Now()
		if s.app.refreshDue(now) {
			s.app.ask(true)
		}
		win.Invalidate()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stopTick = cancel
	go func() {
		t := time.NewTicker(liveTick)
		look := time.NewTicker(unseenEvery)
		defer t.Stop()
		defer look.Stop()
		var hwnd atomic.Uintptr
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				mygo.RunOnMain(tick)
			case <-look.C:
				h := hwnd.Load()
				if h == 0 {
					mygo.RunOnMain(func() { hwnd.Store(win.NativeHandle()) })
					continue
				}
				if u := windowUnseen(h); u != unseen.Load() {
					unseen.Store(u)
					mygo.RunOnMain(func() {
						tick()
						if s.win == win {
							win.Invalidate()
						}
					})
				}
			}
		}
	}()
	s.win.OnClosed(func() {
		cancel()
		if s.win == win {
			s.win = nil
		}
		// What the window's frames allocated goes back to the system, so
		// that the icon alone weighs what it did before the window opened:
		// what it showed, the answers the store kept and the pages its
		// connections read. The store is asked off the main thread, as it
		// may wait for the collector's writes.
		s.app.forget()
		s.setLean(true)
		go func() {
			s.st.ShrinkMemory()
			time.Sleep(time.Second)
			releaseMemory()
		}()
		if s.tray == nil {
			mygo.App.Quit()
		}
	})
	s.app.ask(true)
}

// menu opens the icon's menu, on a right click.
func (s *shell) menu() {
	items := []*mygo.MenuItem{
		{Label: tr("打开统计窗口", "Open FlowTrace"), Click: func(*mygo.MenuItem, *mygo.Window) { s.open() }},
	}
	if s.own {
		items = append(items, &mygo.MenuItem{
			Label: tr("开机自启", "Open at login"), Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(),
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				if err := mygo.App.SetOpenAtLogin(!mygo.App.OpenAtLogin()); err != nil {
					log.Print("open at login: ", err)
				}
			},
		})
	}
	items = append(items, mygo.Separator(), &mygo.MenuItem{Label: tr("退出 FlowTrace", "Quit FlowTrace"), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }})
	// Set for this popup alone, so that a click still opens the window.
	s.tray.SetMenu(mygo.NewMenu(items))
	defer s.tray.SetMenu(nil)
	s.tray.PopUpMenu()
}

// tooltips keeps the icon's tooltip at today's traffic and the rate now,
// telling the icon only what changed.
func (s *shell) tooltips() {
	p := &tipper{gen: s.st.Gen, totals: s.st.Totals, status: s.col.Status}
	for {
		if tip, changed := p.next(time.Now()); changed {
			mygo.RunOnMain(func() { s.tray.SetToolTip(tip) })
		}
		time.Sleep(5 * time.Second)
	}
}

// tipper makes the icon's tooltip. Today's traffic is read again only once
// the store was written to (gen) or the day changed: the icon alone asks
// nothing of the database while nothing moves.
type tipper struct {
	gen    func() uint64
	totals func(store.Filter) (store.Totals, error)
	status func() []collector.Status

	day   time.Time    // the day read last
	at    uint64       // the store's writes then
	read  bool         // whether it was read
	total store.Totals // what that day carried
	tip   string       // the tooltip made last
}

// next is the tooltip at now, and whether it is another than the last.
func (p *tipper) next(now time.Time) (tip string, changed bool) {
	var lines []string
	today := midnight(now)
	// The writes are counted first: one made while the day is read is read
	// the next time.
	if g := p.gen(); !p.read || g != p.at || !today.Equal(p.day) {
		t, err := p.totals(store.Filter{From: today, To: today.AddDate(0, 0, 1)})
		p.day, p.at, p.read, p.total = today, g, err == nil, t
	}
	if p.read {
		lines = append(lines, tr("今天 ", "Today ")+formatBytes(p.total.All().Bytes()))
	}
	connected := false
	for _, st := range p.status() {
		if st.Connected {
			connected = true
			lines = append(lines, fmt.Sprintf("%s  ↓ %s  ↑ %s", st.Name, formatRate(st.DownRate), formatRate(st.UpRate)))
		}
	}
	if !connected {
		lines = append(lines, tr("等待内核运行…", "Waiting for a kernel…"))
	}
	tip = appName + "\n" + strings.Join(lines, "\n")
	changed = tip != p.tip
	p.tip = tip
	return tip, changed
}
