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

func TestDefaultPortIsStablePerRepo(t *testing.T) {
	a, b := defaultPort("/home/u/src/one"), defaultPort("/home/u/src/two")
	if a != defaultPort("/home/u/src/one") || a == b {
		t.Errorf("ports %d, %d", a, b)
	}
	for _, p := range []int{a, b, defaultPort(""), defaultPort("/")} {
		if p < 20000 || p >= 60000 {
			t.Errorf("port %d out of range", p)
		}
	}
}

func TestListenFallsBackWhenTheDefaultPortIsTaken(t *testing.T) {
	first, err := listen(0, "/some/repo")
	if err != nil {
		t.Skipf("default port unavailable here: %v", err)
	}
	defer first.Close()
	second, err := listen(0, "/some/repo")
	if err != nil {
		t.Fatalf("no fallback: %v", err)
	}
	defer second.Close()
	if first.Addr().String() == second.Addr().String() {
		t.Error("two listeners on one address")
	}
}
