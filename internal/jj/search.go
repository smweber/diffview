package jj

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"time"
)

// SearchHit is one matching line of `jj file search`.
type SearchHit struct {
	Path string
	Line int    // 1-based
	Text string // the line as jj printed it, cut at SearchLimits.LineBytes
}

// SearchLimits bounds a search. Whatever the repository holds, a search
// costs at most this much time, memory and output.
type SearchLimits struct {
	Hits      int           // stop after this many matching lines
	Bytes     int           // ... or this much output read
	LineBytes int           // keep at most this much of one line
	Timeout   time.Duration // give up (with an error) after this long
}

// DefaultSearchLimits is what the server uses.
var DefaultSearchLimits = SearchLimits{Hits: 2000, Bytes: 4 << 20, LineBytes: 16 << 10, Timeout: 15 * time.Second}

// Search looks for lines matching a regular expression in every file of
// rev (`jj file search`, jj 0.47): the files as they are in that commit,
// not on disk, so any side of any diff can be searched and nothing is
// snapshotted. Binary files are skipped. Hits come in path order.
//
// The output is read as it is produced and jj is stopped once a limit is
// reached; truncated says so. The pattern is Rust regex syntax and travels
// as one argv entry; rev should be a commit or change id.
func (r *Repo) Search(ctx context.Context, rev, pattern string, lim SearchLimits) (hits []SearchHit, truncated bool, err error) {
	if lim.Timeout <= 0 {
		lim.Timeout = Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, lim.Timeout)
	defer cancel()
	args := []string{"--no-pager", "--color=never", "-R", r.Root, "--ignore-working-copy",
		"file", "search", "--revision=" + rev, "--line-number", "--skip-binary", "--pattern=regex:" + pattern}
	cmd := exec.CommandContext(ctx, "jj", args...)
	cmd.Dir = r.Root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	hits, truncated, readErr := readHits(stdout, lim)
	if truncated {
		cancel() // enough: stop jj rather than drain what nobody will read
	}
	io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	switch {
	case truncated:
		return hits, true, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, false, fmt.Errorf("jj file search: %w", context.DeadlineExceeded)
	case ctx.Err() != nil:
		return nil, false, fmt.Errorf("jj file search: %w", ctx.Err())
	case waitErr != nil:
		return nil, false, &Error{Args: args[4:], Stderr: stderr.String()}
	case readErr != nil:
		return nil, false, readErr
	}
	return hits, false, nil
}

// readHits parses "path:line:text" lines until the input ends or a limit
// is reached.
func readHits(r io.Reader, lim SearchLimits) (hits []SearchHit, truncated bool, err error) {
	br := bufio.NewReaderSize(r, 64<<10)
	read := 0
	for {
		line, n, err := readLine(br, lim.LineBytes)
		read += n
		if n > 0 {
			if hit, ok := parseHit(line); ok {
				hits = append(hits, hit)
			}
		}
		if err == io.EOF {
			return hits, false, nil
		} else if err != nil {
			return hits, false, err
		}
		if (lim.Hits > 0 && len(hits) >= lim.Hits) || (lim.Bytes > 0 && read >= lim.Bytes) {
			return hits, true, nil
		}
	}
}

// readLine reads one line, without its "\n", keeping at most keep bytes of
// it (0 = all) but consuming all of it: one minified file must not eat the
// whole budget of memory. n is the number of bytes consumed.
func readLine(br *bufio.Reader, keep int) (line []byte, n int, err error) {
	for {
		chunk, err := br.ReadSlice('\n')
		n += len(chunk)
		if room := keep - len(line); keep <= 0 || room > 0 {
			if keep > 0 && len(chunk) > room {
				line = append(line, chunk[:room]...)
			} else {
				line = append(line, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return bytes.TrimSuffix(line, []byte("\n")), n, err
	}
}

// parseHit splits "path:line:text". jj does not quote the path, so the
// split is at the first ":<digits>:" — right unless the path itself
// contains such a run, which then yields a hit on a path that does not
// exist (it is shown, and opening it says "no such path").
func parseHit(line []byte) (SearchHit, bool) {
	for from := 0; ; {
		i := bytes.IndexByte(line[from:], ':')
		if i < 0 {
			return SearchHit{}, false
		}
		at := from + i
		end := at + 1
		for end < len(line) && line[end] >= '0' && line[end] <= '9' {
			end++
		}
		if end > at+1 && end-at <= 10 && end < len(line) && line[end] == ':' && at > 0 {
			no, _ := strconv.Atoi(string(line[at+1 : end]))
			if no > 0 {
				return SearchHit{Path: string(line[:at]), Line: no, Text: string(line[end+1:])}, true
			}
		}
		from = at + 1
	}
}
