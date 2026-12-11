// Beckon is a menu bar app that tells you when a Claude Code session (desktop
// app or terminal) is blocked on you, and takes you to it when you click.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

//go:embed assets
var assets embed.FS

// A session must stay blocked this long before we notify: permission
// requests that auto mode approves a moment later never reach you.
const debounce = 2 * time.Second

// The panel is a fixed width; Fit sets its height. It hangs offset points below the menu bar.
const panelWidth, panelOffset = 340, 5

// reping is when a wait you have not answered gets its one reminder.
const reping = 10 * time.Minute

func main() {
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "hook":
			hook()
		case "install":
			err = install()
		case "uninstall":
			err = uninstall()
		case "icon": // used by make: writes the app icon as an Icon Composer document
			if len(os.Args) < 3 {
				err = fmt.Errorf("usage: beckon icon <dir.icon>")
			} else {
				err = writeAppIcon(os.Args[2])
			}
		default:
			err = fmt.Errorf("unknown command %q; use install, uninstall or hook", os.Args[1])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "beckon:", err)
			os.Exit(1)
		}
		return
	}
	runApp()
}

// Beckon is the service the panel talks to.
type Beckon struct {
	store *Store
	reg   *registry
	regMu sync.Mutex
	ns    *notifications.NotificationService
	app   *application.App
	tray  *application.SystemTray
	panel *application.WebviewWindow
}

func (b *Beckon) Sessions() []Session { return b.store.List() }

// Fit sizes the panel to its list; the panel calls it after each render.
func (b *Beckon) Fit(height int) {
	height = max(160, min(height, 560))
	if _, h := b.panel.Size(); h == height {
		return
	}
	b.panel.SetSize(panelWidth, height)
	if b.panel.IsVisible() {
		b.tray.PositionWindow(b.panel, panelOffset) // SetSize keeps the bottom edge; put the top back under the icon
	}
}

func (b *Beckon) Jump(id string) error {
	s, ok := b.store.Get(id)
	if !ok {
		return fmt.Errorf("session %s is gone", id)
	}
	b.panel.Hide()
	return jump(s.Where)
}

func runApp() {
	// A menu bar app has no console when opened from Finder.
	home, _ := os.UserHomeDir()
	if f, err := os.OpenFile(filepath.Join(home, "Library", "Logs", "Beckon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
	sock := sockPath()
	if c, err := net.Dial("unix", sock); err == nil {
		c.Close()
		log.Fatal("beckon is already running")
	}
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(sock, 0o600)

	ui, _ := fs.Sub(assets, "assets")
	b := &Beckon{store: NewStore(), reg: newRegistry(), ns: notifications.New()}
	b.app = application.New(application.Options{
		Name:     "Beckon",
		Services: []application.Service{application.NewService(b.ns), application.NewService(b)},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(ui)},
		Mac:      application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
	})
	b.panel = b.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "panel",
		URL:             "/",
		Width:           panelWidth,
		Height:          420,
		Frameless:       true,
		AlwaysOnTop:     true,
		Hidden:          true,
		DisableResize:   true,
		HideOnEscape:    true,
		HideOnFocusLost: true,
	})
	menu := application.NewMenu()
	menu.Add("Quit Beckon").OnClick(func(*application.Context) { b.app.Quit() })
	b.tray = b.app.SystemTray.New()
	b.tray.SetTemplateIcon(trayIdle)
	b.tray.SetMenu(menu)
	b.tray.SetTooltip("Beckon (⌥⌘B)")
	b.tray.AttachWindow(b.panel).WindowOffset(panelOffset)

	b.ns.OnNotificationResponse(func(r notifications.NotificationResult) {
		if r.Error == nil {
			b.Jump(r.Response.ID)
		}
	})
	b.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go b.serve(ln)
		// ⌥⌘B opens the panel from anywhere. Carbon hot keys need no Accessibility permission.
		err := b.app.GlobalShortcut.Register("Cmd+Option+B", func() {
			b.app.Event.Emit("summoned")
			go b.tray.ToggleWindow() // this runs on the main thread, which ToggleWindow waits on
		})
		if err != nil {
			log.Println("shortcut:", err)
		}
		go func() {
			for ; ; time.Sleep(2 * time.Second) {
				b.sync()
			}
		}()
		go func() {
			ok, err := b.ns.CheckNotificationAuthorization()
			if !ok {
				ok, err = b.ns.RequestNotificationAuthorization()
			}
			log.Printf("notifications allowed=%v err=%v", ok, err)
		}()
	})

	err = b.app.Run()
	ln.Close()
	os.Remove(sock)
	if err != nil {
		log.Fatal(err)
	}
}

func (b *Beckon) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			var ev Event
			if json.NewDecoder(io.LimitReader(c, 8<<20)).Decode(&ev) == nil {
				b.handle(ev)
			}
		}()
	}
}

// sync mirrors Claude's session registry, so idle sessions and ones busy in a
// long command are listed too, and ended ones go away.
func (b *Beckon) sync() {
	b.regMu.Lock()
	defer b.regMu.Unlock()
	before := b.store.List()
	live, skip := b.reg.read()
	b.store.Sync(live, skip)
	after := b.store.List()
	// A session first seen now may have been waiting on you since before Beckon started.
	seen := map[string]bool{}
	for _, s := range before {
		seen[s.ID] = true
	}
	for _, e := range live {
		if !seen[e.SessionID] {
			if ev, ok := pending(transcriptOf(e.SessionID), e.Status != "busy"); ok {
				ev.SessionID = e.SessionID
				go b.handle(ev) // handle may call sync, which holds regMu
			}
		}
	}
	if len(after) != len(before) {
		log.Printf("tracking %d sessions", len(after))
	}
	for _, s := range before {
		if s.Status == Needs && !b.store.StillNeeds(s.ID, s.Since) {
			b.ns.RemoveDeliveredNotification(s.ID)
		}
	}
	if old, now := mustJSON(before), mustJSON(after); string(old) != string(now) {
		b.refresh()
	}
}

func (b *Beckon) handle(ev Event) {
	// Only sessions in Claude's registry count: sub-sessions, background jobs
	// and headless runs (claude -p, Agent SDK) are ignored.
	if ev.SessionID == "" || strings.HasPrefix(ev.Where.Entrypoint, "sdk") {
		return
	}
	shown, skipped := b.store.Known(ev.SessionID)
	if !shown && !skipped {
		b.sync() // a session we have not listed yet
		shown, _ = b.store.Known(ev.SessionID)
	}
	if !shown {
		return
	}
	if ev.Name == "Stop" && ev.LastAssistantMessage == "" {
		ev.LastAssistantMessage = lastText(ev.TranscriptPath)
	}
	s, was, now := b.store.Apply(ev)
	if now != was {
		log.Printf("%s %s: needs you=%v %s", s.Project, ev.Name, now, s.Reason)
	}
	if now && !was {
		time.AfterFunc(debounce, func() {
			if !b.store.StillNeeds(s.ID, s.Since) {
				return
			}
			b.notify(s.ID, false)
			time.AfterFunc(reping, func() {
				if b.store.StillNeeds(s.ID, s.Since) {
					b.notify(s.ID, true)
				}
			})
		})
	}
	if was && !now {
		b.ns.RemoveDeliveredNotification(s.ID)
	}
	b.refresh()
}

func (b *Beckon) notify(id string, again bool) {
	s, ok := b.store.Get(id)
	if !ok {
		return
	}
	title := "Claude needs you · "
	if again {
		title = "Still waiting on you · "
		b.ns.RemoveDeliveredNotification(s.ID) // so the reminder shows as a new banner
	}
	err := b.ns.SendNotification(notifications.NotificationOptions{
		ID:       s.ID, // one notification per session; a newer one replaces it
		Title:    title + s.Project,
		Subtitle: s.Surface,
		Body:     s.Reason,
	})
	if err != nil {
		log.Println("notify:", err)
	}
}

var trayIdle, trayCalling = trayPNG(false), trayPNG(true)

func (b *Beckon) refresh() {
	list := b.store.List()
	n := 0
	for _, s := range list {
		if s.Status == Needs {
			n++
		}
	}
	icon, label := trayIdle, ""
	if n > 0 {
		icon, label = trayCalling, strconv.Itoa(n)
	}
	b.tray.SetTemplateIcon(icon)
	b.tray.SetLabel(label)
	b.app.Event.Emit("sessions", list)
}
