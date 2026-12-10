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
	ns    *notifications.NotificationService
	app   *application.App
	tray  *application.SystemTray
	panel *application.WebviewWindow
}

func (b *Beckon) Sessions() []Session { return b.store.List() }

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
	b := &Beckon{store: NewStore(), ns: notifications.New()}
	b.app = application.New(application.Options{
		Name:     "Beckon",
		Services: []application.Service{application.NewService(b.ns), application.NewService(b)},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(ui)},
		Mac:      application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
	})
	b.panel = b.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            "panel",
		URL:             "/",
		Width:           340,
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
	b.tray.SetLabel("✻")
	b.tray.SetMenu(menu)
	b.tray.AttachWindow(b.panel).WindowOffset(5)

	b.ns.OnNotificationResponse(func(r notifications.NotificationResult) {
		if r.Error == nil {
			b.Jump(r.Response.ID)
		}
	})
	b.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go b.serve(ln)
		go func() {
			ok, err := b.ns.RequestNotificationAuthorization()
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

func (b *Beckon) handle(ev Event) {
	// Headless runs (claude -p, Agent SDK) have nobody to wait on.
	if ev.SessionID == "" || strings.HasPrefix(ev.Where.Entrypoint, "sdk") {
		return
	}
	if ev.Name == "Stop" && ev.LastAssistantMessage == "" {
		ev.LastAssistantMessage = lastText(ev.TranscriptPath)
	}
	_, known := b.store.Get(ev.SessionID)
	s, was, now := b.store.Apply(ev)
	if !known && ev.Name != "SessionEnd" {
		log.Printf("tracking %s (%s, %s)", s.ID, s.Project, s.Surface)
	}
	if now != was {
		log.Printf("%s %s: needs you=%v %s", s.Project, ev.Name, now, s.Reason)
	}
	if now && !was {
		time.AfterFunc(debounce, func() {
			if b.store.StillNeeds(s.ID, s.Since) {
				b.notify(s.ID)
			}
		})
	}
	if was && !now {
		b.ns.RemoveDeliveredNotification(s.ID)
	}
	b.refresh()
}

func (b *Beckon) notify(id string) {
	s, ok := b.store.Get(id)
	if !ok {
		return
	}
	err := b.ns.SendNotification(notifications.NotificationOptions{
		ID:       s.ID, // one notification per session; a newer one replaces it
		Title:    "Claude needs you · " + s.Project,
		Subtitle: s.Surface,
		Body:     s.Reason,
	})
	if err != nil {
		log.Println("notify:", err)
	}
}

func (b *Beckon) refresh() {
	list := b.store.List()
	n := 0
	for _, s := range list {
		if s.Status == Needs {
			n++
		}
	}
	label := "✻"
	if n > 0 {
		label += " " + strconv.Itoa(n)
	}
	b.tray.SetLabel(label)
	b.app.Event.Emit("sessions", list)
}
