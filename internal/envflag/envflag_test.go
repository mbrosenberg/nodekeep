package envflag

import (
	"flag"
	"io"
	"testing"
)

func TestParse(t *testing.T) {
	t.Setenv("TEST_PUBLIC_URL", "from-env")
	t.Setenv("TEST_LISTEN", "from-env")
	t.Setenv("TEST_DEMO_MODE", "true")

	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	url := flags.String("public-url", "default", "")
	listen := flags.String("listen", "default", "")
	other := flags.String("other", "default", "")
	demo := flags.Bool("demo", false, "")
	if err := Parse(flags, []string{"--listen", "from-args"}, "TEST_", map[string]string{"demo": "TEST_DEMO_MODE"}); err != nil {
		t.Fatal(err)
	}
	if *url != "from-env" || *listen != "from-args" || *other != "default" || !*demo {
		t.Errorf("url %q, listen %q, other %q, demo %t", *url, *listen, *other, *demo)
	}
}

func TestParseReportsInvalidVariable(t *testing.T) {
	t.Setenv("TEST_DEMO", "maybe")
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("demo", false, "")
	if err := Parse(flags, nil, "TEST_", nil); err == nil {
		t.Error("Parse() = nil, want an error")
	}
}
