package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/freema/vellum/internal/agent"
)

// `vellum watch` waits for tasks handed to one agent (M9). It is a plain
// HTTP client of a running vellum server: it polls GET /api/tasks and, for
// every task that becomes free to start, prints a line and optionally runs a
// command, which is how an agent that is not running gets started. It does
// not use MCP sessions or resource subscriptions, so it keeps working
// whatever a client or a future MCP revision does with those.

const watchUsage = `vellum watch waits for tasks handed to an agent and reports each one once.

Usage:
  vellum watch -agent <name> [flags]

A task is reported when it becomes free for the agent to start: it is
assigned to it and in backlog, or its claim has expired. With -exec the
command runs once per task, through the shell, with the task in its
environment:

  VELLUM_TASK_PATH   vault path of the task note
  VELLUM_TASK_TITLE  its title
  VELLUM_TASK_FROM   the agent that handed it over ("" if none)
  VELLUM_AGENT       the agent name being watched
  VELLUM_URL         the server

  vellum watch -agent codex -exec 'codex exec "Work on the vellum task $VELLUM_TASK_PATH"'

Access, first match wins:
  VELLUM_TOKEN           a bearer token to send as is
  VELLUM_CLIENT_SECRET   the server's client secret; watch gets its own token
                         that acts as the agent (VELLUM_CLIENT_ID if not "vellum")
  neither                no Authorization header, for a server with auth off

Flags:
`

type watchOptions struct {
	url      string
	agent    string
	interval time.Duration
	once     bool
	exec     string
	json     bool
	skip     bool
}

// watchTask is a task as GET /api/tasks reports it.
type watchTask struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	From  string `json:"from,omitempty"`
}

// watcher holds what runWatch needs between polls.
type watcher struct {
	opts   watchOptions
	getenv func(string) string
	client *http.Client
	stdout io.Writer
	stderr io.Writer
	token  string
	// run executes the -exec command for one task; replaced in tests.
	run func(ctx context.Context, command string, env []string) error
}

// runWatch is the `vellum watch` subcommand; it returns the exit code.
func runWatch(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var o watchOptions
	fs := flag.NewFlagSet("vellum watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), watchUsage)
		fs.PrintDefaults()
	}
	fs.StringVar(&o.url, "url", envOr(getenv, "VELLUM_URL", "http://127.0.0.1:8080"), "address of the vellum server (VELLUM_URL)")
	fs.StringVar(&o.agent, "agent", getenv("VELLUM_AGENT"), "agent name to watch for, as its whoami reports it (VELLUM_AGENT)")
	fs.DurationVar(&o.interval, "interval", 30*time.Second, "how often to ask the server")
	fs.BoolVar(&o.once, "once", false, "report what is waiting now and exit")
	fs.StringVar(&o.exec, "exec", "", "command to run for each reported task")
	fs.BoolVar(&o.json, "json", false, "print each task as a JSON line")
	fs.BoolVar(&o.skip, "skip-existing", false, "do not report tasks that were already waiting when watch started")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	switch {
	case fs.NArg() > 0:
		_, _ = fmt.Fprintf(stderr, "vellum watch: unexpected argument %q\n", fs.Arg(0))
		return 2
	case !agent.Valid(o.agent):
		_, _ = fmt.Fprintf(stderr, "vellum watch: -agent %q is not an agent name: use 1-32 characters of a-z, 0-9, - and _\n", o.agent)
		return 2
	case o.interval < time.Second:
		_, _ = fmt.Fprintln(stderr, "vellum watch: -interval must be at least 1s")
		return 2
	}
	u, err := url.Parse(o.url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		_, _ = fmt.Fprintf(stderr, "vellum watch: -url %q is not an http(s) address\n", o.url)
		return 2
	}
	o.url = strings.TrimRight(o.url, "/")

	w := &watcher{
		opts: o, getenv: getenv, stdout: stdout, stderr: stderr,
		client: &http.Client{Timeout: 20 * time.Second},
		token:  getenv("VELLUM_TOKEN"),
		run:    runShell,
	}
	return w.loop(ctx)
}

func envOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

// loop polls until the context ends (or once, with -once).
func (w *watcher) loop(ctx context.Context) int {
	seen := map[string]bool{}
	first := true
	failing := false
	for {
		tasks, err := w.poll(ctx)
		switch {
		case ctx.Err() != nil:
			return 0
		case err != nil:
			if w.opts.once {
				_, _ = fmt.Fprintln(w.stderr, "vellum watch:", err)
				return 1
			}
			if !failing { // say it once, not every interval
				_, _ = fmt.Fprintln(w.stderr, "vellum watch:", err, "(retrying)")
			}
			failing = true
		default:
			if failing {
				_, _ = fmt.Fprintln(w.stderr, "vellum watch: connected again")
			}
			failing = false
			now := map[string]bool{}
			for _, t := range tasks {
				now[t.Path] = true
				if seen[t.Path] || (first && w.opts.skip) {
					continue
				}
				w.report(ctx, t)
			}
			// A task that left the list (claimed, done, handed on) and
			// comes back later is reported again.
			seen, first = now, false
		}
		if w.opts.once {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(w.opts.interval):
		}
	}
}

// poll asks the server for the tasks the agent could start now.
func (w *watcher) poll(ctx context.Context) ([]watchTask, error) {
	tasks, status, err := w.fetch(ctx)
	if status == http.StatusUnauthorized && w.getenv("VELLUM_TOKEN") == "" && w.getenv("VELLUM_CLIENT_SECRET") != "" {
		// No token yet, or it expired (they last an hour): get one.
		if err := w.login(ctx); err != nil {
			return nil, err
		}
		tasks, status, err = w.fetch(ctx)
	}
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return tasks, nil
	case http.StatusUnauthorized:
		return nil, errors.New("the server wants a token: set VELLUM_CLIENT_SECRET (or VELLUM_TOKEN)")
	default:
		return nil, fmt.Errorf("%s/api/tasks answered %d", w.opts.url, status)
	}
}

func (w *watcher) fetch(ctx context.Context) ([]watchTask, int, error) {
	q := url.Values{"assignee": {w.opts.agent}, "available": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.opts.url+"/api/tasks?"+q.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	req.Header.Set(agent.Header, w.opts.agent) // names the caller when auth is off
	req.Header.Set("User-Agent", "vellum-watch/"+version)
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	var body struct {
		Tasks []watchTask `json:"tasks"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		return nil, 0, fmt.Errorf("%s/api/tasks: unexpected answer: %w", w.opts.url, err)
	}
	return body.Tasks, http.StatusOK, nil
}

// login trades the client secret for a token that acts as the agent.
func (w *watcher) login(ctx context.Context) error {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {envOr(w.getenv, "VELLUM_CLIENT_ID", "vellum")},
		"client_secret": {w.getenv("VELLUM_CLIENT_SECRET")},
		"agent":         {w.opts.agent},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.opts.url+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		return fmt.Errorf("the server refused VELLUM_CLIENT_SECRET (%d)", resp.StatusCode)
	}
	w.token = body.AccessToken
	return nil
}

// report prints one task and runs the -exec command for it.
func (w *watcher) report(ctx context.Context, t watchTask) {
	if w.opts.json {
		line, _ := json.Marshal(struct {
			watchTask
			Agent string `json:"agent"`
			At    string `json:"at"`
		}{t, w.opts.agent, time.Now().UTC().Format(time.RFC3339)})
		_, _ = fmt.Fprintln(w.stdout, string(line))
	} else {
		from := ""
		if t.From != "" {
			from = " (from " + t.From + ")"
		}
		_, _ = fmt.Fprintf(w.stdout, "%s  %s  %s%s\n", time.Now().Format("15:04:05"), t.Path, t.Title, from)
	}
	if w.opts.exec == "" {
		return
	}
	env := append(os.Environ(),
		"VELLUM_TASK_PATH="+t.Path,
		"VELLUM_TASK_TITLE="+t.Title,
		"VELLUM_TASK_FROM="+t.From,
		"VELLUM_AGENT="+w.opts.agent,
		"VELLUM_URL="+w.opts.url,
	)
	if err := w.run(ctx, w.opts.exec, env); err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintf(w.stderr, "vellum watch: command for %s failed: %v\n", t.Path, err)
	}
}

// runShell runs command through the platform shell, with the child's output
// on watch's own stdout and stderr.
func runShell(ctx context.Context, command string, env []string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
