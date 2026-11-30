package symbols

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestIsName(t *testing.T) {
	for name, want := range map[string]bool{
		"retry": true, "_x": true, "x1": true, "münze": true, "变量": true, "Handler7_7": true,
		"": false, "123": false, "_": false, "a-b": false, "a.b": false, "a b": false, "valid?": false,
		"a\\b": false, "a|b": false, "(": false, "x\n": false, "\xff": false,
		strings.Repeat("a", MaxNameLen): true, strings.Repeat("a", MaxNameLen+1): false,
	} {
		if got := IsName(name); got != want {
			t.Errorf("IsName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWordAt(t *testing.T) {
	line := `  total := münze(retry_count) + x.y // 😀 done`
	at := func(sub string, delta int) int { return strings.Index(line, sub) + delta }
	cases := []struct {
		off   int
		word  string
		start int
		ok    bool
	}{
		{at("total", 0), "total", 2, true},
		{at("total", 3), "total", 2, true},
		{at("total", 5), "total", 2, true}, // just past the name
		{at(":=", 0) + 1, "", 0, false},
		{at("münze", 0), "münze", at("münze", 0), true},
		{at("münze", 2), "münze", at("münze", 0), true}, // inside the two-byte ü
		{at("münze", 4), "münze", at("münze", 0), true},
		{at("retry_count", 6), "retry_count", at("retry_count", 0), true},
		{at("x.y", 0), "x", at("x.y", 0), true},
		{at("x.y", 2), "y", at("x.y", 2), true},
		{at("😀", 1), "", 0, false},
		{at("done", 4), "done", at("done", 0), true}, // end of line
		{0, "", 0, false},
		{-1, "", 0, false},
		{len(line) + 1, "", 0, false},
	}
	for _, c := range cases {
		word, start, ok := WordAt(line, c.off)
		if word != c.word || ok != c.ok || (ok && start != c.start) {
			t.Errorf("WordAt(%d) = %q, %d, %v; want %q, %d, %v", c.off, word, start, ok, c.word, c.start, c.ok)
		}
	}
	if _, _, ok := WordAt("x = 42", 5); ok {
		t.Error("a number is not a name")
	}
	if _, _, ok := WordAt("", 0); ok {
		t.Error("empty line")
	}
}

func TestOccurrences(t *testing.T) {
	cases := []struct {
		line, name string
		want       []int
	}{
		{"retry(retry_count, retry)", "retry", []int{0, 19}},
		{"a.retry.b retry", "retry", []int{2, 10}},
		{"retrying xretry", "retry", nil},
		{"münze münzen (münze)", "münze", []int{0, 16}},
		{"aaa aa", "aa", []int{4}},
		{"é_x x", "x", []int{5}},
		{"", "x", nil},
		{"x", "", nil},
	}
	for _, c := range cases {
		if got := Occurrences(c.line, c.name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Occurrences(%q, %q) = %v, want %v", c.line, c.name, got, c.want)
		}
	}
}

func TestIsDefinition(t *testing.T) {
	cases := []struct {
		file, name string
		defs, refs []string
	}{
		{"src/app.gleam", "double",
			[]string{"pub fn double(x: Int) -> Int {", "fn double(x) {", "  let double = fn(x) { x * 2 }", "pub const double = 2", "  let assert double = f()"},
			[]string{"  double(2)", "  helpers.double(x)", "import helpers.{double}", "// fn doubled()", "pub fn doubled(x) {"}},
		{"src/app.gleam", "Shape",
			[]string{"pub type Shape {", "type Shape", "pub opaque type Shape {"},
			[]string{"  Shape(x)", "fn area(s: Shape) -> Int {"}},
		{"lib/worker.ex", "run",
			[]string{"  def run(job, opts \\\\ []) do", "  defp run(job), do: :ok", "  defmacro run(x) do", "  @run 5"},
			[]string{"    run(job)", "    Worker.run(job)", "  def runner(x) do", "  # def run"}},
		{"lib/worker.ex", "Worker",
			[]string{"defmodule Worker do", "defmodule App.Worker do", "defprotocol Worker do"},
			[]string{"  alias App.Worker", "    Worker.run(job)", "defmodule Worker.Sub do"}},
		{"cmd/main.go", "Serve",
			[]string{"func Serve(addr string) error {", "func (s *Server) Serve(l net.Listener) error {", "func (Server) Serve() {}"},
			[]string{"\treturn Serve(addr)", "\ts.Serve(l)", "func ServeAll() {", "// func Serve is gone", "\tgo func() { Serve(a) }()"}},
		{"cmd/main.go", "cfg",
			[]string{"var cfg Config", "\tcfg := load()", "\tcfg, err := load()", "\terr, cfg := load()", "const cfg = 1", "\tvar cfg = 3", "\tif cfg := f(); cfg != nil {"},
			// An assignment at one tab has the shape of a var block member
			// (`\tcfg = load()`): a weak definition, see TestStrength.
			[]string{"\t\tcfg = load()", "\tuse(cfg)", "\tcfg.Port = 1", "\tx := cfg", "type cfgs struct{}", "\t\tcfg == nil", "// cfg := x"}},
		{"cmd/main.go", "Config",
			[]string{"type Config struct {", "\tConfig struct {", "type Config = other.Config"},
			[]string{"var cfg Config", "func load() Config {"}},
		{"tools/report.py", "retry",
			[]string{"def retry(fn, attempts=3):", "    async def retry(self):", "class retry:", "retry = 3", "retry: int = 3"},
			[]string{"    rows = retry(lambda: 1)", "    retry = 3", "retry == 3", "def retry_all():", "retry.count = 1"}},
		{"web/app.js", "render",
			[]string{"function render(x) {", "export async function render() {", "const render = (x) => x;", "let render;", "  render(x) {", "  async render(x, y) {", "  static render() {", "  render = (x) => {", "  render: function (x) {", "function* render() {", "export default function render() {"},
			[]string{"  render(x);", "  this.render(x)", "  return render(x) || {", "const renderer = 1;", "  if (render(x)) {"}},
		{"web/types.ts", "User",
			[]string{"export interface User {", "type User = {", "export class User extends Base {", "enum User {", "declare namespace User {"},
			[]string{"const u: User = load();", "function f(u: User) {", "interface UserList {"}},
		{"web/types.ts", "load",
			[]string{"  private async load<T>(id: string): Promise<T> {", "  load(id: string): void {", "  load = async (id: string): Promise<void> => {"},
			[]string{"  await this.load<User>(id);"}},
		{"web/app.js", "if", nil, []string{"  if (x) {", "  } else if (y) {"}},
		{"db/schema.sql", "orders",
			[]string{"CREATE TABLE orders (", "create table if not exists public.orders (", "CREATE OR REPLACE VIEW orders AS", `CREATE TABLE "orders" (`, "CREATE UNIQUE INDEX CONCURRENTLY orders ON t (x);", "CREATE TEMPORARY TABLE orders (", "CREATE FUNCTION orders() RETURNS int"},
			[]string{"SELECT * FROM orders;", "ALTER TABLE orders ADD COLUMN x int;", "CREATE TABLE orders_archive (", "  order_id int REFERENCES orders (id),"}},
		{"scripts/deploy.sh", "deploy",
			[]string{"deploy() {", "function deploy {", "function deploy() {", "  deploy () {", "deploy=1", "export deploy=1", "local deploy=x", "declare -r deploy=x"},
			[]string{"  deploy \"$1\"", "echo deploy", "deployed() {", "  x=$deploy"}},
		{"scripts/env.fish", "greet",
			[]string{"function greet", "function greet --description 'hi'", "set greet hello", "set -gx greet hello", "    set --local greet 1"},
			[]string{"greet world", "echo $greet", "function greeter"}},
		{"config.toml", "retry",
			[]string{"retry = true", "[retry]", "[server.retry]", "[[retry]]", "server.retry = 3", "  retry=1"},
			[]string{"name = \"retry\"", "retry_count = 3", "# retry = false", "[retry_policy]"}},
		{"src/lib.rs", "parse",
			[]string{"fn parse(s: &str) -> u8 {", "pub fn parse() {", "pub(crate) async fn parse() {", "    pub const unsafe fn parse() {", "mod parse;", "macro_rules! parse {", "    let parse = 1;", "    let mut parse = 1;"},
			[]string{"    parse(s)", "use crate::parse;", "fn parse_all() {"}},
		{"src/lib.rs", "Token",
			[]string{"pub struct Token {", "enum Token {", "pub trait Token {", "type Token = u8;", "pub static mut Token: u8 = 0;"},
			[]string{"impl Token {", "fn f(t: Token) {}"}},
		{"src/app.gleam", "naïveté", []string{"pub fn naïveté(x) {", "  let naïveté = 1"}, []string{"  naïveté(1)", "pub fn naïvetés() {"}},
		{"tools/x.py", "größe", []string{"def größe(self):", "größe = 3"}, []string{"    print(größe)"}},
		{"README.md", "retry", nil, []string{"def retry", "function retry() {"}},
		// Grouped declarations and fields (weak, see TestStrength).
		{"internal/server/nav.go", "maxNavItems",
			[]string{"\tmaxNavItems = 1000", "\tmaxNavItems    = 1000 // items", "\tmaxNavItems int = 1000", "\tmaxNavItems, other = 1, 2"},
			[]string{"\tif n > maxNavItems {", "\t\tlimit = maxNavItems", "\tmaxNavItems == 3", "// maxNavItems = 1000"}},
		{"internal/lsp/manager.go", "ErrNoServer",
			[]string{"\tErrNoServer = errors.New(\"no language server\")", "var ErrNoServer = errors.New(\"x\")"},
			[]string{"\t\treturn nil, ErrNoServer", "\tcase errors.Is(err, ErrNoServer):"}},
		{"x/types.go", "ID",
			[]string{"\tID string", "\tID, Name string", "\tID  *big.Int `json:\"id\"`", "\tID []map[string]int", "\tID func() error", "\tID chan int", "\tID"},
			[]string{"\treturn ID", "\tfmt.Println(ID)", "\tx.ID = 3", "\tID(3)", "\tid \"example.com/ID\""}},
		{"svc/cart/cart.go", "Quantity",
			[]string{"\tQuantity  int"},
			[]string{"\treturn l.Quantity * l.UnitCents", "\t\t{SKU: \"tea\", Quantity: 2},"}},
		{"src/shapes.gleam", "Circle",
			[]string{"  Circle(radius: Float)", "  Circle(Float)", "  Circle(#(Int, Int))", "  Circle(f: fn(Int) -> Int)", "  Circle", "  Circle("},
			[]string{"  Circle(r)", "  Circle(radius: 1.0)", "  let c = Circle(2.0)", "    Circle(r) -> r", "// Circle(radius: Float)", "pub fn circle() {"}},
		{"src/shapes.gleam", "red",
			nil,
			[]string{"  red", "  red(Int)"}}, // constructors start upper case
		{"lib/x.rs", "parse", nil, []string{"// fn parse is old", "/* fn parse */"}},
		{"x.py", "retry", nil, []string{"# def retry():", "    # retry = 3"}},
		{"Makefile", "build", nil, []string{"build:"}},
	}
	for _, c := range cases {
		for _, line := range c.defs {
			if !IsDefinition(c.file, line, c.name) {
				t.Errorf("%s: %q should define %q", c.file, line, c.name)
			}
		}
		for _, line := range c.refs {
			if IsDefinition(c.file, line, c.name) {
				t.Errorf("%s: %q should not define %q", c.file, line, c.name)
			}
		}
	}
}

func TestEveryPatternCompiles(t *testing.T) {
	for lang, patterns := range defPatterns {
		for _, p := range patterns {
			if _, err := regexp.Compile(strings.ReplaceAll(p.re, "NAME", "münze_1")); err != nil {
				t.Errorf("%s: %v", lang, err)
			}
		}
	}
	// The loose pattern is handed to jj (Rust regex); it must at least be
	// valid here too, and match the plain cases.
	re := regexp.MustCompile(DefinitionPattern("retry"))
	for _, line := range []string{
		"def retry(fn):", "pub fn retry() {", "func (s *S) retry() {", "CREATE TABLE retry (", "let mut retry = 1;",
		"defmodule App.retry do", "  let assert retry = x",
		"retry() {", "function retry {", "export retry=1", "  local retry=1", // shell
		"retry = 3", "retry: int = 3", "server.retry = true", // column 0: Python, TOML
		"\tretry := 1", "\tx, retry := f()", "\tretry = 100", // Go
		"[retry]", "[[server.retry]]", "  @retry 5", // TOML tables, Elixir attributes
	} {
		if !re.MatchString(line) {
			t.Errorf("DefinitionPattern does not match %q", line)
		}
	}
	for _, line := range []string{"x = retry(1)", "\tretry()", "  retry();", "\t\tretry = 1", "if retry == 3:"} {
		if re.MatchString(line) {
			t.Errorf("DefinitionPattern matches %q", line)
		}
	}
	// Every line that DefinitionPattern is meant to find is also a
	// definition by the per-language patterns.
	for file, line := range map[string]string{"a.sh": "retry() {", "a.py": "retry = 3", "a.toml": "server.retry = true", "a.go": "\tretry = 100", "a.ex": "  @retry 5"} {
		if !IsDefinition(file, line, "retry") {
			t.Errorf("%s: %q is not a definition", file, line)
		}
	}
}

func TestStrength(t *testing.T) {
	for _, c := range []struct {
		file, line, name string
		want             Strength
	}{
		{"a.go", "func Total(lines []Line) int {", "Total", Strong},
		{"a.go", "type Line struct {", "Line", Strong},
		{"a.go", "var ErrX = errors.New(\"x\")", "ErrX", Strong},
		{"a.go", "\tErrX = errors.New(\"x\")", "ErrX", Weak},
		{"a.go", "\tTotal int", "Total", Weak},
		{"a.go", "\tcfg := load()", "cfg", Weak},
		{"a.go", "\tcfg = load()", "cfg", Weak}, // accepted: same shape as a block member
		{"a.go", "\tuse(cfg)", "cfg", NoDefinition},
		{"a.gleam", "pub fn double(x) {", "double", Strong},
		{"a.gleam", "  let double = 2", "double", Weak},
		{"a.gleam", "  Circle(radius: Float)", "Circle", Weak},
		{"a.rs", "    let parse = 1;", "parse", Weak},
		{"a.rs", "fn parse() {", "parse", Strong},
		{"a.ts", "export type User = {", "User", Strong},
	} {
		if got := Definition(c.file, c.line, c.name); got != c.want {
			t.Errorf("Definition(%s, %q, %s) = %d, want %d", c.file, c.line, c.name, got, c.want)
		}
	}
}

func TestRank(t *testing.T) {
	m := []Match{
		{Path: "z/other.go", Line: 3},
		{Path: "pkg/a.go", Line: 9},
		{Path: "pkg/a.go", Line: 2, Def: true},
		{Path: "pkg/b.go", Line: 1},
		{Path: "aaa/first.go", Line: 5, Def: true},
		{Path: "pkg/a.go", Line: 4},
		{Path: "pkg/b.go", Line: 7, Def: true},
		{Path: "pkg/sub/c.go", Line: 1},
		{Path: "pkg/a.go", Line: 1, Def: true, Weak: true},
	}
	Rank(m, "pkg/a.go")
	var got []string
	for _, x := range m {
		s := x.Path + ":" + string(rune('0'+x.Line))
		if x.Def {
			s += " def"
		}
		if x.Weak {
			s += " weak"
		}
		got = append(got, s)
	}
	want := []string{
		"pkg/a.go:2 def", "pkg/b.go:7 def", "aaa/first.go:5 def", "pkg/a.go:1 def weak",
		"pkg/a.go:4", "pkg/a.go:9", "pkg/b.go:1", "pkg/sub/c.go:1", "z/other.go:3",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Rank:\n got %v\nwant %v", got, want)
	}
}
