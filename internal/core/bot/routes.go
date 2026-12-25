package bot

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// routeCallback begins the data of the buttons below /routes; what to do and the name of
// the route follow.
const routeCallback = "route:"

// commandRoutes shows the routes to video sites. Routes are set up in config.yaml only.
func (b *Bot) commandRoutes(ctx context.Context, user User, update ports.TelegramUpdate, lang string) error {
	message, err := b.routesMessage(ctx, user, lang, true)
	switch {
	case errors.Is(err, app.ErrAdminOnly):
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.admin_only"))
	case err != nil:
		return err
	}
	return b.replaceMessage(ctx, update.ChatID, 0, message)
}

func (b *Bot) routesMessage(ctx context.Context, user User, lang string, fresh bool) (ports.TelegramMessage, error) {
	list, err := b.routes.List(ctx, user.actor(), fresh)
	if err != nil {
		return ports.TelegramMessage{}, err
	}
	if len(list) == 0 {
		return ports.TelegramMessage{Text: b.t(lang, "bot.routes_none")}, nil
	}
	message := ports.TelegramMessage{}
	lines := []string{b.t(lang, "bot.routes_title")}
	for i, status := range list {
		name := map[string]string{"name": botText(status.Name)}
		lines = append(lines, b.t(lang, "bot.routes_line", map[string]string{
			"number": strconv.Itoa(i + 1), "name": name["name"],
			"kind": b.t(lang, "route.kind."+status.Kind), "state": b.t(lang, "route.state."+string(status.State)),
		}))
		if status.Problem != "" && status.State != domain.RouteIsOff {
			lines = append(lines, "   "+b.t(lang, "route.problem."+string(status.Problem)))
		}
		if status.Line > 0 {
			lines = append(lines, "   "+b.t(lang, "bot.routes_file_line", map[string]string{"line": strconv.Itoa(status.Line)}))
		}
		if len(status.Ignored) > 0 {
			lines = append(lines, "   "+b.t(lang, "bot.routes_ignored", map[string]string{"settings": strings.Join(status.Ignored, ", ")}))
		}
		for _, rest := range status.Rests {
			lines = append(lines, "   "+b.t(lang, "bot.routes_rest", map[string]string{"site": botURL(rest.Site), "time": b.timeLeft(lang, rest.Until)}))
		}
		change, key := "off:", "bot.routes_off_button"
		if status.State == domain.RouteIsOff {
			change, key = "on:", "bot.routes_on_button"
		}
		message.Buttons = append(message.Buttons, []ports.TelegramButton{
			{Text: b.t(lang, "bot.routes_test_button", name), CallbackData: routeCallback + "test:" + status.Name},
			{Text: b.t(lang, key, name), CallbackData: routeCallback + change + status.Name},
		})
	}
	message.Text = strings.Join(append(lines, "", b.t(lang, "bot.routes_note")), "\n")
	return message, nil
}

// callbackRoute tests or switches the route of a button. The desk checks once more who
// has tapped it.
func (b *Bot) callbackRoute(ctx context.Context, user User, update ports.TelegramUpdate, data, lang string) error {
	what, name, _ := strings.Cut(data, ":")
	var err error
	switch what {
	case "test":
		err = b.testRoute(ctx, user, update.ChatID, name, lang)
	case "on", "off":
		if err = b.routes.Switch(ctx, user.actor(), name, what == "on"); err == nil {
			var message ports.TelegramMessage
			if message, err = b.routesMessage(ctx, user, lang, false); err == nil {
				return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID, message)
			}
		}
	default:
		return b.previewExpired(ctx, update, lang)
	}
	switch {
	case errors.Is(err, app.ErrAdminOnly):
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.admin_only"))
	case errors.Is(err, route.ErrUnknownRoute):
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.routes_gone"))
	}
	return err
}

func (b *Bot) testRoute(ctx context.Context, user User, chatID int64, name, lang string) error {
	if !user.actor().Admin() {
		return app.ErrAdminOnly
	}
	values := map[string]string{"name": botText(name)}
	if err := b.sendText(ctx, chatID, b.t(lang, "bot.routes_testing", values)); err != nil {
		return err
	}
	result, err := b.routes.Test(ctx, user.actor(), name, "")
	if err != nil {
		return err
	}
	key := "bot.routes_test_ok"
	values["address"], values["speed"] = firstNonempty(result.Address, "?"), humanBytes(result.BytesPerSecond)
	if !result.OK {
		key, values["problem"] = "bot.routes_test_failed", b.t(lang, "route.problem."+string(result.Problem))
	}
	return b.sendText(ctx, chatID, b.t(lang, key, values))
}
