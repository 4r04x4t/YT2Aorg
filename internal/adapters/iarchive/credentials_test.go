package iarchive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	testAccess = "AKtestaccess123"
	testSecret = "SKtestsecret456"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func writeFile(t *testing.T, dir, name, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadCredentials(t *testing.T) {
	dir := t.TempDir()
	good := writeFile(t, dir, "ia.ini", "; comment\n[general]\nscreenname = x\n\n[s3]\naccess = "+testAccess+"\n# c\nsecret= "+testSecret+"  \n\n[cookies]\nlogged-in-user = someone\n", 0o600)
	noKeys := writeFile(t, dir, "empty.ini", "[s3]\naccess = \n", 0o600)
	onlyAccess := writeFile(t, dir, "partial.ini", "[s3]\naccess = a\n", 0o600)
	missing := filepath.Join(dir, "missing.ini")

	tests := []struct {
		name       string
		env        map[string]string
		paths      []string
		wantAccess string
		wantSource string
		wantErr    error
	}{
		{
			name:       "env wins over file",
			env:        map[string]string{"IA_ACCESS_KEY_ID": "envA", "IA_SECRET_ACCESS_KEY": "envS"},
			paths:      []string{good},
			wantAccess: "envA",
			wantSource: SourceEnv,
		},
		{
			name:       "first existing file",
			paths:      []string{missing, good, noKeys},
			wantAccess: testAccess,
			wantSource: good,
		},
		{name: "partial env falls back to file", env: map[string]string{"IA_ACCESS_KEY_ID": "envA"}, paths: []string{good}, wantAccess: testAccess, wantSource: good},
		{name: "partial env without file", env: map[string]string{"IA_ACCESS_KEY_ID": "envA"}, paths: []string{missing}, wantErr: ErrNoCredentials},
		{name: "partial env secret only", env: map[string]string{"IA_SECRET_ACCESS_KEY": "envS"}, wantErr: ErrNoCredentials},
		{name: "no file", paths: []string{missing}, wantErr: ErrNoCredentials},
		{name: "no paths", wantErr: ErrNoCredentials},
		{name: "file without keys", paths: []string{noKeys, good}, wantErr: ErrNoCredentials},
		{name: "file with access only", paths: []string{onlyAccess}, wantErr: ErrNoCredentials},
		{name: "empty path skipped", paths: []string{"", good}, wantAccess: testAccess, wantSource: good},
		{name: "directory is an error", paths: []string{dir}, wantErr: errAny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := LoadCredentials(envMap(tt.env), tt.paths)
			if tt.wantErr != nil {
				if err == nil || (tt.wantErr != errAny && !errors.Is(err, tt.wantErr)) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				assertNoSecret(t, err.Error())
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.AccessKey != tt.wantAccess || c.SecretKey == "" {
				t.Errorf("got access %q", c.AccessKey)
			}
			if c.Source != tt.wantSource {
				t.Errorf("Source = %q, want %q", c.Source, tt.wantSource)
			}
			if c.InsecureFile {
				t.Error("0600 file must not be flagged")
			}
		})
	}
}

func TestLoadCredentialsPartialEnvHint(t *testing.T) {
	_, err := LoadCredentials(envMap(map[string]string{EnvSecretKey: "envS"}), nil)
	if !errors.Is(err, ErrNoCredentials) || !strings.Contains(err.Error(), "only one of") {
		t.Errorf("err = %v, want a hint about the lone variable", err)
	}
	assertNoSecret(t, err.Error())
	if strings.Contains(err.Error(), "envS") {
		t.Error("error leaks the variable's value")
	}
}

// errAny matches any non-nil error in table tests.
var errAny = errors.New("any error")

func TestLoadCredentialsInsecureFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions only")
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644} {
		t.Run(mode.String(), func(t *testing.T) {
			p := writeFile(t, t.TempDir(), "ia.ini", "[s3]\naccess=a\nsecret=s\n", mode)
			c, err := LoadCredentials(envMap(nil), []string{p})
			if err != nil {
				t.Fatal(err)
			}
			if !c.InsecureFile {
				t.Errorf("mode %v should be flagged as insecure", mode)
			}
		})
	}
}

func TestDefaultConfigPaths(t *testing.T) {
	got := DefaultConfigPaths(envMap(map[string]string{"IA_CONFIG_FILE": "/x/ia.ini"}), "/home/u")
	want := []string{
		"/x/ia.ini",
		filepath.Join("/home/u", ".config", "internetarchive", "ia.ini"),
		filepath.Join("/home/u", ".config", "ia.ini"),
		filepath.Join("/home/u", ".ia"),
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := DefaultConfigPaths(envMap(nil), ""); len(got) != 0 {
		t.Errorf("no home and no env: got %v", got)
	}
}

func TestCredentialsRedacted(t *testing.T) {
	c := Credentials{AccessKey: testAccess, SecretKey: testSecret, Source: "env"}
	for _, verb := range []string{"%v", "%+v", "%s", "%#v", "%q"} {
		out := fmt.Sprintf(verb, c)
		assertNoSecret(t, out)
		if !strings.Contains(out, "****") {
			t.Errorf("%s: %q not redacted", verb, out)
		}
		out = fmt.Sprintf(verb, &c)
		assertNoSecret(t, out)
	}
	if (Credentials{}).String() == "" {
		t.Error("empty credentials should still print something")
	}
	if !strings.Contains((Credentials{}).String(), "empty") {
		t.Error("empty credentials should say so")
	}
}

func assertNoSecret(t *testing.T, s string) {
	t.Helper()
	for _, secret := range []string{testAccess, testSecret} {
		if strings.Contains(s, secret) {
			t.Fatalf("output leaks a secret: %q", s)
		}
	}
}

// TestLoadCredentialsTrimsEnvironment covers keys read from a file with a
// trailing newline, which HTTP headers cannot carry.
func TestLoadCredentialsTrimsEnvironment(t *testing.T) {
	env := map[string]string{EnvAccessKey: testAccess + "\n", EnvSecretKey: " " + testSecret + "\r\n"}
	creds, err := LoadCredentials(func(k string) string { return env[k] }, nil)
	if err != nil || creds.AccessKey != testAccess || creds.SecretKey != testSecret {
		t.Errorf("keys not trimmed (access ok %t, secret ok %t), err = %v",
			creds.AccessKey == testAccess, creds.SecretKey == testSecret, err)
	}
	env = map[string]string{EnvAccessKey: "\n", EnvSecretKey: testSecret}
	if _, err := LoadCredentials(func(k string) string { return env[k] }, nil); !errors.Is(err, ErrNoCredentials) {
		t.Errorf("blank key: err = %v, want ErrNoCredentials", err)
	}
}
