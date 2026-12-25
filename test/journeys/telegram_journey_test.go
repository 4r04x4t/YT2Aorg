//go:build journeys && linux

package journeys

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The people who write to the bot.
const (
	admin    = 4001
	member   = 4002
	stranger = 6666
)

// TestTelegramBot sends a link to the bot, presses Archive and gets the link
// to the item. Someone who is not on the list gets no answer at all.
func TestTelegramBot(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id, private = "chatVideo_1", "chatVideo_2"
		w.site.publish(video{id: id, title: "From the chat"}, video{id: private, title: "Of a stranger"})
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  users:",
			fmt.Sprintf("    - {id: %d, role: admin}", admin), fmt.Sprintf("    - {id: %d, role: user}", member))...)
		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)
		w.expect("the first lines of the server", server.out.String(), "Telegram bot: on (2 allowlisted user(s))")

		w.telegram.say(stranger, watchURL(private))
		w.telegram.say(stranger, "/start")
		w.telegram.say(member, "Please keep this one: https://youtu.be/"+id+"?si=personal")

		var preview message
		w.eventually(time.Minute, "a preview with an Archive button", func() (err error) {
			if preview, err = w.telegram.find(member, "From the chat"); err == nil {
				_, err = preview.archiveButton()
			}
			return err
		})
		w.pressArchive(member, preview)
		w.eventually(2*time.Minute, "the link to the item", func() error {
			_, err := w.telegram.find(member, "https://archive.org/details/youtube-"+id)
			return err
		})
		checkItem(w, "youtube-"+id, id)

		checkOtherSites(w)

		if shown := w.telegram.chat(stranger); len(shown) > 0 {
			t.Errorf("a stranger got an answer: %+v", shown)
		}
		if w.site.count(private) > 0 {
			t.Error("the stranger's link was looked up")
		}
		server.stop()
		for _, secret := range []string{botToken, secretKey} {
			if strings.Contains(server.out.String(), secret) {
				t.Errorf("the log of the server contains a secret:\n%s", server.out)
			}
		}
		if _, err := w.telegram.find(admin, id); err == nil {
			t.Error("the admin was told about a job of someone else")
		}
	})
}

func (w *world) pressArchive(user int64, preview message) {
	w.t.Helper()
	b, err := preview.archiveButton()
	if err != nil {
		w.t.Fatal(err)
	}
	w.telegram.press(user, preview, b)
}

// checkOtherSites sends the link of an unknown site. Only an admin may do that.
func checkOtherSites(w *world) {
	w.t.Helper()
	const link = "https://" + siteHost + "/files/concert.mp4"
	w.site.mu.Lock()
	w.site.pages["/files/concert.mp4"] = func(rw http.ResponseWriter, r *http.Request) {
		http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
	}
	w.site.mu.Unlock()
	w.telegram.say(member, link)
	w.eventually(time.Minute, "a refusal for the member", func() error {
		_, err := w.telegram.find(member, siteHost)
		return err
	})
	w.telegram.say(admin, link)
	var preview message
	w.eventually(time.Minute, "a preview for the admin", func() (err error) {
		preview, err = w.telegram.find(admin, "concert")
		if err == nil {
			_, err = preview.archiveButton()
		}
		return err
	})
	w.pressArchive(admin, preview)
	var last string
	w.eventually(time.Minute, "an end of the admin's job", func() error {
		shown := w.telegram.chat(admin)
		last = shown[len(shown)-1].text
		if last == preview.text || strings.HasPrefix(last, "Queued") || !strings.Contains(last, "archive.org") && !strings.Contains(last, "attention") {
			return errors.New(last)
		}
		return nil
	})
	for _, user := range []int64{member, admin} {
		for _, m := range w.telegram.chat(user) {
			w.t.Logf("%d sees: %s", user, strings.ReplaceAll(m.text, "\n", " | "))
		}
	}
	if !strings.Contains(last, "https://archive.org/details/generic-concert") {
		w.t.Errorf("the admin's job ended with: %s", last)
	}
	checkVideo(w, "generic-concert", "concert.mp4")
}
