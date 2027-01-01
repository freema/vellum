package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeVellum answers /api/tasks from a list the test changes, and /token
// when a secret is set.
type fakeVellum struct {
	mu      sync.Mutex
	tasks   []watchTask
	secret  string   // "" = auth off
	queries []string // raw queries of /api/tasks
	agents  []string // X-Vellum-Agent of /api/tasks
	logins  int
	tokens  int // counter to mint distinct tokens
	valid   string
}

func (f *fakeVellum) set(tasks ...watchTask) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = tasks
}

func (f *fakeVellum) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = r.ParseForm()
		if f.secret == "" || r.PostForm.Get("client_secret") != f.secret || r.PostForm.Get("agent") != "codex" ||
			r.PostForm.Get("grant_type") != "client_credentials" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.logins++
		f.tokens++
		f.valid = "tok-" + string(rune('0'+f.tokens))
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": f.valid})
	})
	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.secret != "" && (f.valid == "" || r.Header.Get("Authorization") != "Bearer "+f.valid) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.queries = append(f.queries, r.URL.RawQuery)
		f.agents = append(f.agents, r.Header.Get("X-Vellum-Agent"))
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": f.tasks})
	})
	return mux
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestWatchOnceReportsWaitingTasks(t *testing.T) {
	f := &fakeVellum{}
	f.set(watchTask{Path: "projects/x/a.md", Title: "Fix A", From: "claude"}, watchTask{Path: "b.md", Title: "Do B"})
	srv := httptest.NewServer(f.handler())
	defer srv.Close()

	var out, errOut bytes.Buffer
	code := runWatch(context.Background(), []string{"-agent", "codex", "-url", srv.URL + "/", "-once", "-json"}, envMap(nil), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output = %q", out.String())
	}
	var first struct{ Path, Title, From, Agent, At string }
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.Path != "projects/x/a.md" || first.Title != "Fix A" || first.From != "claude" || first.Agent != "codex" || first.At == "" {
		t.Errorf("first line = %+v", first)
	}
	if f.queries[0] != "assignee=codex&available=true" || f.agents[0] != "codex" {
		t.Errorf("asked %q as %q", f.queries[0], f.agents[0])
	}

	// Plain output names who handed the task over.
	out.Reset()
	runWatch(context.Background(), []string{"-agent", "codex", "-url", srv.URL, "-once"}, envMap(nil), &out, &errOut)
	if !strings.Contains(out.String(), "projects/x/a.md  Fix A (from claude)\n") || !strings.Contains(out.String(), "b.md  Do B\n") {
		t.Errorf("plain output = %q", out.String())
	}
}

func TestWatchUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no agent":       {"-once"},
		"bad agent":      {"-agent", "Co dex"},
		"bad url":        {"-agent", "codex", "-url", "ftp://x"},
		"short interval": {"-agent", "codex", "-interval", "10ms"},
		"extra argument": {"-agent", "codex", "now"},
		"unknown flag":   {"-agent", "codex", "-nope"},
	} {
		var out, errOut bytes.Buffer
		if code := runWatch(context.Background(), args, envMap(nil), &out, &errOut); code != 2 {
			t.Errorf("%s: exit %d, want 2 (%s)", name, code, errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := runWatch(context.Background(), []string{"-h"}, envMap(nil), &out, &errOut); code != 0 || !strings.Contains(errOut.String(), "VELLUM_TASK_PATH") {
		t.Errorf("-h: exit %d, usage %q", code, errOut.String())
	}
}

func TestWatchLogsInWithTheSecretAndAgain(t *testing.T) {
	f := &fakeVellum{secret: "s3cret"}
	f.set(watchTask{Path: "a.md", Title: "A"})
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	env := envMap(map[string]string{"VELLUM_CLIENT_SECRET": "s3cret", "VELLUM_URL": srv.URL, "VELLUM_AGENT": "codex"})

	var out, errOut bytes.Buffer
	if code := runWatch(context.Background(), []string{"-once"}, env, &out, &errOut); code != 0 || !strings.Contains(out.String(), "a.md") {
		t.Fatalf("exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
	if f.logins != 1 {
		t.Errorf("logins = %d, want 1", f.logins)
	}

	// A token that stopped working (expired, server restarted) is replaced.
	w := &watcher{
		opts:   watchOptions{url: srv.URL, agent: "codex", interval: time.Second},
		getenv: env, client: srv.Client(), stdout: &out, stderr: &errOut, token: "stale",
	}
	if tasks, err := w.poll(context.Background()); err != nil || len(tasks) != 1 {
		t.Fatalf("poll with a stale token: %v, %v", tasks, err)
	}
	if f.logins != 2 {
		t.Errorf("logins = %d, want 2", f.logins)
	}

	// The wrong secret is an error that says so, and no secret at all too.
	errOut.Reset()
	bad := envMap(map[string]string{"VELLUM_CLIENT_SECRET": "nope"})
	if code := runWatch(context.Background(), []string{"-agent", "codex", "-url", srv.URL, "-once"}, bad, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "refused VELLUM_CLIENT_SECRET") {
		t.Errorf("wrong secret: exit %d, %q", code, errOut.String())
	}
	errOut.Reset()
	if code := runWatch(context.Background(), []string{"-agent", "codex", "-url", srv.URL, "-once"}, envMap(nil), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "wants a token") {
		t.Errorf("no secret: exit %d, %q", code, errOut.String())
	}
	if strings.Contains(errOut.String()+out.String(), "s3cret") {
		t.Error("the secret was printed")
	}
}

// Each task is reported when it enters the list, not on every poll, and
// again when it comes back after leaving.
func TestWatchReportsEachTaskOnceAndAgainWhenItReturns(t *testing.T) {
	f := &fakeVellum{}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()

	var mu sync.Mutex
	var ran []string
	var out, errOut bytes.Buffer
	w := &watcher{
		opts:   watchOptions{url: srv.URL, agent: "codex", interval: time.Second, exec: "run-agent"},
		getenv: envMap(nil), client: srv.Client(), stdout: &out, stderr: &errOut,
		run: func(_ context.Context, command string, env []string) error {
			mu.Lock()
			defer mu.Unlock()
			var path, from string
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "VELLUM_TASK_PATH="); ok {
					path = v
				}
				if v, ok := strings.CutPrefix(kv, "VELLUM_TASK_FROM="); ok {
					from = v
				}
			}
			ran = append(ran, command+":"+path+":"+from)
			return nil
		},
	}
	// Drive the loop by hand: one pass per state of the server.
	seen := map[string]bool{}
	pass := func(tasks ...watchTask) {
		t.Helper()
		f.set(tasks...)
		got, err := w.poll(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		now := map[string]bool{}
		for _, tk := range got {
			now[tk.Path] = true
			if !seen[tk.Path] {
				w.report(context.Background(), tk)
			}
		}
		seen = now
	}
	a := watchTask{Path: "a.md", Title: "A", From: "claude"}
	b := watchTask{Path: "b.md", Title: "B"}
	pass(a)    // a appears
	pass(a)    // still waiting: nothing
	pass(a, b) // b appears
	pass(b)    // a was claimed
	pass(a, b) // a's claim expired: it is back
	want := "run-agent:a.md:claude run-agent:b.md: run-agent:a.md:claude"
	if got := strings.Join(ran, " "); got != want {
		t.Errorf("ran %q, want %q", got, want)
	}
}

func TestWatchLoopStopsAndSkipsExisting(t *testing.T) {
	f := &fakeVellum{}
	f.set(watchTask{Path: "old.md", Title: "Old"})
	srv := httptest.NewServer(f.handler())
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	var errOut bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runWatch(ctx, []string{"-agent", "codex", "-url", srv.URL, "-interval", "1s", "-skip-existing"}, envMap(nil), &out, &errOut)
	}()
	time.Sleep(300 * time.Millisecond) // the first poll has run
	f.set(watchTask{Path: "old.md", Title: "Old"}, watchTask{Path: "new.md", Title: "New"})
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), "new.md") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d after cancel", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not stop on cancel")
	}
	if got := out.String(); !strings.Contains(got, "new.md") || strings.Contains(got, "old.md") {
		t.Errorf("output = %q, want new.md only", got)
	}
}

// syncBuffer is a bytes.Buffer safe to read while watch writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
