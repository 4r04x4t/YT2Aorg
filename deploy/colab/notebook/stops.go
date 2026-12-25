package main

import (
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/stops"
)

// otherKinds are the names under which the program reports problems that have another
// key among app.ProblemKeys.
func otherKinds() []string {
	return []string{"age_restricted", "needs_space", "item_ownership_unverified", "unknown"}
}

// notebookTexts are the names of the other texts about stops that the cells use.
func notebookTexts() []string {
	return []string{
		"when.step", "when.step_in", "when.step_later", "when.step_never", "when.over",
		"notebook.failed", "notebook.spam", "notebook.answer", "notebook.began", "notebook.limit", "notebook.saved_off",
	}
}

// stopTexts returns, as a JSON object, what somebody can do in the notebook about every
// problem that the program names, and the other texts about stops. They come from the
// catalogs of the program, so that a new reason has its words here as well.
func stopTexts(language string) (string, error) {
	bundle, err := i18n.Load()
	if err != nil {
		return "", err
	}
	texts, found := stops.Texts{Bundle: bundle, Lang: language}, map[string]string{}
	for _, kind := range append(app.ProblemKeys(), otherKinds()...) {
		if action := texts.NotebookAction(app.ProblemKey(kind)); action != "" {
			found[kind] = action
		}
	}
	for _, name := range notebookTexts() {
		found[name] = bundle.T(language, "stop."+name, nil)
		if found[name] == "stop."+name {
			return "", fmt.Errorf("there is no text stop.%s", name)
		}
	}
	return jsonText(found)
}
