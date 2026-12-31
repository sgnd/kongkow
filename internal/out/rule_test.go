package out

import (
	"bytes"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The rule: every text kongkow prints for a person is built in this package.
// A value from outside (a stored field, a flag, an answer from a server, an
// error from the system) gets into it only as an argument of Sayf, Errorf,
// Errf, Usage, Notef, Warnf, Lines.Linef or Lines.Fullf, which show it by Show; or as an
// error, which the printer puts on one line; or through Lines.Content and
// Lines.Fields. The checks below read kongkow's code with its types, so an
// import under another name, a type alias or a local variable does not hide
// a call. They fail when code outside this package:
//   - calls a function or method of fmt, log, log/slog, text/template,
//     html/template or reflect, a Print method other than the printer's,
//     cobra.CheckErr, or a cobra method that hands out stdout or stderr;
//   - names os.Stdout or os.Stderr for anything but its Fd, or as an
//     argument of a function of this package;
//   - opens a terminal by a constant name (/dev/..., CON, CONOUT$);
//   - calls a write or a raw system call of syscall, x/sys/unix or
//     x/sys/windows, or os.NewFile, or uses Printer.W or anything of unsafe;
//   - calls the builtin print or println, or panics with text that is not
//     a constant;
//   - builds an out.Error by hand (a literal or new), sets one of its
//     fields, or maps its text with a function that is not one kongkow
//     declares (Error.Map);
//   - makes Said, errors.New or the format of a text function from text
//     that is not a constant, converts to a type that holds Said, makes a
//     generic function for a type that holds Said, or takes a text
//     function as a value;
//   - hands a pointer to a value that holds Said to a function of another
//     module (encoding/json, for one), which could write into it.
// What an argument of a text function holds is not checked here: showArgs
// shows every argument that is not a number or a bool, whatever its type.

const outPath = "github.com/sgnd/kongkow/internal/out"

// formatArg is the place of the argument of each text function that must be
// kongkow's own text, a constant.
var formatArg = map[string]int{
	"Sayf": 0, "Errorf": 0, "Errf": 3, "Usage": 0, "Notef": 1, "Warnf": 0, "Linef": 0, "Fullf": 0, "Fixed": 0, "Prompt": 0, "Time": 1,
}

// printingPkgs are packages none of whose functions or methods may be
// called outside this package.
var printingPkgs = map[string]bool{"fmt": true, "log": true, "log/slog": true, "text/template": true, "html/template": true, "reflect": true}

// printMethods are methods that print, whatever their type.
var printMethods = map[string]bool{"Print": true, "Println": true, "Printf": true, "PrintErr": true, "PrintErrln": true, "PrintErrf": true}

// cobraWriters are the cobra functions and methods that print or hand out a
// writer.
var cobraWriters = map[string]bool{"OutOrStdout": true, "OutOrStderr": true, "ErrOrStderr": true, "CheckErr": true}

// sysPkgs are the packages of system calls.
var sysPkgs = map[string]bool{"syscall": true, "golang.org/x/sys/unix": true, "golang.org/x/sys/windows": true}

// rawWrite reports whether the function name of package path writes to a
// file descriptor, makes a file from one, or makes any system call.
func rawWrite(path, name string) bool {
	if path == "os" {
		return name == "NewFile"
	}
	if !sysPkgs[path] {
		return false
	}
	for _, prefix := range []string{"Syscall", "RawSyscall", "Write", "Pwrite", "Sendfile", "Splice", "Tee", "Vmsplice"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// opensFile are the functions of os that open a file for writing by name.
var opensFile = map[string]bool{"OpenFile": true, "Create": true, "WriteFile": true}

// terminalName reports whether name, a file name, is a terminal or another
// device: /dev/... on Unix, CON or CONOUT$ on Windows.
func terminalName(name string) bool {
	switch strings.ToUpper(name) {
	case "CON", "CONOUT$", "CONERR$":
		return true
	}
	return strings.HasPrefix(name, "/dev/")
}

// modulePath is the module whose code the rule reads.
const modulePath = "github.com/sgnd/kongkow"

// inModule reports whether path is a package of kongkow.
func inModule(path string) bool {
	return path == modulePath || strings.HasPrefix(path, modulePath+"/")
}

type ruleChecker struct {
	fset    *token.FileSet
	info    *types.Info
	pkg     string     // the path of the package checked
	said    types.Type // out.Said
	errType types.Type // out.Error
	found   []string

	called map[ast.Node]bool // the function of every call
	stdArg map[ast.Node]bool // every argument of a call of this package
	fdOf   map[ast.Node]bool // every receiver of a method named Fd
}

func (c *ruleChecker) add(n ast.Node, what string) {
	p := c.fset.Position(n.Pos())
	c.found = append(c.found, p.Filename+":"+strconv.Itoa(p.Line)+": "+what)
}

// constant reports whether e is a constant: its value is known when the
// code is compiled.
func (c *ruleChecker) constant(e ast.Expr) bool {
	tv, ok := c.info.Types[e]
	return ok && tv.Value != nil
}

// object is what the name in e stands for: e is a name or a selector.
func (c *ruleChecker) object(e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return c.info.Uses[e]
	case *ast.SelectorExpr:
		return c.info.Uses[e.Sel]
	}
	return nil
}

func pkgPath(o types.Object) string {
	if o == nil || o.Pkg() == nil {
		return ""
	}
	return o.Pkg().Path()
}

// textFunc reports whether o is one of this package's text functions or
// methods.
func textFunc(o types.Object) bool {
	_, ok := formatArg[o.Name()]
	_, isFunc := o.(*types.Func)
	return ok && isFunc && pkgPath(o) == outPath
}

// holdsSaid reports whether t is out.Said or holds it: as the element of a
// pointer, a slice, an array, a map or a channel, or as a field of a
// struct.
func (c *ruleChecker) holdsSaid(t types.Type) bool {
	return c.holds(t, map[types.Type]bool{})
}

func (c *ruleChecker) holds(t types.Type, seen map[types.Type]bool) bool {
	if types.Identical(t, c.said) {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		return c.holds(u.Elem(), seen)
	case *types.Slice:
		return c.holds(u.Elem(), seen)
	case *types.Array:
		return c.holds(u.Elem(), seen)
	case *types.Map:
		return c.holds(u.Key(), seen) || c.holds(u.Elem(), seen)
	case *types.Chan:
		return c.holds(u.Elem(), seen)
	case *types.Struct:
		for i := range u.NumFields() {
			if c.holds(u.Field(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

// isError reports whether t is out.Error or a pointer to it.
func (c *ruleChecker) isError(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	return types.Identical(t, c.errType)
}

func (c *ruleChecker) file(f *ast.File) {
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.CompositeLit:
			if c.isError(c.info.TypeOf(n)) {
				c.add(n, "an out.Error built by hand: use out.Errf or out.Usage")
			}
		case *ast.CallExpr:
			c.call(n)
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				c.setsErrorField(l)
			}
		case *ast.IncDecStmt:
			c.setsErrorField(n.X)
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				c.setsErrorField(n.X)
			}
		case *ast.Ident:
			c.name(n, parent)
		case *ast.SelectorExpr:
			if sel, ok := c.info.Selections[n]; ok && sel.Kind() == types.FieldVal && sel.Obj().Name() == "W" && pkgPath(sel.Obj()) == outPath {
				c.add(n, "Printer.W used past the printer")
			}
		}
		return true
	})
}

// setsErrorField flags e when it is a field of an out.Error.
func (c *ruleChecker) setsErrorField(e ast.Expr) {
	s, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return
	}
	if sel, ok := c.info.Selections[s]; ok && sel.Kind() == types.FieldVal && c.isError(sel.Recv()) {
		c.add(s, "a field of an out.Error set by hand: use out.Errf, out.Usage and their methods")
	}
}

// name flags os.Stdout and os.Stderr outside their two allowed places, and
// a text function taken as a value.
func (c *ruleChecker) name(id *ast.Ident, parent ast.Node) {
	o := c.info.Uses[id]
	if o == nil {
		return
	}
	// a selector's name stands for the whole selector
	var whole ast.Node = id
	if s, ok := parent.(*ast.SelectorExpr); ok && s.Sel == id {
		whole = s
	}
	switch {
	case pkgPath(o) == "unsafe":
		c.add(id, "unsafe."+o.Name()+" can turn any text into out.Said")
	case pkgPath(o) == "os" && (o.Name() == "Stdout" || o.Name() == "Stderr"):
		if _, ok := o.(*types.Var); ok && !c.allowedStd(whole) {
			c.add(id, "os."+o.Name()+" used past out: pass it to a function of out, or use only its Fd")
		}
	case textFunc(o):
		if !c.called[whole] {
			c.add(id, o.Name()+" taken as a value: call it, so its format is checked")
		}
	}
}

func (c *ruleChecker) call(n *ast.CallExpr) {
	if tv, ok := c.info.Types[n.Fun]; ok && tv.IsType() {
		switch {
		case types.Identical(tv.Type, c.said):
			if len(n.Args) != 1 || !c.constant(n.Args[0]) {
				c.add(n, "out.Said of text that is not a constant: build it with out.Sayf")
			}
		case c.holdsSaid(tv.Type) && len(n.Args) == 1 && !types.Identical(c.info.TypeOf(n.Args[0]), tv.Type):
			c.add(n, "a conversion to a type that holds out.Said")
		}
		return
	}
	if id := funIdent(n.Fun); id != nil {
		if inst, ok := c.info.Instances[id]; ok {
			for i := range inst.TypeArgs.Len() {
				if c.holdsSaid(inst.TypeArgs.At(i)) {
					c.add(n, "a generic function made for a type that holds out.Said")
					break
				}
			}
		}
	}
	o := c.object(n.Fun)
	if b, ok := o.(*types.Builtin); ok {
		switch b.Name() {
		case "print", "println":
			c.add(n, "the builtin "+b.Name()+" prints past out")
		case "panic":
			if len(n.Args) == 1 && !c.constant(n.Args[0]) {
				c.add(n, "panic with text that is not a constant prints past out")
			}
		case "new":
			if len(n.Args) == 1 && c.isError(c.info.TypeOf(n.Args[0])) {
				c.add(n, "an out.Error built by hand: use out.Errf or out.Usage")
			}
		}
		return
	}
	fn, ok := o.(*types.Func)
	if !ok {
		return
	}
	path, name := pkgPath(fn), fn.Name()
	if !inModule(path) && path != c.pkg {
		for _, a := range n.Args {
			if t, ok := c.info.TypeOf(a).(*types.Pointer); ok && c.holdsSaid(t) {
				c.add(n, path+"."+name+" gets a pointer to out.Said text and can write into it")
				break
			}
		}
	}
	switch {
	case printingPkgs[path]:
		c.add(n, path+"."+name+" prints or builds text past Show: use out.Sayf, out.Errorf or out.Lines")
	case rawWrite(path, name):
		c.add(n, path+"."+name+" writes past out")
	case path == "os" && opensFile[name] && len(n.Args) > 0 && c.constant(n.Args[0]) &&
		terminalName(constant.StringVal(c.info.Types[n.Args[0]].Value)):
		c.add(n, "os."+name+" opens a terminal past out")
	case path == outPath && name == "Map" && fn.Type().(*types.Signature).Recv() != nil:
		if len(n.Args) != 1 || !c.declared(n.Args[0]) {
			c.add(n, "Error.Map with a function kongkow does not declare: its text goes past Show")
		}
	case path == "github.com/spf13/cobra" && cobraWriters[name]:
		c.add(n, "cobra's "+name+" hands out a writer past out")
	case printMethods[name] && path != outPath:
		c.add(n, name+" prints past out")
	case path == "errors" && name == "New":
		if len(n.Args) != 1 || !c.constant(n.Args[0]) {
			c.add(n, "errors.New of text that is not a constant: use out.Errorf")
		}
	case textFunc(fn):
		if i := formatArg[name]; i < len(n.Args) && !c.constant(n.Args[i]) {
			c.add(n, name+" takes kongkow's own text, a constant, here: put the value in an argument")
		}
	}
}

// declared reports whether e names a function that kongkow declares.
func (c *ruleChecker) declared(e ast.Expr) bool {
	fn, ok := c.object(e).(*types.Func)
	return ok && inModule(pkgPath(fn))
}

// funIdent is the name of the function a call calls, without its type
// arguments; nil for a function literal or a call of a call.
func funIdent(e ast.Expr) *ast.Ident {
	switch e := ast.Unparen(e).(type) {
	case *ast.IndexExpr:
		return funIdent(e.X)
	case *ast.IndexListExpr:
		return funIdent(e.X)
	case *ast.Ident:
		return e
	case *ast.SelectorExpr:
		return e.Sel
	}
	return nil
}

// outCall reports whether n calls a function or method of this package.
func (c *ruleChecker) outCall(n *ast.CallExpr) bool {
	return pkgPath(c.object(n.Fun)) == outPath
}

// allowedStd reports whether e, os.Stdout or os.Stderr, is the receiver of
// Fd or an argument of a function of this package.
func (c *ruleChecker) allowedStd(e ast.Node) bool {
	return c.stdArg[e] || c.fdOf[e]
}

// typeChecker type-checks Go code against the export data of the packages
// it imports, which `go list -export` builds and names.
type typeChecker struct {
	root    string
	fset    *token.FileSet
	mu      sync.Mutex
	exports map[string]string
	imp     types.Importer
}

func newTypeChecker(t *testing.T, root string) *typeChecker {
	t.Helper()
	tc := &typeChecker{root: root, fset: token.NewFileSet(), exports: map[string]string{}}
	tc.imp = importer.ForCompiler(tc.fset, "gc", tc.lookup)
	return tc
}

// goList runs `go list -export` with args in the module and records the
// export data it names; it returns its lines.
func (tc *typeChecker) goList(args ...string) ([][]string, error) {
	cmd := exec.Command("go", append([]string{"list", "-export", "-f", "{{.ImportPath}}\t{{.Export}}\t{{.Dir}}\t{{if .Module}}{{.Module.Path}}{{end}}\t{{join .GoFiles \",\"}}"}, args...)...)
	cmd.Dir = tc.root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, &listError{err, stderr.String()}
	}
	var rows [][]string
	tc.mu.Lock()
	defer tc.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		row := strings.Split(line, "\t")
		if len(row) == 5 {
			tc.exports[row[0]] = row[1]
			rows = append(rows, row)
		}
	}
	return rows, nil
}

type listError struct {
	err    error
	stderr string
}

func (e *listError) Error() string { return "go list: " + e.err.Error() + ": " + e.stderr }

func (tc *typeChecker) lookup(path string) (io.ReadCloser, error) {
	tc.mu.Lock()
	file, ok := tc.exports[path]
	tc.mu.Unlock()
	if !ok {
		if _, err := tc.goList(path); err != nil {
			return nil, err
		}
		tc.mu.Lock()
		file = tc.exports[path]
		tc.mu.Unlock()
	}
	return os.Open(file)
}

// check type-checks one package made of files and runs the rule on it.
func (tc *typeChecker) check(t *testing.T, path string, files []*ast.File) []string {
	t.Helper()
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	conf := types.Config{Importer: tc.imp}
	if _, err := conf.Check(path, tc.fset, files, info); err != nil {
		t.Fatalf("type-check %s: %v", path, err)
	}
	outPkg, err := tc.imp.Import(outPath)
	if err != nil {
		t.Fatal(err)
	}
	c := &ruleChecker{
		fset:    tc.fset,
		info:    info,
		pkg:     path,
		said:    outPkg.Scope().Lookup("Said").Type(),
		errType: outPkg.Scope().Lookup("Error").Type(),
		called:  map[ast.Node]bool{},
		stdArg:  map[ast.Node]bool{},
		fdOf:    map[ast.Node]bool{},
	}
	for _, f := range files {
		c.mark(f)
	}
	for _, f := range files {
		c.file(f)
	}
	return c.found
}

// mark notes, before the checks, every call's function, every argument of
// a call of this package, and every receiver of Fd.
func (c *ruleChecker) mark(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun := ast.Unparen(call.Fun)
		c.called[fun] = true
		if c.outCall(call) {
			for _, a := range call.Args {
				c.stdArg[ast.Unparen(a)] = true
			}
		}
		if s, ok := fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Fd" {
			c.fdOf[ast.Unparen(s.X)] = true
		}
		return true
	})
}

// moduleRoot is the folder of go.mod.
var moduleRoot = filepath.Join("..", "..")

// Every Go file of kongkow outside this package, tests and test data left
// out, prints and builds text only through this package.
func TestOutsideTextGoesThroughOut(t *testing.T) {
	tc := newTypeChecker(t, moduleRoot)
	rows, err := tc.goList("-deps", "./...")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	checked := 0
	for _, row := range rows {
		path, dir, module, goFiles := row[0], row[2], row[3], row[4]
		if module != "github.com/sgnd/kongkow" || path == outPath || goFiles == "" {
			continue
		}
		var files []*ast.File
		for _, name := range strings.Split(goFiles, ",") {
			f, err := parser.ParseFile(tc.fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		checked += len(files)
		found = append(found, tc.check(t, path, files)...)
	}
	if checked < 20 {
		t.Fatalf("checked only %d Go files; the walk is wrong", checked)
	}
	sort.Strings(found)
	for _, f := range found {
		t.Error(f)
	}
}

// Each way past the rule is caught: testdata/bypass holds a planted bypass
// on every line marked "// bypass", and code that keeps the rule elsewhere.
// bypass_unix.go holds the ways only a Unix build has.
func TestTheRuleCatchesEveryBypass(t *testing.T) {
	tc := newTypeChecker(t, moduleRoot)
	names := []string{"bypass.go"}
	if runtime.GOOS != "windows" {
		names = append(names, "bypass_unix.go")
	}
	want := map[string]bool{}
	var files []*ast.File
	for _, n := range names {
		name := filepath.Join("testdata", "bypass", n)
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(tc.fset, name, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasSuffix(line, "// bypass") {
				want[name+":"+strconv.Itoa(i+1)] = true
			}
		}
	}
	got := map[string]bool{}
	for _, finding := range tc.check(t, "bypass", files) {
		parts := strings.SplitN(finding, ":", 3)
		at := parts[0] + ":" + parts[1]
		got[at] = true
		if !want[at] {
			t.Errorf("a finding on a line that keeps the rule: %s", finding)
		}
	}
	for at := range want {
		if !got[at] {
			t.Errorf("%s: the planted bypass is not caught", at)
		}
	}
	if len(want) < 20 {
		t.Errorf("only %d planted bypasses", len(want))
	}
}
