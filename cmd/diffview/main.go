// Command diffview serves a local web UI for reviewing jj diffs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/smweber/diffview/internal/comments"
	"github.com/smweber/diffview/internal/jj"
	"github.com/smweber/diffview/internal/lsp"
	"github.com/smweber/diffview/internal/server"
	"github.com/smweber/diffview/skill"
)

// help is everything `diffview --help` prints. It is written for someone —
// or a coding agent — who has never seen diffview and should not have to
// experiment: one screen, 80 columns (TestHelpFitsOneScreen pins both).
const help = `diffview - review jj (Jujutsu) diffs in a local web page, with line comments
Run it inside a jj workspace. Arguments are jj revsets, not git refs.

usage: diffview [flags] [revset...]  |  diffview --version
  diffview                 the working-copy change (@)
  diffview @-              one change
  diffview 'trunk()..@'    a range as one diff (must be contiguous)
  diffview --wait @        show @, wait for the review, print it

flags:
  --wait               block until "Finish review", print the review, exit 0
  --port N             port on 127.0.0.1 (default: a stable one per repo)
  --no-open            do not open a browser, only print the URL
  --scan-interval D    how often to look for uncommitted edits (2s; 0 = off)
  --no-lsp             never start a language server (they may write caches)

For coding agents:
  --wait blocks until the human clicks "Finish review", then prints their
  review as markdown on stdout and exits 0; the URL and all logs go to stderr.
  Run it with no (or a very long) timeout, or in the background; act on it.
  To only show a diff: no --wait, in the background; give the human the URL.
  --install-skill [--skill-dir D]: install the agent skill (~/.claude/skills)

Opens a browser ($BROWSER, or open/xdg-open) and always prints the URL. Never
rewrites history or edits files; review comments are kept under .jj/diffview/.
`

// version is the release this binary was built as: the tag, set by the
// release build (-ldflags "-X main.version=v1.2.3", see
// .github/workflows/release.yml). Other builds fall back on what the Go
// toolchain recorded (buildVersion).
var version = ""

// buildVersion is what --version prints: the release tag, or for a
// `go install module@version` build that module version, or "dev" with the
// commit a local build was made from when Go knows it.
func buildVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 12 {
			return "dev (" + s.Value[:12] + ")"
		}
	}
	return "dev"
}

// Exit codes.
const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitInterrupted = 130 // 128 + SIGINT, as a shell reports it
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main with its streams passed in. With --wait, stdout carries the
// finished review and nothing else.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diffview", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors and help are printed here, our way
	port := fs.Int("port", 0, "")
	noOpen := fs.Bool("no-open", false, "")
	wait := fs.Bool("wait", false, "")
	scan := fs.Duration("scan-interval", server.DefaultScanInterval, "")
	noLSP := fs.Bool("no-lsp", false, "")
	showVersion := fs.Bool("version", false, "")
	installSkill := fs.Bool("install-skill", false, "")
	skillDir := fs.String("skill-dir", "", "")
	revsets, err := parseArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, help)
		return exitOK
	} else if err != nil {
		// The flag package words it for single-dash flags.
		msg := strings.Replace(err.Error(), "flag provided but not defined: -", "unknown flag: --", 1)
		fmt.Fprintf(stderr, "diffview: %s\nsee diffview --help\n", msg)
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, "diffview", buildVersion())
		return exitOK
	}
	if *skillDir != "" && !*installSkill {
		fmt.Fprintln(stderr, "diffview: --skill-dir goes with --install-skill\nsee diffview --help")
		return exitUsage
	}
	if *installSkill {
		return runInstallSkill(*skillDir, len(revsets) > 0, stdout, stderr)
	}
	if len(revsets) == 0 {
		revsets = []string{"@"}
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "diffview:", err)
		return exitError
	}

	repo, err := jj.Open(".")
	if errors.Is(err, jj.ErrNotRepo) {
		return fail(errors.New("not inside a jj repository; run diffview from a jj workspace (see diffview --help)"))
	} else if err != nil {
		return fail(err)
	}
	ctx := context.Background()
	// A failed snapshot (say, a stale working copy) only means uncommitted
	// edits may be missing; the committed changes can still be reviewed.
	if err := repo.Snapshot(ctx); err != nil {
		fmt.Fprintf(stderr, "diffview: warning: could not snapshot the working copy: %v\n", err)
	}
	from, to, err := repo.Resolve(ctx, revsets)
	if err != nil {
		return fail(err)
	}

	ln, err := listen(*port, repo.Root, stderr)
	if err != nil {
		return fail(err)
	}
	url := fmt.Sprintf("http://%s/", ln.Addr())
	if *wait {
		// stdout belongs to the review; whoever reads it must not have to
		// tell a URL from feedback.
		fmt.Fprintln(stderr, url)
		fmt.Fprintln(stderr, "diffview: waiting for the review; click \"Finish review\" in the page to send it")
	} else {
		fmt.Fprintln(stdout, url)
	}
	if !*noOpen {
		openBrowser(url, stderr)
	}

	type review struct{ markdown, archive string }
	finished := make(chan review, 1)
	quit := make(chan struct{})
	opts := server.Options{From: from, To: to, ScanInterval: *scan, Wait: *wait,
		OnFinish: func(md, archive string) { finished <- review{md, archive} },
		OnQuit:   func() { close(quit) }}
	if !*noLSP {
		// Nothing is started here: a language server comes up when the
		// reader first asks for a definition in a file of its language.
		// Whatever is running then is stopped on every way out of run.
		opts.LSP = lsp.NewManager(repo.Root, lsp.Options{})
		defer opts.LSP.Close()
	}
	if *scan <= 0 {
		opts.ScanInterval = -1
	}
	srv := &http.Server{Handler: server.New(repo, opts)}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	// A reader that went away must not kill the process in the middle of a
	// hand-over (the Go runtime exits on SIGPIPE from stdout otherwise): the
	// failed write is reported below, with where the review can be found.
	signal.Ignore(syscall.SIGPIPE)

	// stop ends the server gracefully: requests in flight (the page's
	// "finish" among them) get their answers; a straggler is cut off.
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(ctx) != nil {
			srv.Close()
		}
	}
	select {
	case rev := <-finished:
		stop()
		// The archive keeps a copy of exactly what is printed.
		copyAt := ""
		if rev.archive != "" {
			copyAt = strings.TrimSuffix(rev.archive, ".json") + ".md"
		}
		if _, err := io.WriteString(stdout, rev.markdown); err != nil {
			fmt.Fprintf(stderr, "diffview: the review could not be written to stdout: %v\n", err)
			if copyAt != "" {
				fmt.Fprintf(stderr, "diffview: it is saved in %s\n", copyAt)
			} else {
				fmt.Fprintf(stderr, "diffview: it had no comments (%q)\n", comments.NoComments)
			}
			return exitError
		}
		if copyAt != "" {
			fmt.Fprintf(stderr, "diffview: review sent; a copy is in %s\n", copyAt)
		} else {
			fmt.Fprintln(stderr, "diffview: review sent (no comments)")
		}
		return exitOK
	case <-signals:
		// Nothing is owed to anyone: open event streams would only make a
		// graceful shutdown wait.
		srv.Close()
		if *wait {
			fmt.Fprintln(stderr, "diffview: interrupted before the review was finished; comments so far are kept for the next run")
		}
		return exitInterrupted
	case <-quit:
		// The page has its answer; the event streams would only make a
		// graceful shutdown wait.
		srv.Close()
		fmt.Fprintln(stderr, "diffview: stopped from the page")
		return exitOK
	case err := <-failed:
		return fail(err)
	}
}

// runInstallSkill is --install-skill: the embedded SKILL.md goes to
// <dir>/diffview/, dir being ~/.claude/skills unless --skill-dir says
// otherwise. No repository is needed.
func runInstallSkill(dir string, withRevsets bool, stdout, stderr io.Writer) int {
	if withRevsets {
		fmt.Fprintln(stderr, "diffview: --install-skill takes no revsets\nsee diffview --help")
		return exitUsage
	}
	if dir == "" {
		var err error
		if dir, err = skill.DefaultDir(); err != nil {
			fmt.Fprintln(stderr, "diffview: no home directory for the skill; give --skill-dir:", err)
			return exitError
		}
	}
	path, res, err := skill.Install(dir)
	if err != nil {
		fmt.Fprintln(stderr, "diffview: installing the skill:", err)
		return exitError
	}
	switch res {
	case skill.Created:
		fmt.Fprintln(stdout, "installed the diffview skill:", path)
	case skill.Updated:
		fmt.Fprintln(stdout, "updated the diffview skill:", path)
	default:
		fmt.Fprintln(stdout, "the diffview skill is up to date:", path)
	}
	return exitOK
}

// defaultPort gives each repo its own port, the same on every run. The
// browser keys localStorage (preferences, viewed marks) on the origin, port
// included, so a random port would forget them at every restart.
func defaultPort(root string) int {
	h := fnv.New32a()
	h.Write([]byte(root))
	return 20000 + int(h.Sum32()%40000)
}

// listen binds 127.0.0.1 on the requested port; with none requested, on
// the repo's default port, or on any free one if that is in use.
func listen(port int, root string, stderr io.Writer) (net.Listener, error) {
	if port != 0 {
		return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	}
	want := defaultPort(root)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", want))
	if err == nil {
		return ln, nil
	}
	fmt.Fprintf(stderr, "diffview: port %d (this repo's usual one) is in use; using a free port — saved preferences, viewed marks and unsaved comment drafts are per port\n", want)
	return net.Listen("tcp", "127.0.0.1:0")
}

// parseArgs lets flags and revsets be mixed in any order, which the flag
// package alone does not: it stops at the first positional argument.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// browserCommand picks what opens url: $BROWSER when it is set (the usual
// way to say how, and the only one that works where the browser is on
// another machine), else the desktop's opener. name is for messages; ok
// is false when there is nothing to run.
//
// $BROWSER is a command, possibly with arguments; the URL replaces a "%s"
// in it or is added at the end. (Of a colon-separated list, as some
// tools allow, the first entry is used.)
func browserCommand(url string, getenv func(string) string, lookPath func(string) (string, error)) (name string, argv []string, ok bool) {
	if fields := strings.Fields(strings.SplitN(getenv("BROWSER"), ":", 2)[0]); len(fields) > 0 {
		if path, err := lookPath(fields[0]); err == nil {
			argv = []string{path}
			placed := false
			for _, f := range fields[1:] {
				if strings.Contains(f, "%s") {
					f = strings.ReplaceAll(f, "%s", url)
					placed = true
				}
				argv = append(argv, f)
			}
			if !placed {
				argv = append(argv, url)
			}
			return "$BROWSER (" + fields[0] + ")", argv, true
		}
	}
	for _, opener := range []string{"open", "xdg-open"} {
		if path, err := lookPath(opener); err == nil {
			return opener, []string{path, url}, true
		}
	}
	return "", nil, false
}

func openBrowser(url string, stderr io.Writer) {
	name, argv, ok := browserCommand(url, os.Getenv, exec.LookPath)
	if !ok {
		fmt.Fprintln(stderr, "diffview: nothing to open a browser with ($BROWSER, open, xdg-open); open the URL yourself")
		return
	}
	// Openers fail quietly unless we relay what they said: a remote
	// $BROWSER helper, for one, explains on stderr why nothing opened.
	go func() {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err == nil {
			return
		}
		fmt.Fprintf(stderr, "diffview: %s could not open the browser (%v); open the URL above yourself\n", name, err)
		seen := map[string]bool{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line != "" && !seen[line] {
				seen[line] = true
				fmt.Fprintf(stderr, "  %s\n", line)
			}
		}
	}()
}
