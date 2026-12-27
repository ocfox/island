package cli

import (
	"flag"
	"testing"
)

func TestParseArgsFlexible(t *testing.T) {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	name := fs.String("name", "", "")
	plan := fs.Bool("plan", false, "")
	rotate := fs.Bool("rotate-kix-key", false, "")
	port := fs.Int("p", 22, "")

	if err := parseArgsFlexible(fs, []string{"chest", "--name", "chest2", "--plan", "--rotate-kix-key", "-p", "2222"}); err != nil {
		t.Fatal(err)
	}
	if fs.NArg() != 1 || fs.Arg(0) != "chest" {
		t.Fatalf("unexpected positional args: %v", fs.Args())
	}
	if *name != "chest2" || !*plan || !*rotate || *port != 2222 {
		t.Fatalf("unexpected flags: name=%q plan=%v rotate=%v port=%d", *name, *plan, *rotate, *port)
	}
}
