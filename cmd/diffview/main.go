// Command diffview serves a local web UI for reviewing jj diffs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"diffview/internal/jj"
	"diffview/internal/server"
)

const usage = `usage: diffview [flags] [revset...]

Opens a web view of the diff of the given changes (default: @). Several
revsets are combined and must form one contiguous range. This is only the
initial selection: the page's change list can select any other change or range.

flags:
`

func main() {
	err := run(os.Args[1:])
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	fmt.Fprintln(os.Stderr, "diffview:", err)
	os.Exit(1)
}

func run(args []string) error {
	fs := flag.NewFlagSet("diffview", flag.ContinueOnError)
	port := fs.Int("port", 0, "port to listen on (default: one derived from the repo path, or any free port if that is taken)")
	noOpen := fs.Bool("no-open", false, "do not open the browser")
	scan := fs.Duration("scan-interval", server.DefaultScanInterval,
		"how often to check tracked files for uncommitted edits while a page is open; read-only (0 = never)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	revsets, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(revsets) == 0 {
		revsets = []string{"@"}
	}

	repo, err := jj.Open(".")
	if errors.Is(err, jj.ErrNotRepo) {
		return errors.New("not inside a jj repository; run diffview from a jj workspace")
	} else if err != nil {
		return err
	}
	ctx := context.Background()
	// A failed snapshot (say, a stale working copy) only means uncommitted
	// edits may be missing; the committed changes can still be reviewed.
	if err := repo.Snapshot(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "diffview: warning: could not snapshot the working copy: %v\n", err)
	}
	from, to, err := repo.Resolve(ctx, revsets)
	if err != nil {
		return err
	}

	ln, err := listen(*port, repo.Root)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s/", ln.Addr())
	fmt.Println(url)
	if !*noOpen {
		openBrowser(url)
	}
	opts := server.Options{From: from, To: to, ScanInterval: *scan}
	if *scan <= 0 {
		opts.ScanInterval = -1
	}
	return http.Serve(ln, server.New(repo, opts))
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
func listen(port int, root string) (net.Listener, error) {
	if port != 0 {
		return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	}
	want := defaultPort(root)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", want))
	if err == nil {
		return ln, nil
	}
	fmt.Fprintf(os.Stderr, "diffview: port %d (this repo's usual one) is in use; using a free port — saved preferences and viewed marks are per port\n", want)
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

func openBrowser(url string) {
	for _, opener := range []string{"open", "xdg-open"} {
		path, err := exec.LookPath(opener)
		if err != nil {
			continue
		}
		// Openers fail quietly unless we relay what they said: a remote
		// $BROWSER helper, for one, explains on stderr why nothing opened.
		go func() {
			out, err := exec.Command(path, url).CombinedOutput()
			if err == nil {
				return
			}
			fmt.Fprintf(os.Stderr, "diffview: %s could not open the browser (%v); open the URL above yourself\n", opener, err)
			seen := map[string]bool{}
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" && !seen[line] {
					seen[line] = true
					fmt.Fprintf(os.Stderr, "  %s\n", line)
				}
			}
		}()
		return
	}
	fmt.Fprintln(os.Stderr, "diffview: no `open` or `xdg-open` found; open the URL yourself")
}
