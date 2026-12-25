//go:build journeys && linux

package journeys

import (
	"embed"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

//go:embed all:testdata/colab
var colabFiles embed.FS

// colab is Google Colab: machines that Google lends for one session, and what
// stays when a machine is gone, which is the user's Google Drive and Secrets.
type colab struct {
	w        *world
	python   string
	notebook string
	// name tells sessions apart that run at the same time.
	name string
	// machine is the disk of the machine that is lent now.
	machine string
	// drive is the user's Google Drive, "" when access to it is declined.
	drive   string
	secrets map[string]any
	// files are what the user picks in the file chooser.
	files map[string]string
	// paths are files for the chooser that are no text, by their names.
	paths map[string]string
	runs  int
}

// step is a cell that the user runs. See testdata/colab/run_notebook.py.
type step struct {
	Cell    string         `json:"cell"`
	Code    string         `json:"code,omitempty"`
	Form    map[string]any `json:"form,omitempty"`
	Answers []string       `json:"answers,omitempty"`
	StopAt  string         `json:"stop_at,omitempty"`
}

// colabJourney is a journey in the notebook, which needs a Jupyter kernel.
func colabJourney(t *testing.T, notebook string, story func(*world, *colab)) {
	t.Helper()
	if os.Getenv(sandboxEnv) == "" && jupyter() == "" {
		const reason = "the notebooks need Python with the package ipykernel; " + jupyterEnv + " can name one"
		if os.Getenv(requiredEnv) != "" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	journey(t, 8*time.Minute, func(w *world) {
		story(w, newColab(w, filepath.Join(w.kit, deployDir, "colab", notebook)))
	})
}

// newColab opens the notebook. The user has stored valid keys.
func newColab(w *world, notebook string) *colab {
	w.t.Helper()
	files, err := fs.Sub(colabFiles, "testdata/colab")
	if err == nil {
		err = os.CopyFS(filepath.Join(w.dir, "colab"), files)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	c := &colab{w: w, name: "first", notebook: notebook, files: map[string]string{}, paths: map[string]string{},
		drive: filepath.Join(w.dir, "google-drive"), python: jupyter()}
	if err := os.MkdirAll(c.drive, 0o700); err != nil {
		w.t.Fatal(err)
	}
	c.useKeys(accessKey, secretKey)
	c.newMachine()
	return c
}

// jupyter returns the Python that prepareKit found, or "".
func jupyter() string {
	python, err := os.ReadFile(filepath.Join(os.Getenv(kitEnv), jupyterFile)) // #nosec G304 G703 -- a file of the kit
	if err != nil {
		return ""
	}
	return string(python)
}

// findJupyter looks for a Python that has a kernel for notebooks.
func findJupyter() string {
	python := os.Getenv(jupyterEnv)
	if python == "" {
		python = "python3"
	}
	python, err := exec.LookPath(python)
	if err != nil {
		return ""
	}
	if err := exec.Command(python, "-c", "import ipykernel, jupyter_client").Run(); err != nil { // #nosec G204 G702 -- named by the person who runs the test
		return ""
	}
	return python
}

// useKeys stores the keys in the Secrets of Colab.
func (c *colab) useKeys(access, secret string) {
	c.secrets = map[string]any{
		"IA_ACCESS_KEY_ID":     map[string]any{"value": access, "access": true},
		"IA_SECRET_ACCESS_KEY": map[string]any{"value": secret, "access": true},
	}
}

// newMachine throws the old machine away with everything on it. The settings on
// the new one only shorten the pauses, see quickServer.
func (c *colab) newMachine() {
	c.w.t.Helper()
	c.runs++
	if c.machine != "" {
		if err := os.RemoveAll(c.machine); err != nil {
			c.w.t.Fatal(err)
		}
	}
	c.machine = filepath.Join(c.w.home, "content-"+c.name)
	home := filepath.Join(c.machine, "yt2aorg")
	if err := os.MkdirAll(home, 0o700); err != nil {
		c.w.t.Fatal(err)
	}
	settings := strings.Join(quickServer()[1:], "\n") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(settings), 0o600); err != nil {
		c.w.t.Fatal(err)
	}
}

// again opens the notebook once more, on a second machine, while the first one goes
// on. Google Drive and the Secrets are the same.
func (c *colab) again() *colab {
	c.w.t.Helper()
	other := *c
	other.name, other.machine = "second", ""
	other.newMachine()
	return &other
}

// start opens a session on the machine and runs steps one after another.
func (c *colab) start(steps ...step) *process {
	c.w.t.Helper()
	c.runs++
	write := func(name string, value any) string {
		content, err := json.Marshal(value)
		if err != nil {
			c.w.t.Fatal(err)
		}
		path := filepath.Join(c.w.dir, c.name+"-"+name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			c.w.t.Fatal(err)
		}
		return path
	}
	stepsFile := write("steps.json", steps)
	userFile := write("colab-user.json", map[string]any{"secrets": c.secrets, "drive": c.drive, "files": c.files, "paths": c.paths})
	// The process namespace is the machine: when its first process is killed,
	// everything on it stops in the same moment.
	cmd := exec.Command("sh", "-c", `"$@"; exit $?`, "sh", c.python, filepath.Join(c.w.dir, "colab", "run_notebook.py"),
		c.notebook, stepsFile, c.executed()) // #nosec G204 -- fixed command
	cmd.Dir = c.machine
	cmd.Env = append(c.w.userEnvironment(), "COLAB_USER="+userFile, "PYTHONPATH="+filepath.Join(c.w.dir, "colab"),
		"SSL_CERT_FILE="+filepath.Join(c.w.dir, bundleFile), "PYDEVD_DISABLE_FILE_VALIDATION=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWPID}
	return c.w.launch("notebook of the "+c.name+" session", cmd)
}

// executed is where the notebook with its outputs goes.
func (c *colab) executed() string { return filepath.Join(c.w.dir, c.name+"-executed.ipynb") }

// run runs steps to their end and returns what each of them showed.
func (c *colab) run(steps ...step) []string {
	c.w.t.Helper()
	p := c.start(steps...)
	watched := c.watchArguments()
	if code := p.wait(commandLimit); code != 0 {
		c.w.t.Fatalf("the notebook ended with %d:\n%s", code, p.out)
	}
	watched()
	return c.finished(p, len(steps))
}

// finished returns what each of the steps of a session showed. No step may show
// what only programmers understand, or tell people to use a terminal.
func (c *colab) finished(p *process, steps int) []string {
	c.w.t.Helper()
	c.checkKeysStaySecret(p)
	shown := screens(c.w, p, steps)
	for i, screen := range shown {
		if strings.HasPrefix(screen, "variables") {
			continue // not a step of the notebook
		}
		for _, word := range []string{"Traceback", "Error:", "--cookies", "--proxy", "yt2aorg jobs", "yt2aorg setup", "yt-dlp exited", "exit status"} {
			if strings.Contains(screen, word) {
				c.w.t.Errorf("step %d shows %q:\n%s", i+1, word, screen)
			}
		}
	}
	return shown
}

// variables is the list that Colab shows beside the notebook, and the
// environment that every program started by the user gets.
func variables() step {
	return step{Cell: "variables", Code: "import os\n" +
		"print('\\n'.join(f'{name} = {value!r}' for name, value in list(globals().items()) if name[0] != '_'))\n" +
		"print(dict(os.environ))"}
}

// screens splits the output of run_notebook.py into the steps.
func screens(w *world, p *process, want int) []string {
	w.t.Helper()
	var shown []string
	// Each step begins with "===== name" and ends with "===== name: status". The
	// kernel may say something before the first.
	for i, part := range strings.Split("\n"+p.out.String(), "\n===== ")[1:] {
		if i%2 == 0 {
			shown = append(shown, part)
		} else {
			shown[len(shown)-1] += "\n" + part
		}
	}
	if len(shown) != want {
		w.t.Fatalf("%d of %d steps were run:\n%s", len(shown), want, p.out)
	}
	w.t.Logf("the notebook showed:\n%s", p.out)
	return shown
}

// keys are all words that must not be seen anywhere.
func (c *colab) keys() []string {
	found := []string{accessKey, secretKey}
	for _, secret := range c.secrets {
		if values, ok := secret.(map[string]any); ok {
			found = append(found, values["value"].(string))
		}
	}
	return found
}

// checkKeysStaySecret looks for the keys in the notebook with its outputs, on
// the machine and in the user's Google Drive.
func (c *colab) checkKeysStaySecret(p *process) {
	c.w.t.Helper()
	look := func(where string, content []byte) {
		for _, key := range c.keys() {
			if strings.Contains(string(content), key) {
				c.w.t.Errorf("%s contains the key %s", where, key)
			}
		}
	}
	look("the output", []byte(p.out.String()))
	content, err := os.ReadFile(c.executed())
	if err != nil {
		c.w.t.Fatal(err)
	}
	look("the executed notebook", content)
	for _, dir := range []string{c.machine, c.drive} {
		if dir != "" {
			c.eachFile(dir, look)
		}
	}
}

// eachFile calls look with every file below dir.
func (c *colab) eachFile(dir string, look func(name string, content []byte)) {
	c.w.t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		c.w.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := root.ReadFile(path)
		look(filepath.Join(dir, path), content)
		return err
	})
	if err != nil {
		c.w.t.Error(err)
	}
}

// watchArguments looks at the arguments of all running programs until the
// returned function is called. Every user of a computer can see them.
func (c *colab) watchArguments() func() {
	c.w.t.Helper()
	stop, stopped := make(chan struct{}), make(chan struct{})
	seen := map[string]bool{}
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			lines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
			for _, path := range lines {
				content, _ := os.ReadFile(path) // #nosec G304 -- a process of this sandbox
				for _, key := range c.keys() {
					if strings.Contains(string(content), key) {
						seen[strings.ReplaceAll(string(content), "\x00", " ")] = true
					}
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
		for command := range seen {
			c.w.t.Errorf("a key is an argument of a program: %s", command)
		}
	}
}
