package agent

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

func TestMissingVariable(t *testing.T) {
	environment := map[string]string{"DB_HOST": "db", "API_TOKEN": "", "PIN": ""}
	for line, want := range map[string]string{
		"error: environment variable PHOTOS_SECRET_KEY is missing":              "PHOTOS_SECRET_KEY",
		"Missing required environment variable: SECRET_KEY_BASE":                "SECRET_KEY_BASE",
		`FATAL required env var "DATABASE_URL" was not provided`:                "DATABASE_URL",
		"DATABASE_URL must be set":                                              "DATABASE_URL",
		"You must specify POSTGRES_PASSWORD to a non-empty value":               "POSTGRES_PASSWORD",
		"Error: JWT_SECRET is not set":                                          "JWT_SECRET",
		"JWT_SECRET is required but was undefined":                              "JWT_SECRET",
		"/entrypoint.sh: line 4: ADMIN_EMAIL: unbound variable":                 "ADMIN_EMAIL",
		"/entrypoint.sh: 4: ADMIN_EMAIL: parameter not set":                     "ADMIN_EMAIL",
		"KeyError: 'DJANGO_SECRET_KEY'":                                         "DJANGO_SECRET_KEY",
		"API_TOKEN cannot be empty":                                             "API_TOKEN",
		"config: DB_HOST is ok, but SMTP_HOST is undefined":                     "SMTP_HOST",
		"please set APP_KEY":                                                    "APP_KEY",
		"error: Environment variable not found: DATABASE_URL.":                  "DATABASE_URL",
		"The SECRET_KEY setting must not be empty.":                             "SECRET_KEY",
		"Invalid environment variables: { DATABASE_URL: [ 'Required' ] }":       "DATABASE_URL",
		"You need to specify one of MYSQL_ROOT_PASSWORD, MYSQL_RANDOM_PASSWORD": "MYSQL_ROOT_PASSWORD",
		"error: no JWT_SECRET provided":                                         "JWT_SECRET",
		"fatal: JWT_SECRET has not been set":                                    "JWT_SECRET",
		"JWT_SECRET isn't set":                                                  "JWT_SECRET",
		"TOKEN is missing":                                                      "TOKEN",
		"SECRET must be set":                                                    "SECRET",
		"Error: DOMAIN is required":                                             "DOMAIN",
		"environment variable PASSWORD is not set":                              "PASSWORD",
		"PIN: missing":                             "PIN", // The Compose file has it, without a value.
		"DB_HOST is required":                      "",    // It has a value.
		"DEBUG_MODE is set":                        "",
		"DEBUG_MODE is not set, using the default": "",
		`The "SMTP_HOST" variable is not set. Defaulting to a blank string.`:       "",
		"Error [ERR_MODULE_NOT_FOUND]: Cannot find package 'x'":                    "",
		"code: 'MODULE_NOT_FOUND', requireStack: []":                               "",
		"/lib/libc.so.6: version `GLIBC_2.34' not found (required by /app/server)": "",
		"password authentication failed for user photos":                           "",
		"WARN LOG_LEVEL not set, using info":                                       "",
		"REDIS_URL not set. Falling back to memory":                                "",
		"[warn] REDIS_URL not provided, using memory":                              "",
		"warning: SMTP_HOST is not set, mail is off":                               "",
		"INFO: OIDC_CLIENT_ID not set, single sign-on is off":                      "",
		`{"level":"warn","msg":"SMTP_HOST is not set"}`:                            "",
		`{"msg":"SMTP_HOST is not set","level":"warn"}`:                            "",
		"Set LOG_LEVEL to debug for more":                                          "",
		"npm notice set NPM_CONFIG_UPDATE_NOTIFIER":                                "",
		"error: for details set RUST_BACKTRACE=1":                                  "",
		"ERROR: missing configuration":                                             "",
		"FATAL: required value not set":                                            "",
		"TLS is required":                                                          "",
		"error: " + strings.Repeat("A", 100) + "_B is missing":                     "",
	} {
		if got := missingIn(environment, line); got != want {
			t.Errorf("missingIn(%q) = %q, want %q", line, got, want)
		}
	}
}

// What a program says last tells why it has ended.
func TestRequest(t *testing.T) {
	for name, test := range map[string]struct {
		lines []string
		want  string
	}{
		"an error":              {[]string{"starts", "error: A_KEY is missing"}, "A_KEY"},
		"a remark at the end":   {[]string{"starts", "A_KEY is not set"}, "A_KEY"},
		"a remark before":       {[]string{"SMTP_HOST is not set", "error: migration 12 failed"}, ""},
		"a warning before":      {[]string{"WARN: SMTP_HOST is not set, mail is off", "error: connect ECONNREFUSED photos-db:5432"}, ""},
		"another error":         {[]string{"error: SMTP_HOST is missing", "FATAL: connection refused db:5432"}, ""},
		"an error, and the end": {[]string{"error: A_KEY is missing", "error: cannot load the configuration", "npm ERR! code ELIFECYCLE"}, "A_KEY"},
		"a remark, and the end": {[]string{"A_KEY is not set", "npm ERR! code ELIFECYCLE", "error: exit status 1"}, "A_KEY"},
		"an error over remarks": {[]string{"error: A_KEY is missing", "B_KEY is not set"}, "A_KEY"},
		"the last error":        {[]string{"error: A_KEY is missing", "error: B_KEY is missing"}, "B_KEY"},
		"a list": {[]string{
			"[ERROR] [Entrypoint]: Database is uninitialized and password option is not specified",
			"You need to specify one of the following as an environment variable:", "- MYSQL_ROOT_PASSWORD", "- MYSQL_ALLOW_EMPTY_PASSWORD",
		}, "MYSQL_ROOT_PASSWORD"},
		"the rest of a list": {[]string{"Missing environment variables:", "- DB_HOST", "- DB_NAME", "- DB_USER"}, "DB_NAME"},
	} {
		var asks request
		for _, line := range test.lines {
			asks.read(map[string]string{"DB_HOST": "db"}, line, false)
		}
		if asks.variable != test.want {
			t.Errorf("%s: variable = %q, want %q", name, asks.variable, test.want)
		}
	}
}

// threadTime returns how long this thread has computed. Other programs on a busy machine do not count.
func threadTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_THREAD, &usage); err != nil {
		t.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// A container decides what it writes, and the app does not work while Nodekeep reads it. The race
// detector makes this many times slower.
func TestDescribeCrashIsFast(t *testing.T) {
	c := crashed{Ending: docker.Ending{Name: "photos-web", State: "exited", ExitCode: 1}}
	for range maxCrashLines {
		c.lines = append(c.lines, docker.LogLine{Message: strings.Repeat("A_B ", 4000)})
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	start := threadTime(t)
	c.describe(t.Context(), command.NewRedactor([]string{"fake-password"}))
	if took := threadTime(t) - start; took > 20*time.Second {
		t.Errorf("describe() took %s", took)
	}

	// Once the time is over, the run goes back.
	c.lines = []docker.LogLine{{Message: "error: DB_PASSWORD is missing"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if crash := c.describe(ctx, command.NewRedactor(nil)); crash.Reason != "photos-web did not start: it ended with code 1" || len(crash.Lines) != 2 {
		t.Errorf("crash = %+v", crash)
	}
}

func TestCanGet(t *testing.T) {
	app, service := crashed{Ending: docker.Ending{Stack: "photos", Service: "web"}}, crashed{Ending: docker.Ending{Stack: "traefik"}}
	if missing, hint := app.canGet("DB_PASSWORD", nil); missing != "DB_PASSWORD" || hint != "" {
		t.Errorf("canGet() = %q, %q", missing, hint)
	}
	// An image could ask for what belongs to another service.
	if missing, hint := app.canGet("DB_PASSWORD", map[string]bool{"DB_PASSWORD": true}); missing != "" || !strings.Contains(hint, "web does not get it") {
		t.Errorf("canGet() of a secret = %q, %q", missing, hint)
	}
	if missing, hint := service.canGet("DB_PASSWORD", nil); missing != "" || hint == "" {
		t.Errorf("canGet() of a service = %q, %q", missing, hint)
	}
}

func TestReason(t *testing.T) {
	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	for want, c := range map[string]crashed{
		"it ended with code 1":                           {Ending: docker.Ending{State: "exited", ExitCode: 1}},
		"it needed more memory than its limit of 512 MB": {Ending: docker.Ending{State: "exited", ExitCode: 137, OutOfMemory: true, MemoryLimit: 512 << 20}},
		"the node had no memory left":                    {Ending: docker.Ending{State: "exited", ExitCode: 137, OutOfMemory: true}},
		"its health check fails":                         {Ending: docker.Ending{State: "running", Unhealthy: true}},
		"it ends with code 2 again and again":            {Ending: docker.Ending{State: "restarting", ExitCode: 2, Restarts: 4}},
		"it ends again and again":                        {Ending: docker.Ending{State: "running", Restarts: 4}},
		"it was not ready in time":                       {Ending: docker.Ending{State: "running"}},
		"port 8088 of the node is in use":                {Ending: docker.Ending{State: "created", Error: "driver failed programming external connectivity on endpoint wiki: Bind for 0.0.0.0:8088 failed: port is already allocated"}},
		"port 80 of the node is in use":                  {Ending: docker.Ending{State: "created", Error: "failed to bind host port for 0.0.0.0:80:172.18.0.2:80/tcp: listen tcp4 0.0.0.0:80: bind: address already in use"}},
		"Docker cannot run it":                           {Ending: docker.Ending{State: "created", Error: `exec: "server": executable file not found in $PATH`}},
		"its image is made for " + other + ", and this node is " + runtime.GOARCH: {Ending: docker.Ending{State: "exited", ExitCode: 255}, architecture: other},
		// A script without its first line has the same error from Linux.
		"it ended with code 126": {Ending: docker.Ending{State: "exited", ExitCode: 126}, architecture: runtime.GOARCH},
	} {
		if got, hint := c.reason(""); got != want || hint == "" {
			t.Errorf("reason() = %q, %q, want %q", got, hint, want)
		}
	}
	if got, _ := (crashed{Ending: docker.Ending{State: "exited", ExitCode: 1}}).reason("DB_PASSWORD"); got != "DB_PASSWORD is missing" {
		t.Errorf("reason() = %q", got)
	}
}

func TestDescribeCrash(t *testing.T) {
	start := time.Date(2026, 5, 3, 7, 41, 2, 0, time.UTC)
	said := func(lines ...string) (list []docker.LogLine) {
		for _, line := range lines {
			list = append(list, docker.LogLine{Time: start, Message: line})
		}
		return list
	}
	c := crashed{
		Ending: docker.Ending{ID: "1", Name: "photos-web", Stack: "photos", Service: "web", State: "exited", ExitCode: 1, StartedAt: start, FinishedAt: start.Add(time.Second), Check: "curl: no answer"},
		lines:  said("photos 2.5.0 starts", "\x1b[31merror: PHOTOS_SECRET_KEY is missing\x1b[0m", "    at loadConfig (/app/config.js:41)", "", "connected to postgres://photos:fake-password@db", "bye fake-password"),
	}
	crash := c.describe(t.Context(), command.NewRedactor([]string{"fake-password"}))
	if crash.Reason != "photos-web did not start: PHOTOS_SECRET_KEY is missing" || crash.Missing != "PHOTOS_SECRET_KEY" || crash.Workload != "photos" || crash.Service != "web" {
		t.Errorf("crash = %+v", crash)
	}
	var got []string
	for _, line := range crash.Lines {
		got = append(got, line.Level+" "+line.Text)
	}
	want := []string{
		"info photos 2.5.0 starts", "error error: PHOTOS_SECRET_KEY is missing", "error at loadConfig (/app/config.js:41)",
		"info connected to postgres://db", "info bye ***", "info the container ended with code 1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines = %q, want %q", got, want)
	}

	// It runs without the variable, so that is not the reason.
	c.State, c.Unhealthy = "running", true
	if crash := c.describe(t.Context(), command.NewRedactor(nil)); crash.Reason != "photos-web did not start: its health check fails" || crash.Missing != "" {
		t.Errorf("crash = %+v", crash)
	}
	c.lines = nil
	if lines := c.describe(t.Context(), command.NewRedactor(nil)).Lines; len(lines) != 1 || lines[0].Text != "health check: curl: no answer" || lines[0].Level != store.LevelError {
		t.Errorf("lines of a health check = %+v", lines)
	}

	for range 300 {
		c.lines = append(c.lines, said(strings.Repeat("ä", 400))...)
	}
	size, lines := 0, c.describe(t.Context(), command.NewRedactor(nil)).Lines
	for _, line := range lines {
		size += len(line.Text)
	}
	if size > maxCrashBytes || len(lines) > maxCrashLines || !strings.HasPrefix(lines[len(lines)-1].Text, "health check") {
		t.Errorf("%d lines have %d bytes", len(lines), size)
	}
}

func TestSecretsIn(t *testing.T) {
	secrets := secretsIn(map[string]string{"TITLE": "Our photos", "SMTP_PASSWORD": "one", "DATABASE_URL": "postgres://photos:two@db/photos", "BROKEN": "://%"})
	if len(secrets) != 2 || !strings.Contains(strings.Join(secrets, " "), "one") || !strings.Contains(strings.Join(secrets, " "), "two") {
		t.Errorf("secretsIn() = %q", secrets)
	}
}

func TestEachCause(t *testing.T) {
	inner := docker.StartError{ID: "web"}
	other := compose.StartError{Stack: "photos"}
	var ids []string
	eachCause(fault.Newf("photos: %w", errors.Join(fmt.Errorf("web: %w", inner), docker.CannotStart(other))), func(err error) {
		switch err := err.(type) { //nolint:errorlint // It looks at each error in the chain.
		case docker.StartError:
			ids = append(ids, err.ID)
		case compose.StartError:
			ids = append(ids, err.Stack)
		}
	})
	if strings.Join(ids, " ") != "web photos" {
		t.Errorf("found %q", ids)
	}
}

// Only what this start has broken is a reason why it has failed.
func TestFailedSince(t *testing.T) {
	since := time.Now()
	before, after := since.Add(-time.Hour), since.Add(time.Second)
	for name, test := range map[string]struct {
		ending  docker.Ending
		problem string
		want    bool
	}{
		"ended now":                {docker.Ending{Name: "web", State: "exited", ExitCode: 1, FinishedAt: after}, "exit status 1", true},
		"ended before":             {docker.Ending{Name: "web", State: "exited", ExitCode: 1, FinishedAt: before}, "exit status 1", false},
		"has done its job":         {docker.Ending{Name: "web", State: "exited", FinishedAt: after}, "exit status 1", false},
		"was broken, and is named": {docker.Ending{Name: "db", State: "running", Unhealthy: true, StartedAt: before}, "dependency failed to start: container db is unhealthy", true},
		"broken":                   {docker.Ending{Name: "db", State: "running", Unhealthy: true, StartedAt: after}, "exit status 1", true},
		"waits":                    {docker.Ending{Name: "web", State: "created"}, "dependency failed to start: container db is unhealthy", false},
		"cannot start":             {docker.Ending{Name: "web", State: "created", Error: "port is taken"}, "Error response from daemon: port is taken", true},
		"could not start once":     {docker.Ending{Name: "web", State: "created", Error: "port is taken"}, "exit status 1", false},
		"works":                    {docker.Ending{Name: "web", State: "running", StartedAt: after}, "exit status 1", false},
		"has ended before":         {docker.Ending{Name: "web", State: "running", Restarts: 1, StartedAt: after}, "exit status 1", true},
		"was started again before": {docker.Ending{Name: "photos-web", State: "running", Restarts: 1, StartedAt: before}, "dependency failed to start: container photos-web-cache exited (1)", false},
		"was started again once":   {docker.Ending{Name: "web", State: "running", Restarts: 1, StartedAt: before}, "container web is not ready", false},
		"has another name":         {docker.Ending{Name: "wiki", State: "exited", ExitCode: 1, FinishedAt: before}, "container wiki-db exited (1)", false},
		"has another name too":     {docker.Ending{Name: "db", State: "exited", ExitCode: 1, FinishedAt: before}, "container wiki-db exited (1)", false},
		"is named at the end":      {docker.Ending{Name: "wiki", State: "exited", ExitCode: 1, FinishedAt: before}, `cannot start "/wiki-db", nor wiki.`, true},
		"keeps ending":             {docker.Ending{Name: "web", State: "restarting", StartedAt: after}, "exit status 1", true},
	} {
		if got := failedSince(test.ending, since, test.problem); got != test.want {
			t.Errorf("%s: failedSince() = %t", name, got)
		}
	}
}
