package route

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// connects are the packages that may open connections of their own, with the reason. All
// others get a client from somebody. Whoever adds a package here has to be sure that its
// requests never go to a video site, or that they ask the gate.
var connects = map[string]string{
	"internal/adapters/iarchive":    "archive.org, never through a route",
	"internal/adapters/telegram":    "Telegram, never through a route",
	"internal/adapters/tools":       "updates of the tools, never through a route",
	"internal/adapters/web":         "it only answers",
	"internal/adapters/avatar":      "its transport is given by internal/wire",
	"internal/adapters/twitchchat":  "its transport is given by internal/wire",
	"internal/adapters/rss":         "its transport is given by internal/wire",
	"internal/adapters/urlcheck":    "WithRoutes takes the place of its own transport",
	"internal/adapters/ytdlp":       "Runner.route gives the live feed its transport",
	"internal/adapters/routeproxy":  "it is a route",
	"internal/adapters/routeshare":  "its client connects through its route",
	"internal/adapters/routewg":     "it is a route; it looks up and reaches only its VPN server without itself",
	"internal/adapters/routeovpn":   "it is a route; its connections are bound to the device of the tunnel",
	"internal/adapters/tunnelroute": "it is what the VPN routes have in common",
	"internal/core/route":           "the gate itself",
	"internal/wire":                 "it connects the parts",
}

// connecting are the names in net and net/http that open connections.
var connecting = map[string][]string{
	"net/http": {"Transport", "Client", "DefaultTransport", "DefaultClient", "Get", "Head", "Post", "PostForm", "ProxyFromEnvironment"},
	"net": {
		"Dialer", "Dial", "DialTimeout", "DialTCP", "DialUDP", "DialIP", "DefaultResolver", "Resolver",
		"LookupHost", "LookupIP", "LookupAddr", "LookupCNAME", "LookupMX", "LookupNS", "LookupSRV", "LookupTXT",
	},
	"crypto/tls": {"Dial", "DialWithDialer", "Dialer"},
}

// TestOnlyKnownPackagesConnect reads the source of the program. A new way to the Internet
// has to be looked at by somebody who knows this rule.
func TestOnlyKnownPackagesConnect(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	used, files := map[string]bool{}, 0
	for _, folder := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, folder), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			local, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			pkg := filepath.ToSlash(filepath.Dir(local))
			if strings.HasSuffix(pkg, "test") {
				return nil // helpers of tests
			}
			files++
			checkSource(t, path, pkg, used)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 200 {
		t.Errorf("only %d files were read", files)
	}
	for pkg := range connects {
		if !used[pkg] && pkg != "internal/adapters/web" {
			t.Errorf("%s opens no connections any more; remove it from the list", pkg)
		}
	}
}

func checkSource(t *testing.T, path, pkg string, used map[string]bool) {
	t.Helper()
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{} // what the file calls a package
	for _, spec := range file.Imports {
		imported := strings.Trim(spec.Path.Value, `"`)
		name := imported[strings.LastIndex(imported, "/")+1:]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		names[name] = imported
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.SelectorExpr:
			owner, ok := node.X.(*ast.Ident)
			if !ok {
				return true
			}
			imported := names[owner.Name]
			if slices.Contains(connecting[imported], node.Sel.Name) {
				used[pkg] = true
				if connects[pkg] == "" {
					t.Errorf("%s: %s.%s opens connections beside the routes; see connects", set.Position(node.Pos()), owner.Name, node.Sel.Name)
				}
			}
			if strings.HasSuffix(imported, "internal/core/route") && node.Sel.Name == "Allowed" {
				t.Errorf("%s: only the gate decides", set.Position(node.Pos()))
			}
		case *ast.Ident:
			if node.Name == "InsecureSkipVerify" {
				t.Errorf("%s: certificates are always checked", set.Position(node.Pos()))
			}
		case *ast.BasicLit:
			if strings.Contains(node.Value, "no-check-certificate") {
				t.Errorf("%s: certificates are always checked", set.Position(node.Pos()))
			}
		}
		return true
	})
}

// TestOnlyTheGatePermits: the policy has one caller.
func TestOnlyTheGatePermits(t *testing.T) {
	for _, file := range []string{"transport.go", "pass.go", "target.go"} {
		set := token.NewFileSet()
		source, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(source, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				if name, ok := call.Fun.(*ast.Ident); ok && name.Name == "Allowed" {
					t.Errorf("%s asks the policy itself", set.Position(node.Pos()))
				}
			}
			return true
		})
	}
}
