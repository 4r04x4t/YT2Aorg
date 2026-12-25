package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

func tapRoute(t *testing.T, bot *Bot, user int64, data string) {
	t.Helper()
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: user, ChatID: user, CallbackID: "c", CallbackMessageID: 1, CallbackData: data}); err != nil {
		t.Fatal(err)
	}
}

func TestRoutesInTheChat(t *testing.T) {
	t.Parallel()

	home, office := (&proxytest.Proxy{Scheme: "http"}).Start(t), (&proxytest.Proxy{Scheme: "http", User: "u", Password: "MARKER"}).Start(t)
	routes := routetest.New(t, routetest.Line{Name: "home", Proxy: home}, routetest.Line{Name: "office", Proxy: office})
	office.Stop()
	if err := routes.Store.SaveRouteRest(t.Context(), domain.RouteRest{Route: "home", Site: "youtube.com", Until: time.Now().Add(time.Hour), Strikes: 1, Since: time.Now()}); err != nil {
		t.Fatal(err)
	}
	bot, client, _ := telegramBotWithLimits(t, previewResolver(), func(options *Options) { options.Routes = &app.RouteDesk{Gate: routes.Gate} })
	send(t, bot, 1, "/routes")
	shown := lastSent(t, client).message
	wantText(t, shown.Text, "1. home: proxy, works", "rests for", "2. office: proxy, does not work", "does not answer", "downloads wait")
	if strings.Contains(shown.Text, "MARKER") || len(shown.Buttons) != 2 || shown.Buttons[0][1].CallbackData != "route:off:home" {
		t.Errorf("message %+v", shown)
	}

	tapRoute(t, bot, 1, shown.Buttons[0][1].CallbackData)
	if off, _ := routes.Store.SwitchedOffRoutes(t.Context()); len(off) != 1 || off[0] != "home" {
		t.Errorf("switched off: %v", off)
	}
	tapRoute(t, bot, 1, "route:on:home")
	if off, _ := routes.Store.SwitchedOffRoutes(t.Context()); len(off) != 0 {
		t.Errorf("switched off: %v", off)
	}
	tapRoute(t, bot, 1, "route:test:office")
	wantText(t, lastSent(t, client).message.Text, "office does not work")
	tapRoute(t, bot, 1, "route:test:home")
	wantText(t, lastSent(t, client).message.Text, "home works")
	tapRoute(t, bot, 1, "route:off:gone")
	wantText(t, lastSent(t, client).message.Text, "no longer set up")
	send(t, bot, 1, "/help")
	wantText(t, lastSent(t, client).message.Text, "/routes")
}

func TestVPNFilesInTheChat(t *testing.T) {
	t.Parallel()

	routes := routetest.New(t,
		routetest.Line{Given: &route.Line{Name: "vienna", Kind: route.WireGuard, Problem: domain.RouteProfileInvalid, FileLine: 7}},
		routetest.Line{Name: "oslo", VPN: (&wgtest.Peer{}).Start(t)},
	)
	bot, client, _ := telegramBotWithLimits(t, previewResolver(), func(options *Options) { options.Routes = &app.RouteDesk{Gate: routes.Gate} })
	send(t, bot, 1, "/routes")
	wantText(t, lastSent(t, client).message.Text,
		"1. vienna: WireGuard, cannot be used", "has a mistake", "line 7 of its file", "2. oslo: WireGuard, works", "without effect in its file: PostUp, PostDown, Table")
}

func TestRoutesAreForAdministrators(t *testing.T) {
	t.Parallel()

	proxy := (&proxytest.Proxy{Scheme: "http"}).Start(t)
	routes := routetest.New(t, routetest.Line{Name: "home", Proxy: proxy})
	bot, client, _ := telegramBotWithLimits(t, previewResolver(), func(options *Options) {
		options.Routes = &app.RouteDesk{Gate: routes.Gate}
		options.Users = append(options.Users, User{ID: 77, Role: RoleUser})
	})
	send(t, bot, 77, "/routes")
	wantText(t, lastSent(t, client).message.Text, "administrator")
	for _, data := range []string{"route:off:home", "route:test:home"} {
		tapRoute(t, bot, 77, data)
		wantText(t, lastSent(t, client).message.Text, "administrator")
	}
	if off, _ := routes.Store.SwitchedOffRoutes(t.Context()); len(off) != 0 {
		t.Errorf("a user switched off %v", off)
	}
}

func TestRoutesWithoutRoutes(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	send(t, bot, 1, "/routes")
	wantText(t, lastSent(t, client).message.Text, "No routes are set up")
	tapRoute(t, bot, 1, "route:on:home")
	wantText(t, lastSent(t, client).message.Text, "no longer set up")
}
