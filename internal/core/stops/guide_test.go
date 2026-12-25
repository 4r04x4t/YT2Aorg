package stops

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

var update = flag.Bool("update", false, "write the guides that list every reason")

// guide is the part of the page "Why it stops" that the catalogs do not hold.
type guide struct {
	file, title, intro                string
	when, whenText                    string
	reasons, reason, server, notebook string
	notHere                           string
	holds                             string
	holdRows                          []string
}

func guides() map[string]guide {
	return map[string]guide{
		"en": {
			file: "why-it-stops.md", title: "Why it stops, and when it goes on",
			intro: "[Magyarul](why-it-stops.hu.md)\n\n" +
				"Whenever YT2Aorg stops or pauses, it says three things: the cause, what you can do, and when it goes on\n" +
				"by itself, or that it does not. You find them in all of these places:\n\n" +
				"- `yt2aorg jobs list` explains the codes of its last column below the list, and `yt2aorg jobs show <id>` one job\n" +
				"- `yt2aorg archive` and `yt2aorg jobs run`, with `--json` in the fields `cause`, `action` and `goes_on`;\n" +
				"  a run that could not begin explains it in `text`\n" +
				"- the log on stderr, in the fields `reason`, `help` and `goes_on`\n" +
				"- the web interface: the overview, the list and the page of the job\n" +
				"- the Telegram bot: the message of the job and `/queue`\n" +
				"- the Google Colab notebook: its screen and `report.txt`",
			when: "When it goes on",
			whenText: "| The job is | It goes on |\n|---|---|\n" +
				"| queued with a time | by itself at that time |\n" +
				"| queued without a time | by itself as soon as it is its turn |\n" +
				"| queued while the queue is on hold | by itself as soon as the problem below is solved |\n" +
				"| waiting for a login (`needs_session`) | by itself as soon as a login that works is saved |\n" +
				"| blocked or failed | not by itself; `yt2aorg jobs retry <id>` or a retry button tries it again |\n" +
				"| skipped | not at all; when the reason is gone, add the link again |\n\n" +
				"`yt2aorg archive`, `yt2aorg jobs run` and the notebook end when they cannot go on. Then nothing goes on by\n" +
				"itself: run the same command, or the same step, again. Exit code 3 of these commands means that videos are left.\n" +
				"An upload that archive.org has refused is sent again only after `yt2aorg jobs retry` with the job ID or the item identifier.",
			reasons: "Every reason", reason: "What happened", server: "What you can do", notebook: "What you can do in Google Colab",
			notHere: "does not happen there",
			holds:   "When the whole queue stands still",
			holdRows: []string{
				"- **archive.org's spam check has refused an upload.** No other video starts, because every further upload could\n" +
					"  make that worse. Send archive.org's answer to info@archive.org. The queue goes on when that job is retried or\n" +
					"  cancelled: `yt2aorg jobs retry <id>` or `yt2aorg jobs cancel <id>`.",
				"- **archive.org rejects the keys, the cookies file cannot be used, or the disk is full.** One video looks again\n" +
					"  every 15 minutes for the keys and every minute for the others. The queue goes on by itself when it is solved.",
				"- **archive.org is too busy during an upload.** The upload waits for up to 24 hours and goes on by itself. Every\n" +
					"  place names the time of the next try.",
				"- **The server was stopped.** Videos that were in work are in the queue again. They go on when the server runs\n" +
					"  again: `yt2aorg serve`.",
				"- **The copy of the queue cannot be written** (`jobs run --backup`). Archiving goes on, and the copy is tried again\n" +
					"  after the next step of a video. Check whether the drive is full or was disconnected.",
				"- **Google ends the Colab session.** That happens after at most 12 hours, often sooner, and without a warning.\n" +
					"  Begin again with step 1. With step 3 the list goes on where it ended, and `report.txt` notes the time.",
			},
		},
		"hu": {
			file: "why-it-stops.hu.md", title: "Miért áll le, és mikor folytatódik",
			intro: "[In English](why-it-stops.md)\n\n" +
				"Amikor a YT2Aorg leáll vagy szünetel, három dolgot mond meg: az okot, azt, hogy mit tehet Ön, és azt, hogy\n" +
				"mikor folytatódik magától, vagy hogy nem folytatódik. Ezeken a helyeken találja meg:\n\n" +
				"- a `yt2aorg jobs list` a lista alatt elmagyarázza az utolsó oszlop kódjait, a `yt2aorg jobs show <azonosító>` pedig egy feladatot\n" +
				"- `yt2aorg archive` és `yt2aorg jobs run`, a `--json` kapcsolóval a `cause`, `action` és `goes_on` mezőben;\n" +
				"  ha a futás el sem kezdődhetett, a `text` mező magyarázza meg\n" +
				"- a stderr kimenetre írt napló `reason`, `help` és `goes_on` mezője (angolul)\n" +
				"- a webes felület: az áttekintés, a lista és a feladat oldala\n" +
				"- a Telegram-bot: a feladat üzenete és a `/queue`\n" +
				"- a Google Colab-jegyzetfüzet: a képernyő és a `report.txt`",
			when: "Mikor folytatódik",
			whenText: "| A feladat | Folytatódik |\n|---|---|\n" +
				"| időponttal vár a sorban | magától, abban az időpontban |\n" +
				"| időpont nélkül vár a sorban | magától, amint sorra kerül |\n" +
				"| vár, miközben a várólista áll | magától, amint az alábbi hiba megoldódott |\n" +
				"| bejelentkezésre vár (`needs_session`) | magától, amint van mentett, működő bejelentkezés |\n" +
				"| elakadt vagy sikertelen | magától nem; a `yt2aorg jobs retry <azonosító>` vagy az újrapróbálás gombja indítja újra |\n" +
				"| kihagyva | egyáltalán nem; ha az ok megszűnt, adja hozzá újra a hivatkozást |\n\n" +
				"A `yt2aorg archive`, a `yt2aorg jobs run` és a jegyzetfüzet véget ér, ha nem tud továbbmenni. Ekkor semmi sem\n" +
				"folytatódik magától: futtassa újra ugyanazt a parancsot vagy lépést. E parancsok 3-as kilépési kódja azt jelenti,\n" +
				"hogy maradtak videók. Amit az archive.org elutasított, azt a program csak akkor küldi el újra, ha lefuttatja a\n" +
				"`yt2aorg jobs retry` parancsot a feladat vagy az elem azonosítójával.",
			reasons: "Minden ok", reason: "Mi történt", server: "Mit tehet", notebook: "Mit tehet a Google Colabban",
			notHere: "ott nem fordul elő",
			holds:   "Ha az egész várólista áll",
			holdRows: []string{
				"- **Az archive.org spamszűrője elutasított egy feltöltést.** Más videó nem indul el, mert minden további feltöltés\n" +
					"  ronthat ezen. Küldje el az archive.org válaszát az info@archive.org címre. A várólista akkor folytatódik, ha azt a\n" +
					"  feladatot újrapróbálják vagy megszakítják: `yt2aorg jobs retry <azonosító>` vagy `yt2aorg jobs cancel <azonosító>`.",
				"- **Az archive.org elutasítja a kulcsokat, a sütifájl nem használható, vagy megtelt a lemez.** Egy videó a kulcsoknál\n" +
					"  15 percenként, a többinél percenként újra megnézi. Ha megoldódott, a várólista magától folytatódik.",
				"- **Az archive.org feltöltés közben túlterhelt.** A feltöltés legfeljebb 24 órát vár, és magától folytatódik. Minden\n" +
					"  hely megmondja a következő próbálkozás idejét.",
				"- **A kiszolgálót leállították.** A félbehagyott videók újra a várólistán vannak. Akkor folytatódnak, ha a kiszolgáló\n" +
					"  újra fut: `yt2aorg serve`.",
				"- **A várólista másolatát nem sikerült kiírni** (`jobs run --backup`). Az archiválás folytatódik, és a másolat a videó\n" +
					"  következő lépése után újra sorra kerül. Nézze meg, nem telt-e meg vagy nem vált-e le a meghajtó.",
				"- **A Google véget vet a Colab-munkamenetnek.** Ez legfeljebb 12 óra után, gyakran hamarabb, figyelmeztetés nélkül\n" +
					"  történik. Kezdje újra az 1. lépéssel. A 3. lépéssel a lista ott folytatódik, ahol abbamaradt, és a `report.txt`\n" +
					"  feljegyzi az időpontot.",
			},
		},
	}
}

func (g guide) page(texts Texts) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n%s\n\n## %s\n\n%s\n\n## %s\n\n%s\n\n", g.title, g.intro, g.when, g.whenText, g.holds, strings.Join(g.holdRows, "\n"))
	fmt.Fprintf(&out, "## %s\n\n| | %s | %s | %s |\n|---|---|---|---|\n", g.reasons, g.reason, g.server, g.notebook)
	cell := func(text string) string {
		text = strings.NewReplacer("|", "\\|", "{site}", "<site>", "{id}", texts.text("stop.list.id", nil)).Replace(strings.Join(strings.Fields(text), " "))
		// Outside of a command, a word in angle brackets would vanish.
		parts := strings.Split(text, "`")
		for i := 0; i < len(parts); i += 2 {
			parts[i] = strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(parts[i])
		}
		return strings.Join(parts, "`")
	}
	for _, key := range app.ProblemKeys() {
		action := texts.text("stop."+key+".do", nil)
		notebook := g.notHere
		if !slices.Contains(NotInNotebook(), key) {
			notebook = texts.NotebookAction(key)
		}
		fmt.Fprintf(&out, "| `%s` | %s | %s | %s |\n", kindOf(key), cell(texts.Cause(key)), cell(action), cell(notebook))
	}
	return out.String()
}

// The guides list every reason with the words of the program, in both languages.
func TestTheGuidesListEveryReason(t *testing.T) {
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	all := guides()
	for _, lang := range i18n.Supported() {
		page, ok := all[lang]
		if !ok {
			t.Errorf("there is no guide in %s", lang)
			continue
		}
		want := page.page(Texts{Bundle: bundle, Lang: lang})
		path := filepath.Join("..", "..", "..", "docs", "user", page.file)
		if *update {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil { // #nosec G306 -- a published file
				t.Fatal(err)
			}
		}
		got, err := os.ReadFile(path) // #nosec G304 -- a file of the project
		if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != want {
			t.Errorf("docs/user/%s is out of date (%v). Run: go test ./internal/core/stops -run Guides -update", page.file, err)
		}
	}
}
