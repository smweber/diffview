package main

import (
	"flag"
	"io"
	"reflect"
	"testing"
)

func TestParseArgsMixesFlagsAndRevsets(t *testing.T) {
	fs := flag.NewFlagSet("diffview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "")
	noOpen := fs.Bool("no-open", false, "")
	got, err := parseArgs(fs, []string{"@-", "--no-open", "main..@", "--port", "8123"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"@-", "main..@"}) || *port != 8123 || !*noOpen {
		t.Errorf("revsets = %v, port = %d, noOpen = %v", got, *port, *noOpen)
	}
	if _, err := parseArgs(fs, []string{"--bogus"}); err == nil {
		t.Error("unknown flag accepted")
	}
	if got, err := parseArgs(fs, nil); err != nil || len(got) != 0 {
		t.Errorf("no args: %v %v", got, err)
	}
}
