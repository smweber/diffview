// Command diffview serves a local web UI for reviewing jj diffs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
revsets are combined and must form one contiguous range.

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
	port := fs.Int("port", 0, "port to listen on (default: any free port)")
	noOpen := fs.Bool("no-open", false, "do not open the browser")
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

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s/", ln.Addr())
	fmt.Println(url)
	if !*noOpen {
		openBrowser(url)
	}
	return http.Serve(ln, server.New(repo, from, to))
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
