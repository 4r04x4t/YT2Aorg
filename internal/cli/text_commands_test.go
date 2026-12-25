package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

var (
	textPlaceholder = regexp.MustCompile(`\{[a-z_]+\}|<[^>\n]*>`)
	textCommand     = regexp.MustCompile("yt2aorg((?: [^\\s`;,()]+)+)")
)

// severalVideos stands for the link that a text gets from the program. Such texts are about
// channels and lists, which need a collection.
const severalVideos = "https://several.example/"

// checkTextCommand reports whether args, the words after "yt2aorg" in a text, are a
// command, and what is wrong with it.
func checkTextCommand(bundle *i18n.Bundle, args []string) (isCommand bool, err error) {
	root := newRootCmd(buildinfo.Info{}, Deps{}, &ui{bundle: bundle, lang: i18n.Fallback})
	root.SetErr(io.Discard)
	cmd, rest, err := root.Find(args)
	if err != nil || cmd == root {
		return false, nil // "yt2aorg" in a sentence
	}
	if !cmd.Runnable() {
		return true, fmt.Errorf("%s does nothing by itself", cmd.CommandPath())
	}
	if err := cmd.ParseFlags(rest); err != nil {
		return true, err
	}
	if several := cmd.CommandPath() == "yt2aorg channels add" || slices.Contains(rest, severalVideos); several && !cmd.Flags().Changed("collection") {
		return true, fmt.Errorf("%s is refused without --collection here", cmd.CommandPath())
	}
	return true, nil
}

// Users copy the commands of a text into a terminal, so each one must exist and lack
// nothing: neither a wrong option nor one without its value.
func TestCommandsInTextsAreComplete(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "core", "i18n", "locales", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, file := range files {
		raw, err := os.ReadFile(file) // #nosec G304 -- a file of the project
		if err != nil {
			t.Fatal(err)
		}
		texts := map[string]string{}
		if err := json.Unmarshal(raw, &texts); err != nil {
			t.Fatal(err)
		}
		for key, text := range texts {
			text = strings.ReplaceAll(text, "{url}", severalVideos)
			for _, found := range textCommand.FindAllStringSubmatch(textPlaceholder.ReplaceAllString(text, "X"), -1) {
				isCommand, err := checkTextCommand(bundle, strings.Fields(found[1]))
				if err != nil {
					t.Errorf("%s, %s: yt2aorg%s: %v", filepath.Base(file), key, found[1], err)
				}
				if isCommand {
					checked++
				}
			}
		}
	}
	if checked < 100 {
		t.Errorf("only %d commands found", checked)
	}
}
