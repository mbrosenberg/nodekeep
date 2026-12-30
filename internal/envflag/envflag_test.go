package envflag

import (
	"flag"
	"io"
	"testing"
)

func TestParse(t *testing.T) {
	t.Setenv("TEST_PUBLIC_URL", "from-env")
	t.Setenv("TEST_LISTEN", "from-env")
	t.Setenv("TEST_CHECK", "true")

	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	url := flags.String("public-url", "default", "")
	listen := flags.String("listen", "default", "")
	other := flags.String("other", "default", "")
	check := flags.Bool("check", false, "")
	if err := Parse(flags, []string{"--listen", "from-args"}, "TEST_", "check"); err != nil {
		t.Fatal(err)
	}
	if *url != "from-env" || *listen != "from-args" || *other != "default" || *check {
		t.Errorf("url %q, listen %q, other %q, check %t", *url, *listen, *other, *check)
	}
}

func TestParseReportsInvalidVariable(t *testing.T) {
	t.Setenv("TEST_DEMO", "maybe")
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("demo", false, "")
	if err := Parse(flags, nil, "TEST_"); err == nil {
		t.Error("Parse() = nil, want an error")
	}
}
