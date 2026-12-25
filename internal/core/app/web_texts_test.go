package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// These tests compare what the use cases can say with the catalogs of the page. They
// read the source code, so that a new name that nobody has written a text for fails
// here, and is not shown as "an unexpected problem".

// sources are the parsed files of some packages, without their tests.
type sources struct {
	files []*ast.File
	texts map[string]string // the values of the constants that are strings
}

func readSources(t *testing.T, folders ...string) sources {
	t.Helper()
	s := sources{texts: map[string]string{}}
	for _, folder := range folders {
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(folder, name), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			s.files = append(s.files, file)
		}
	}
	// A constant may be named after another one, so this takes some rounds.
	for before := -1; before != len(s.texts); {
		before = len(s.texts)
		s.each(func(node ast.Node) {
			spec, ok := node.(*ast.ValueSpec)
			if !ok {
				return
			}
			for i, name := range spec.Names {
				if i < len(spec.Values) {
					if text, ok := s.text(spec.Values[i]); ok {
						s.texts[name.Name] = text
					}
				}
			}
		})
	}
	return s
}

func (s sources) each(visit func(ast.Node)) {
	for _, file := range s.files {
		ast.Inspect(file, func(node ast.Node) bool {
			visit(node)
			return true
		})
	}
}

// text is the value of an expression that is a string known without running the program.
func (s sources) text(expr ast.Expr) (string, bool) {
	switch expr := expr.(type) {
	case *ast.BasicLit:
		text, err := strconv.Unquote(expr.Value)
		return text, err == nil && expr.Kind == token.STRING
	case *ast.Ident:
		text, ok := s.texts[expr.Name]
		return text, ok
	case *ast.SelectorExpr:
		text, ok := s.texts[expr.Sel.Name]
		return text, ok
	}
	return "", false
}

// typed returns the values of the constants of a type.
func (s sources) typed(name string) (values []string) {
	s.each(func(node ast.Node) {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return
		}
		if kind, ok := spec.Type.(*ast.Ident); !ok || kind.Name != name {
			return
		}
		for _, value := range spec.Values {
			if text, ok := s.text(value); ok {
				values = append(values, text)
			}
		}
	})
	return values
}

// named returns the values of the constants whose names begin with prefix.
func (s sources) named(prefix string) (values []string) {
	for name, text := range s.texts {
		if strings.HasPrefix(name, prefix) {
			values = append(values, text)
		}
	}
	return values
}

// function returns the body of the function or method with this name.
func (s sources) function(t *testing.T, name string) ast.Node {
	t.Helper()
	var body ast.Node
	s.each(func(node ast.Node) {
		if f, ok := node.(*ast.FuncDecl); ok && f.Name.Name == name && f.Body != nil {
			body = f.Body
		}
	})
	if body == nil {
		t.Fatalf("there is no function %s any more", name)
	}
	return body
}

// returned returns the strings that a function returns, and those that it puts together
// from a beginning and what called says.
func (s sources) returned(body ast.Node, called []string) (values []string) {
	ast.Inspect(body, func(node ast.Node) bool {
		statement, ok := node.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		for _, result := range statement.Results {
			if sum, ok := result.(*ast.BinaryExpr); ok && sum.Op == token.ADD {
				if start, ok := s.text(sum.X); ok {
					for _, end := range called {
						values = append(values, start+end)
					}
				}
			} else if text, ok := s.text(result); ok && text != "" {
				values = append(values, text)
			}
		}
		return true
	})
	return values
}

// kindFinder follows the places where a job gets its error kind.
type kindFinder struct {
	code  sources
	kinds map[string]bool
	// unclear are the expressions that it cannot follow.
	unclear []string
}

func (f *kindFinder) add(names ...string) {
	for _, name := range names {
		f.kinds[name] = true
	}
}

// value finds the kinds in an expression.
func (f *kindFinder) value(expr ast.Expr) {
	if text, ok := f.code.text(expr); ok {
		f.add(text)
		return
	}
	switch expr := expr.(type) {
	case *ast.Ident:
		if expr.Name == "requeueKind" { // its callers are calls of requeuedKind
			return
		}
	case *ast.SelectorExpr:
		if expr.Sel.Name == "ErrorKind" { // a kind that was stored before
			return
		}
	case *ast.CallExpr:
		switch calledName(expr) {
		case "jobErrorKind": // see jobErrorKinds and accessErrorKind
			return
		case "requeuedKind":
			f.value(expr.Args[len(expr.Args)-1])
			return
		}
	}
	f.unclear = append(f.unclear, fmt.Sprintf("%T", expr))
}

func calledName(call *ast.CallExpr) string {
	if name, ok := call.Fun.(*ast.Ident); ok {
		return name.Name
	}
	return ""
}

// look visits one piece of code.
func (f *kindFinder) look(node ast.Node) {
	switch node := node.(type) {
	case *ast.AssignStmt:
		for i, left := range node.Lhs {
			if field, ok := left.(*ast.SelectorExpr); ok && field.Sel.Name == "ErrorKind" && len(node.Rhs) == len(node.Lhs) {
				f.value(node.Rhs[i])
			}
		}
	case *ast.KeyValueExpr:
		if key, ok := node.Key.(*ast.Ident); ok && key.Name == "ErrorKind" {
			f.value(node.Value)
		}
	case *ast.CallExpr:
		if calledName(node) == "requeuedKind" {
			f.value(node)
		}
	}
}

// loginNeeds returns the names of the reasons for which a video waits for a login.
func loginNeeds(code sources) (needs []string) {
	code.each(func(node ast.Node) { // every method that is called Kind belongs to such a need
		if f, ok := node.(*ast.FuncDecl); ok && f.Name.Name == "Kind" && f.Recv != nil {
			needs = append(needs, code.returned(f.Body, nil)...)
		}
	})
	return needs
}

// errorKinds finds every kind that this package can store with a job.
func errorKinds(t *testing.T) []string {
	t.Helper()
	find := kindFinder{code: readSources(t, ".", "../domain"), kinds: map[string]bool{}}
	for _, known := range jobErrorKinds() {
		find.add(known.kind)
	}
	find.add(find.code.returned(find.code.function(t, "jobErrorKind"), nil)...)
	find.add(find.code.returned(find.code.function(t, "accessErrorKind"), loginNeeds(find.code))...)
	find.code.each(find.look)
	if find.unclear != nil {
		t.Errorf("jobs get error kinds that this test cannot follow: %q", find.unclear)
	}
	return slices.Sorted(maps.Keys(find.kinds))
}

// TestEveryErrorKindIsExplained fails for a kind that a job can get and nobody thought
// about. Only an error that nobody has foreseen may be shown without words of its own.
func TestEveryErrorKindIsExplained(t *testing.T) {
	t.Parallel()

	kinds := errorKinds(t)
	for _, kind := range []string{"unknown", "session_rests", "session_member", "already_archived", "attempts_exhausted", "upload_pending", "live_interrupted"} {
		if !slices.Contains(kinds, kind) {
			t.Fatalf("the kind %s was not found in the source code: %q", kind, kinds)
		}
	}
	for _, kind := range kinds {
		if key := ProblemKey(kind); (key == ProblemGeneric) != (kind == "unknown") {
			t.Errorf("%q is shown as %q; add it to ProblemKeys and write its texts", kind, key)
		}
	}
	if kind := jobErrorKind(errors.New("anything")); kind != "unknown" {
		t.Errorf("a new error is %q", kind)
	}
}

// TestEveryDomainErrorHasAKind fails for a new error in the domain that a job would
// store as "unknown".
func TestEveryDomainErrorHasAKind(t *testing.T) {
	t.Parallel()

	// These never end a job: they belong to links, channels, settings, commands or the
	// store, or they come with another error that says what happened. ErrAccountsOnly is
	// an ErrMembersOnly.
	other := []string{
		"ErrAccountsOnly", "ErrLoginUnused", "ErrNothingUploaded", "ErrSectionMissing", "ErrLinkNotAllowed", "ErrUnsafeLink",
		"ErrInvalidExtras", "ErrJobNotFound", "ErrNoOwnershipQuestion", "ErrJobAlreadyQueued", "ErrJobLeaseLost",
		"ErrChannelNotFound", "ErrObservationNotFound", "ErrLiveSegmentNotFound", "ErrSessionNotFound", "ErrSessionChanged",
		"ErrConfirmationNotFound", "ErrKeptItemDamaged", "ErrKeptItemNotFound", "ErrNoQueueCopy", "ErrQueueCopyDamaged",
		"ErrQueueCopyInUse", "ErrQueueCopyTakenOver", "ErrQueueCopyUnreachable", "ErrQueueCopyTooNew", "ErrQueueTooNew",
		"ErrWebLoginInvalid",
		"ErrLookupBusy", // wraps ErrArchiveBusy and has its kind
	}
	code := readSources(t, "../domain")
	handled := map[string]bool{}
	for _, name := range []string{"jobErrorKinds", "accessErrorKind"} {
		ast.Inspect(readSources(t, ".").function(t, name), func(node ast.Node) bool {
			if field, ok := node.(*ast.SelectorExpr); ok {
				handled[field.Sel.Name] = true
			}
			return true
		})
	}
	seen := 0
	for _, file := range code.files {
		for _, decl := range file.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.VAR {
				continue
			}
			for _, spec := range group.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					if !strings.HasPrefix(name.Name, "Err") {
						continue
					}
					seen++
					if !handled[name.Name] && !slices.Contains(other, name.Name) {
						t.Errorf("a job that ends with domain.%s says nothing about it", name.Name)
					}
				}
			}
		}
	}
	if seen < 30 {
		t.Errorf("only %d errors were found", seen)
	}
}

// TestEveryCodeHasATextOnThePage compares the codes of the use cases with the
// catalogs of the page.
func TestEveryCodeHasATextOnThePage(t *testing.T) {
	t.Parallel()

	code := readSources(t, ".", "../domain", "../ports", "../access")
	keys := map[string]bool{}
	add := func(least int, start, end string, codes []string) {
		if len(codes) < least {
			t.Errorf("%s: only %q", start, codes)
		}
		for _, code := range codes {
			keys[start+code+end] = true
		}
	}
	for _, kind := range errorKinds(t) {
		if kind == ProblemArchived {
			continue
		}
		keys["web.problem."+ProblemKey(kind)+".reason"], keys["web.problem."+ProblemKey(kind)+".step"] = true, true
	}
	add(40, "web.problem.", ".reason", ProblemKeys())
	add(40, "web.problem.", ".step", ProblemKeys())
	add(11, "web.state.", "", code.typed("JobState"))
	add(5, "web.add.note.access_", "", access.Notes())
	add(2, "web.channels.trouble.", "", texts(troubles()))
	add(20, "web.refused.", "", texts(RefusalCodes()))
	notices := slices.DeleteFunc(append(code.named("Notice"), code.named("hold")...), func(code string) bool {
		return code == NoticeBlocked || code == NoticeLogin || code == NoticeWaiting // they count jobs
	})
	add(8, "web.notice.", ".title", append(notices, ProblemArchiveKeys, ProblemCookiesFile, ProblemDiskFull, ProblemRouteDown))
	add(8, "web.notice.", ".step", append(notices, NoticeBlocked, NoticeLogin, ProblemArchiveKeys, ProblemCookiesFile, ProblemDiskFull, ProblemRouteDown))
	add(3, "web.notice.", ".title.other", []string{NoticeBlocked, NoticeLogin, NoticeWaiting})
	add(2, "web.notice.", ".next", []string{NoticeBlocked, NoticeWaiting})
	parts := slices.DeleteFunc(code.named("Part"), func(code string) bool {
		return code == PartReady || code == PartMissing || code == PartRejected
	})
	add(6, "web.setup.", ".title", parts)
	add(6, "web.setup.", ".why", parts)
	add(3, "web.setup.state.", "", []string{PartReady, PartMissing, PartRejected})
	add(3, "web.job.extras.reason.", "", extraReasons(t, code))
	add(4, "web.job.extras.gap.", "", code.typed("Gap"))
	add(5, "web.routes.kind.", "", texts(route.Kinds()))
	add(9, "web.routes.problem.", "", texts(domain.RouteProblems()))
	add(5, "web.routes.state.", "", texts([]domain.RouteState{domain.RouteUnused, domain.RouteUp, domain.RouteDown, domain.RouteBroken, domain.RouteIsOff}))
	keys["web.skipped.already_archived"] = true
	for _, lang := range i18n.Supported() {
		// The catalog itself, because the program shows English for a text that is missing.
		raw, err := os.ReadFile(filepath.Join("..", "i18n", "locales", lang+".web.json")) // #nosec G304 -- a file of the project
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(raw, &catalog); err != nil {
			t.Fatal(err)
		}
		for name := range keys {
			if strings.TrimSpace(catalog[name]) == "" {
				t.Errorf("%s: %s is missing", lang, name)
			}
		}
	}
}

func texts[T ~string](codes []T) []string {
	names := make([]string, len(codes))
	for i, code := range codes {
		names[i] = string(code)
	}
	return names
}

// extraReasons returns the names that a gap in the comments or the chat can have.
func extraReasons(t *testing.T, code sources) (reasons []string) {
	t.Helper()
	body := code.function(t, "Reason")
	reasons = code.returned(body, nil)
	ast.Inspect(body, func(node ast.Node) bool {
		if pair, ok := node.(*ast.CompositeLit); ok && pair.Type == nil && len(pair.Elts) == 2 {
			if text, ok := code.text(pair.Elts[1]); ok {
				reasons = append(reasons, text)
			}
		}
		return true
	})
	if len(reasons) < 10 {
		t.Errorf("only %q", reasons)
	}
	return reasons
}
