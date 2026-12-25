package ytdlp

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a fake yt-dlp: when fakeEnv names a config
// file, TestMain behaves like yt-dlp instead of running the tests. This works
// the same on Linux, macOS, FreeBSD and Windows.
const (
	fakeEnv       = "YT2AORG_FAKE_YTDLP"
	fakeChildEnv  = "YT2AORG_FAKE_YTDLP_CHILD"
	fakeFFmpegEnv = "YT2AORG_FAKE_FFMPEG"
)

// fakeResponse is what the fake yt-dlp does for one call.
type fakeResponse struct {
	Stdout  string            `json:"stdout"`
	Stderr  string            `json:"stderr"`
	Exit    int               `json:"exit"`
	Files   map[string]string `json:"files"`   // written into the -P directory
	Remove  []string          `json:"remove"`  // removed from the -P directory
	Sleep   string            `json:"sleep"`   // time.Duration to sleep before exiting
	PidFile string            `json:"pidFile"` // start a sleeping child, write its pid here
	EchoEnv string            `json:"echoEnv"` // print this environment variable to stdout
	// Interrupted files are written when an interrupt ends the sleep.
	Interrupted map[string]string `json:"interrupted"`
	// Deaf makes the sleep ignore interrupts.
	Deaf bool `json:"deaf"`
}

// fakeConfig selects a response by the URL (the argument after "--").
type fakeConfig struct {
	Log     string                  `json:"log"` // one JSON array of arguments per line
	Default fakeResponse            `json:"default"`
	ByURL   map[string]fakeResponse `json:"byURL"`
	// NoFormats, when set, answers every call with --ignore-no-formats-error.
	NoFormats *fakeResponse `json:"noFormats"`
	// Loaded, when set, answers every call with --load-info-json.
	Loaded *fakeResponse `json:"loaded"`
}

func TestMain(m *testing.M) {
	if pidFile := os.Getenv(fakeChildEnv); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(fmt.Sprint(os.Getpid())), 0o600) //nolint:gosec // test helper, path from the test
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if cfg := os.Getenv(fakeLiveEnv); cfg != "" {
		os.Exit(fakeLiveMain(cfg, os.Args[1:]))
	}
	if cfg := os.Getenv(fakeFFmpegEnv); cfg != "" {
		os.Exit(fakeFFmpegMain(cfg, os.Args[1:]))
	}
	if cfg := os.Getenv(fakeEnv); cfg != "" {
		os.Exit(fakeMain(cfg, os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakeFFmpegConfig struct {
	Log      string `json:"log"`
	Segments int    `json:"segments"`
	Exit     int    `json:"exit"`
	Stderr   string `json:"stderr"`
	Sleep    string `json:"sleep"`
	Output   []byte `json:"output"` // what the last argument, a file, gets
}

func fakeFFmpegMain(cfgPath string, args []string) int {
	data, err := os.ReadFile(cfgPath) //nolint:gosec // test helper reads its own config
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake ffmpeg:", err)
		return 99
	}
	var cfg fakeFFmpegConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintln(os.Stderr, "fake ffmpeg:", err)
		return 99
	}
	if err := fakeLog(cfg.Log, args); err != nil {
		return 99
	}
	if err := fakeLogEnvironment(cfg.Log); err != nil {
		return 99
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	if len(args) > 0 && cfg.Segments > 0 {
		pattern := args[len(args)-1]
		for sequence := 1; sequence <= cfg.Segments; sequence++ {
			path := fmt.Sprintf(pattern, sequence)
			if err := os.WriteFile(path, []byte(fmt.Sprintf("segment-%d", sequence)), 0o600); err != nil { //nolint:gosec // test path
				return 99
			}
		}
	}
	if len(args) > 0 && cfg.Output != nil {
		if err := os.WriteFile(args[len(args)-1], cfg.Output, 0o600); err != nil { //nolint:gosec // test path
			return 99
		}
	}
	fmt.Fprint(os.Stderr, cfg.Stderr)
	if cfg.Sleep != "" {
		duration, err := time.ParseDuration(cfg.Sleep)
		if err != nil {
			return 99
		}
		time.Sleep(duration)
	}
	return cfg.Exit
}

func fakeMain(cfgPath string, args []string) int {
	data, err := os.ReadFile(cfgPath) //nolint:gosec // test helper reads its own config
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	var cfg fakeConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	if err := fakeLog(cfg.Log, args); err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	if err := fakeLogEnvironment(cfg.Log); err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	for kind, flag := range map[string]string{"config": "--config-locations", "info": "--load-info-json"} {
		if err := fakeLogConfig(cfg.Log, kind, argValue(args, flag)); err != nil {
			fmt.Fprintln(os.Stderr, "fake:", err)
			return 99
		}
	}
	if err := fakeUseCookies(cfg.Log, argValue(args, "--cookies")); err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	resp, ok := cfg.ByURL[args[len(args)-1]]
	if !ok {
		resp = cfg.Default
	}
	if cfg.NoFormats != nil && slices.Contains(args, "--ignore-no-formats-error") {
		resp = *cfg.NoFormats
	}
	if cfg.Loaded != nil && slices.Contains(args, "--load-info-json") {
		resp = *cfg.Loaded
	}
	if err := fakeAct(resp, argValue(args, "-P")); err != nil {
		fmt.Fprintln(os.Stderr, "fake:", err)
		return 99
	}
	return resp.Exit
}

func fakeLog(path string, args []string) error {
	if path == "" {
		return nil
	}
	line, err := json.Marshal(args)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // test helper
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// fakeLogEnvironment records the environment the fake process received.
func fakeLogEnvironment(log string) error {
	if log == "" {
		return nil
	}
	return fakeLog(log+".env", os.Environ())
}

// fakeConfigFile is a yt-dlp config file the fake was given, as it was while
// the fake ran.
type fakeConfigFile struct {
	Path    string
	Content string
	Mode    os.FileMode
}

// fakeLogConfig records the file named by --config-locations or a similar
// option, which the Runner deletes once the call ends.
func fakeLogConfig(log, kind, path string) error {
	if log == "" || path == "" {
		return nil
	}
	content, err := os.ReadFile(path) //nolint:gosec // test helper reads the file it was given
	if err != nil {
		return err
	}
	st, err := os.Stat(path) //nolint:gosec // test helper stats the file it was given
	if err != nil {
		return err
	}
	return fakeLog(log+"."+kind, []string{path, string(content), fmt.Sprint(uint32(st.Mode().Perm()))})
}

func fakeAct(resp fakeResponse, dir string) error {
	for name, content := range resp.Files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil { //nolint:gosec // test helper, names from the test
			return err
		}
	}
	for _, name := range resp.Remove {
		if err := os.Remove(filepath.Join(dir, name)); err != nil { //nolint:gosec // test helper, names from the test
			return err
		}
	}
	if resp.PidFile != "" {
		child := exec.Command(os.Args[0]) //nolint:gosec // test helper starts itself
		child.Env = append(os.Environ(), fakeChildEnv+"="+resp.PidFile)
		if err := child.Start(); err != nil {
			return err
		}
	}
	fmt.Fprint(os.Stdout, resp.Stdout)
	if resp.EchoEnv != "" {
		fmt.Fprint(os.Stdout, os.Getenv(resp.EchoEnv))
	}
	fmt.Fprint(os.Stderr, resp.Stderr)
	if resp.Sleep != "" {
		d, err := time.ParseDuration(resp.Sleep)
		if err != nil {
			return err
		}
		return fakeSleepAsTold(resp, dir, d)
	}
	return nil
}

// fakeSleepAsTold sleeps for d, or until an interrupt that resp reacts to.
func fakeSleepAsTold(resp fakeResponse, dir string, d time.Duration) error {
	interrupts := make(chan os.Signal, 1)
	if len(resp.Interrupted) > 0 || resp.Deaf {
		signal.Notify(interrupts, os.Interrupt)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return nil
		case <-interrupts:
			if !resp.Deaf {
				return fakeAct(fakeResponse{Files: resp.Interrupted}, dir)
			}
		}
	}
}

// argValue returns the value after flag, or "".
func argValue(args []string, flag string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// fake is a configured fake yt-dlp for one test.
type fake struct {
	t   *testing.T
	log string
}

// newFake writes cfg and returns a Runner that runs the fake yt-dlp.
func newFake(t *testing.T, cfg fakeConfig, opts Options) (*Runner, *fake) {
	t.Helper()
	dir := t.TempDir()
	cfg.Log = filepath.Join(dir, "calls.jsonl")
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "fake.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	opts.Binary = os.Args[0]
	// The race detector sleeps a second at exit by default; skip that in the fake.
	opts.Env = append(opts.Env, fakeEnv+"="+cfgPath, "GORACE=atexit_sleep_ms=0")
	return New(opts), &fake{t: t, log: cfg.Log}
}

// configs returns the config files given to the calls made so far.
func (f *fake) configs() []fakeConfigFile { return f.privateFiles("config") }

// privateFiles returns the files of one kind given to the calls made so far.
func (f *fake) privateFiles(kind string) []fakeConfigFile {
	f.t.Helper()
	var out []fakeConfigFile
	for _, rec := range f.readLog(f.log + "." + kind) {
		var mode uint32
		if _, err := fmt.Sscan(rec[2], &mode); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, fakeConfigFile{Path: rec[0], Content: rec[1], Mode: os.FileMode(mode)})
	}
	return out
}

// calls returns the arguments of every call made so far.
func (f *fake) calls() [][]string {
	f.t.Helper()
	return f.readLog(f.log)
}

// readLog reads one JSON string array per line from path.
func (f *fake) readLog(path string) [][]string {
	f.t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test helper reads its own log
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, args)
	}
	return out
}
