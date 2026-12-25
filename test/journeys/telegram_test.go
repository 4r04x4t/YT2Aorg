//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// telegram is the Bot API with long polling.
type telegram struct {
	mu       sync.Mutex
	changed  chan struct{} // closed and replaced for every new update
	updates  []map[string]any
	messages []*message
	nextID   int
	// confirmed is the first update that the bot has not confirmed yet. It asks
	// for the next ones, and earlier ones are never sent again.
	confirmed int
}

// message is what the bot shows in a chat. The bot edits its messages.
type message struct {
	id      int
	chat    int64
	text    string
	buttons []button
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

func newTelegram() *telegram { return &telegram{changed: make(chan struct{}), nextID: 100} }

// say sends a text from a user to the bot in their private chat.
func (g *telegram) say(user int64, text string) {
	g.push("message", map[string]any{
		"message_id": 1, "date": time.Now().Unix(), "text": text,
		"from": person(user), "chat": map[string]any{"id": user, "type": "private"},
	})
}

// press taps a button of a message.
func (g *telegram) press(user int64, m message, b button) {
	g.push("callback_query", map[string]any{
		"id": strconv.FormatInt(time.Now().UnixNano(), 10), "from": person(user), "chat_instance": "1", "data": b.Data,
		"message": map[string]any{
			"message_id": m.id, "date": time.Now().Unix(), "text": m.text,
			"chat": map[string]any{"id": m.chat, "type": "private"},
		},
	})
}

func person(id int64) map[string]any {
	return map[string]any{"id": id, "is_bot": false, "first_name": "User", "language_code": "en"}
}

func (g *telegram) push(kind string, content map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.updates = append(g.updates, map[string]any{"update_id": 1000 + len(g.updates), kind: content})
	close(g.changed)
	g.changed = make(chan struct{})
}

// chat returns what the user sees in the chat with the bot now.
func (g *telegram) chat(user int64) []message {
	g.mu.Lock()
	defer g.mu.Unlock()
	var shown []message
	for _, m := range g.messages {
		if m.chat == user {
			shown = append(shown, *m)
		}
	}
	return shown
}

// find returns the first message to user whose text contains text.
func (g *telegram) find(user int64, text string) (message, error) {
	shown := g.chat(user)
	for _, m := range shown {
		if strings.Contains(m.text, text) {
			return m, nil
		}
	}
	return message{}, fmt.Errorf("no message with %q in the chat %+v", text, shown)
}

// archiveButton returns the button that starts archiving.
func (m message) archiveButton() (button, error) {
	for _, b := range m.buttons {
		if strings.Contains(b.Text, "Archive") {
			return b, nil
		}
	}
	return button{}, fmt.Errorf("no Archive button under %q, only %+v", m.text, m.buttons)
}

func (g *telegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+botToken+"/")
	if !ok {
		answer(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	_ = r.ParseMultipartForm(1 << 20) // #nosec G120 -- limited above; methods without parameters have no form
	switch method {
	case "getUpdates":
		g.serveUpdates(w, r)
	case "sendMessage", "editMessageText":
		g.showMessage(w, r, method == "editMessageText")
	case "deleteWebhook", "answerCallbackQuery", "setMyCommands":
		answer(w, http.StatusOK, true)
	case "getMe":
		answer(w, http.StatusOK, map[string]any{"id": 123456, "is_bot": true, "first_name": "Bot", "username": "journeys_bot"})
	default:
		answer(w, http.StatusNotFound, "Not Found: method not found")
	}
}

func answer(w http.ResponseWriter, status int, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status != http.StatusOK {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": status, "description": result})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

// serveUpdates waits like Telegram until there is something new.
func (g *telegram) serveUpdates(w http.ResponseWriter, r *http.Request) {
	offset, _ := strconv.Atoi(r.FormValue("offset"))
	seconds, _ := strconv.Atoi(r.FormValue("timeout"))
	deadline := time.After(time.Duration(seconds) * time.Second)
	for {
		g.mu.Lock()
		changed := g.changed
		pending := []map[string]any{}
		g.confirmed = max(g.confirmed, offset)
		for _, update := range g.updates {
			if id, _ := update["update_id"].(int); id >= g.confirmed {
				pending = append(pending, update)
			}
		}
		g.mu.Unlock()
		if len(pending) > 0 {
			answer(w, http.StatusOK, pending)
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-deadline:
			answer(w, http.StatusOK, pending)
			return
		}
	}
}

func (g *telegram) showMessage(w http.ResponseWriter, r *http.Request, edit bool) {
	chat, _ := strconv.ParseInt(r.FormValue("chat_id"), 10, 64)
	var markup struct {
		Rows [][]button `json:"inline_keyboard"`
	}
	if raw := r.FormValue("reply_markup"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &markup); err != nil {
			answer(w, http.StatusBadRequest, "Bad Request: can't parse reply keyboard markup JSON object")
			return
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	shown := &message{id: g.nextID, chat: chat}
	if edit {
		id, _ := strconv.Atoi(r.FormValue("message_id"))
		at := slices.IndexFunc(g.messages, func(m *message) bool { return m.id == id && m.chat == chat })
		if at < 0 {
			answer(w, http.StatusBadRequest, "Bad Request: message to edit not found")
			return
		}
		shown = g.messages[at]
	} else {
		g.nextID++
		g.messages = append(g.messages, shown)
	}
	shown.text, shown.buttons = r.FormValue("text"), slices.Concat(markup.Rows...)
	answer(w, http.StatusOK, map[string]any{
		"message_id": shown.id, "date": time.Now().Unix(), "text": shown.text,
		"chat": map[string]any{"id": chat, "type": "private"},
	})
}
