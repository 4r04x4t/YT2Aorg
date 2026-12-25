package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"path"
	"reflect"
	"strings"
	"testing"
)

// The contract is shared with the page: its fake server gives these answers.
//
//go:embed testdata/contract testdata/headers.json
var contract embed.FS

type contractCase struct {
	Role    string `json:"role"`
	Request struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	} `json:"request"`
	Response struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	} `json:"response"`
}

func contractCases(t *testing.T) map[string]contractCase {
	t.Helper()
	cases := make(map[string]contractCase)
	files, err := fs.Glob(contract, "testdata/contract/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := fs.ReadFile(contract, file)
		if err != nil {
			t.Fatal(err)
		}
		var example contractCase
		strict(t, file, data, &example)
		cases[strings.TrimSuffix(path.Base(file), ".json")] = example
	}
	if len(cases) < 60 {
		t.Fatalf("only %d examples", len(cases))
	}
	return cases
}

func strict(t *testing.T, name string, data []byte, into any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// bodyTypes returns what a route reads and writes.
func bodyTypes(pattern string) (request, response any) {
	job := func() any { return &jobDetailView{} }
	types := map[string][2]any{
		"POST /api/v1/login":                      {&loginRequest{}, nil},
		"GET /api/v1/session":                     {nil, &sessionView{}},
		"PUT /api/v1/session/language":            {&languageRequest{}, nil},
		"GET /api/v1/overview":                    {nil, &overviewView{}},
		"GET /api/v1/setup":                       {nil, &setupView{}},
		"POST /api/v1/setup/check":                {nil, &setupView{}},
		"GET /api/v1/settings":                    {nil, &settingsView{}},
		"POST /api/v1/sites/resume":               {&resumeRequest{}, &resumeView{}},
		"GET " + siteRoutesPath:                   {nil, &siteRoutesView{}},
		"POST " + siteRoutesPath + "/{name}/test": {nil, &siteRouteTestView{}},
		"POST " + siteRoutesPath + "/{name}/on":   {nil, &siteRoutesView{}},
		"POST " + siteRoutesPath + "/{name}/off":  {nil, &siteRoutesView{}},
		"GET " + keysPath:                         {nil, &keysView{}},
		"PUT " + keysPath:                         {&keysRequest{}, &keysView{}},
		"POST /api/v1/previews":                   {&previewRequest{}, &previewView{}},
		"GET /api/v1/previews/{id}":               {nil, &previewView{}},
		"POST /api/v1/previews/{id}/archive":      {&archiveRequest{}, &archiveView{}},
		"GET /api/v1/jobs":                        {nil, &jobsView{}},
		"GET /api/v1/jobs/{id}":                   {nil, job()},
		"POST /api/v1/jobs/{id}/retry":            {nil, job()},
		"POST /api/v1/jobs/{id}/cancel":           {nil, job()},
		"GET /api/v1/channels":                    {nil, &channelsView{}},
		"GET /api/v1/channels/{id}":               {nil, &channelView{}},
		"PATCH /api/v1/channels/{id}":             {&channelSettings{}, &channelView{}},
		"POST /api/v1/channels/{id}/pause":        {nil, &channelView{}},
		"POST /api/v1/channels/{id}/resume":       {nil, &channelView{}},
		"GET /api/v1/channels/{id}/videos":        {nil, &videosView{}},
		"POST /api/v1/channel-requests":           {&channelForm{}, &channelRequestView{}},
		"GET /api/v1/channel-requests/{id}":       {nil, &channelRequestView{}},
	}
	return types[pattern][0], types[pattern][1]
}

// TestContract decodes every example into the types of the server, encodes it
// again and compares, so names, null and types are the same on both sides.
func TestContract(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	used := make(map[string]bool)
	for name, example := range contractCases(t) {
		request := f.nobody().request(example.Request.Method, example.Request.Path, nil)
		_, pattern := f.server.api.Handler(request)
		if pattern == "" {
			t.Errorf("%s: no route for %s %s", name, example.Request.Method, example.Request.Path)
			continue
		}
		used[pattern] = true
		wants, gives := bodyTypes(pattern)
		if wants != nil {
			strict(t, name+" request", example.Request.Body, wants)
		} else if string(example.Request.Body) != "null" {
			t.Errorf("%s: the route reads no body", name)
		}
		if example.Response.Status >= 400 {
			gives = &errorBody{}
		}
		if string(example.Response.Body) == "null" {
			continue
		}
		if gives == nil {
			t.Errorf("%s: the route answers without a body", name)
			continue
		}
		strict(t, name, example.Response.Body, gives)
		encoded, err := json.Marshal(gives)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := plain(t, encoded), plain(t, example.Response.Body); !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got %s\nwant %s", name, encoded, compact(t, example.Response.Body))
		}
	}
	for pattern := range f.server.routes {
		if !used[pattern] && pattern != "GET /api/v1/events" {
			t.Errorf("%s has no example", pattern)
		}
	}
}

func plain(t *testing.T, data []byte) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func compact(t *testing.T, data []byte) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, data); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func TestContractEvents(t *testing.T) {
	t.Parallel()

	data, err := fs.ReadFile(contract, "testdata/contract/events.sse")
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]any{
		"hello": &helloEvent{}, "job": &jobView{}, "progress": &progressEvent{}, "job_gone": &goneEvent{},
		"server": &serverView{}, "refresh": &refreshEvent{}, "bye": &byeEvent{},
	}
	seen := 0
	for _, block := range strings.Split(string(data), "\n\n") {
		name, body, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(block), "event: "), "\ndata: ")
		if !ok {
			continue
		}
		seen++
		into := types[name]
		if into == nil {
			t.Errorf("unknown event %q", name)
			continue
		}
		strict(t, name, []byte(body), into)
		encoded, err := json.Marshal(into)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plain(t, encoded), plain(t, []byte(body))) {
			t.Errorf("event %s = %s", name, encoded)
		}
	}
	if seen != len(types) {
		t.Errorf("%d of %d events have an example", seen, len(types))
	}
}

// headersFile is what the fake server of the page reads.
type headersFile struct {
	All        map[string]string `json:"all"`
	APICache   string            `json:"api_cache_control"`
	PageCache  string            `json:"page_cache_control"`
	AssetCache string            `json:"asset_cache_control"`
}

func TestHeadersFile(t *testing.T) {
	t.Parallel()

	data, err := fs.ReadFile(contract, "testdata/headers.json")
	if err != nil {
		t.Fatal(err)
	}
	var file headersFile
	strict(t, "headers.json", data, &file)
	if !reflect.DeepEqual(file.All, securityHeaders()) || file.APICache != cacheHeader(true) ||
		file.PageCache != cacheHeader(false) || file.AssetCache != assetCache {
		want, _ := json.MarshalIndent(headersFile{securityHeaders(), cacheHeader(true), cacheHeader(false), assetCache}, "", "  ")
		t.Errorf("headers.json is out of date; it should be:\n%s", want)
	}
}
