package metadata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// goldenToday is the date testdata/gen_golden.py pins for tubeup.
var goldenToday = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

type golden struct {
	Identifier string         `json:"identifier"`
	Metadata   map[string]any `json:"metadata"`
}

// loadInfo decodes a fixture like ParseInfo does, but without its required
// field checks: some tubeup fixtures lack id and extractor, and quirks.json
// has values of unusual types that only Raw can carry.
func loadInfo(t *testing.T, path string) domain.Info {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- test fixture path
	if err != nil {
		t.Fatal(err)
	}
	var info domain.Info
	if err := json.Unmarshal(data, &info); err != nil {
		info = domain.Info{}
	}
	info.Raw = data
	return info
}

func loadGolden(t *testing.T, path string) golden {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- test fixture path
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return g
}

// toMetadata converts tubeup's dict the way the upload sees it: None and ""
// values are not sent, so domain.Metadata drops them.
func toMetadata(t *testing.T, m map[string]any) domain.Metadata {
	t.Helper()
	out := domain.Metadata{}
	for k, v := range m {
		switch v := v.(type) {
		case nil:
		case string:
			out.Set(k, v)
		default:
			t.Fatalf("golden key %q has unexpected type %T", k, v)
		}
	}
	return out
}

func TestBuildMatchesTubeupGolden(t *testing.T) {
	inputs, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, in := range inputs {
		if strings.HasSuffix(in, ".golden.json") {
			continue
		}
		n++
		name := strings.TrimSuffix(filepath.Base(in), ".json")
		t.Run(name, func(t *testing.T) {
			info := loadInfo(t, in)
			g := loadGolden(t, strings.TrimSuffix(in, ".json")+".golden.json")

			want := toMetadata(t, g.Metadata)
			delete(want, "scanner")
			got := Build(info, BuildOptions{Today: goldenToday})
			if got.Get("scanner") == "" {
				t.Error("scanner missing")
			}
			delete(got, "scanner")
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Build() mismatch\n got: %v\nwant: %v", got, want)
			}

			if info.Extractor != "" && isASCII(g.Identifier) {
				if id := Identifier(info); id != g.Identifier {
					t.Errorf("Identifier() = %q, tubeup %q", id, g.Identifier)
				}
			}
		})
	}
	if n < 10 {
		t.Fatalf("only %d golden fixtures found", n)
	}
}
