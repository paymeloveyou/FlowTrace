// FlowTrace keeps a ledger of what the proxy kernels on this computer
// carry: it sits in the notification area, reads every mihomo kernel it
// finds twice a second, and shows the traffic by category, node,
// domain and process in a window that opens from its icon.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/mihomo"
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
		fatal("打不开数据库 " + path + "：\n" + err.Error())
	}
	col, err := collector.New(collector.Options{Store: st, Logf: log.Printf})
	if err != nil {
		fatal("读不了设置：\n" + err.Error())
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
	mygo.App.WhenReady(func() { s.ready(*hidden) })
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
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     "FlowTrace",
		Width:     1060,
		Height:    740,
		MinWidth:  860,
		MinHeight: 600,
		StateKey:  "main",
		// The view draws to the top of the window, under its buttons: the
		// window is one field of color for the glass to lie on.
		TitleBarStyle: mygo.TitleBarHidden,
		Content:       ui.View(s.app.view),
	})
	// While it shows, the live rate moves every second, and the numbers of
	// the store follow the traffic every few.
	ctx, cancel := context.WithCancel(context.Background())
	s.stopTick = cancel
	win := s.win
	go func() {
		t := time.NewTicker(liveTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				mygo.RunOnMain(func() {
					if s.win == win && win.IsVisible() && !win.IsMinimized() {
						if s.app.refreshDue(time.Now()) {
							s.app.ask(true)
						}
						win.Invalidate()
					}
				})
			}
		}
	}()
	s.win.OnClosed(func() {
		cancel()
		if s.win == win {
			s.win = nil
		}
		// What the window's frames allocated goes back to the system, so
		// that the icon alone weighs what it did before the window opened.
		s.app.data = data{}
		go func() {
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
		{Label: "打开统计窗口", Click: func(*mygo.MenuItem, *mygo.Window) { s.open() }},
	}
	if s.own {
		items = append(items, &mygo.MenuItem{
			Label: "开机自启", Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(),
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				if err := mygo.App.SetOpenAtLogin(!mygo.App.OpenAtLogin()); err != nil {
					log.Print("open at login: ", err)
				}
			},
		})
	}
	items = append(items, mygo.Separator(), &mygo.MenuItem{Label: "退出 FlowTrace", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }})
	// Set for this popup alone, so that a click still opens the window.
	s.tray.SetMenu(mygo.NewMenu(items))
	defer s.tray.SetMenu(nil)
	s.tray.PopUpMenu()
}

// tooltips keeps the icon's tooltip at today's traffic and the rate now.
func (s *shell) tooltips() {
	for {
		var lines []string
		today := midnight(time.Now())
		if t, err := s.st.Totals(store.Filter{From: today, To: today.AddDate(0, 0, 1)}); err == nil {
			lines = append(lines, "今日 "+formatBytes(t.All().Bytes()))
		}
		connected := false
		for _, st := range s.col.Status() {
			if st.Connected {
				connected = true
				lines = append(lines, fmt.Sprintf("%s  ↓ %s  ↑ %s", st.Name, formatRate(st.DownRate), formatRate(st.UpRate)))
			}
		}
		if !connected {
			lines = append(lines, "等待内核运行…")
		}
		tip := appName + "\n" + strings.Join(lines, "\n")
		mygo.RunOnMain(func() { s.tray.SetToolTip(tip) })
		time.Sleep(5 * time.Second)
	}
}

// manualKey is the key of the source a controller added by hand makes.
func manualKey(m collector.Manual) string { return mihomo.NewTCP(m.Addr, "").Key() }
