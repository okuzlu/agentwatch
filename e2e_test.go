package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRealBinary runs the program against a made-up home folder.
func TestRealBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agentwatch")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	home := t.TempDir()
	r := newRepo(t)
	r.write("main.txt", "one\n")
	r.git("add", ".")
	r.gitAt(time.Now().Add(-2*time.Hour), "commit", "-qm", "before")

	const id = "11111111-2222-3333-4444-555555555555"
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := cutLast(string(stat), ")")
	state, _ := json.Marshal(map[string]any{
		"pid": os.Getpid(), "procStart": strings.Fields(rest)[19], "sessionId": id, "cwd": r.dir,
		"name": "Test session", "status": "busy", "startedAt": time.Now().Add(-time.Hour).UnixMilli(),
	})
	appendFile(t, filepath.Join(home, ".claude/sessions/1.json"), string(state))
	appendFile(t, filepath.Join(home, ".claude/sessions/1.abc.key"), "KEYFILE-CONTENT")
	log := filepath.Join(home, ".claude/projects/-x", id+".jsonl")
	appendFile(t, log, jsonl(
		map[string]any{"type": "user", "cwd": r.dir, "timestamp": time.Now().Format(time.RFC3339), "message": map[string]any{"content": "use " + fakeGitHub}},
		toolUse("t1", "Bash", map[string]any{"command": "echo hi", "description": "Say hi with " + fakeAWS}),
		toolResult("t1", "DB_PASSWORD=hunter22")))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-port", "0")
	cmd.Env = append(os.Environ(), "HOME="+home)
	pipe, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(pipe).ReadString('\n')
	m := regexp.MustCompile(`(http://localhost:\d+)(/login\?token=\S+)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no link in %q", line)
	}
	base := m[1]
	get := func(path string, cookie *http.Cookie, change func(*http.Request)) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", base+path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if change != nil {
			change(req)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	status := func(res *http.Response) int { res.Body.Close(); return res.StatusCode }

	res := get(m[2], nil, nil)
	if status(res) != 200 || len(res.Cookies()) != 1 {
		t.Fatalf("login failed: %v", res.Status)
	}
	cookie := res.Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Error("the cookie is not protected")
	}
	for _, p := range []string{"/", "/app.js", "/orbit.js", "/inter.woff2", "/jakarta.woff2", "/app.css"} {
		if c := status(get(p, cookie, nil)); c != 200 {
			t.Errorf("%s: %d", p, c)
		}
	}
	for _, p := range []string{"/", "/app.js", "/api/events", "/api/world", "/api/item?session=" + id + "&id=2"} {
		if c := status(get(p, nil, nil)); c != 401 {
			t.Errorf("%s without a login: %d", p, c)
		}
		bad := *cookie
		bad.Value = "wrong"
		if c := status(get(p, &bad, nil)); c != 401 {
			t.Errorf("%s with a wrong cookie: %d", p, c)
		}
		for name, change := range map[string]func(*http.Request){
			"host":   func(q *http.Request) { q.Host = "evil.example" },
			"origin": func(q *http.Request) { q.Header.Set("Origin", "https://evil.example") },
			"site":   func(q *http.Request) { q.Header.Set("Sec-Fetch-Site", "cross-site") },
			"port":   func(q *http.Request) { q.Header.Set("Sec-Fetch-Site", "same-site") },
		} {
			if c := status(get(p, cookie, change)); c != 403 {
				t.Errorf("%s with a foreign %s: %d", p, name, c)
			}
		}
	}
	if c := status(get("/login?token=wrong", nil, nil)); c != 401 {
		t.Errorf("wrong token: %d", c)
	}

	var mu sync.Mutex
	var seen strings.Builder
	for _, p := range []string{"/api/world", "/api/events?session=" + id} {
		stream := get(p, cookie, nil)
		defer stream.Body.Close()
		go func() {
			lines := bufio.NewReader(stream.Body)
			for {
				line, err := lines.ReadString('\n') // Whole lines, as two streams mix here.
				mu.Lock()
				seen.WriteString(line)
				mu.Unlock()
				if err != nil {
					return
				}
			}
		}()
	}
	text := func() string { mu.Lock(); defer mu.Unlock(); return seen.String() }
	wait := func(what string, limit time.Duration) {
		t.Helper()
		begin := time.Now()
		for !strings.Contains(text(), what) {
			if time.Since(begin) > limit {
				t.Fatalf("%q not seen within %v in:\n%s", what, limit, text())
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("%q after %v", what, time.Since(begin).Round(10*time.Millisecond))
	}
	wait("Test session", 5*time.Second)
	wait("Say hi with", 5*time.Second)
	wait("event: diff", 5*time.Second)

	shell := func(script string) {
		t.Helper()
		c := exec.Command("bash", "-c", script)
		c.Dir = r.dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	shell("echo changed-by-shell >> main.txt")
	wait("changed-by-shell", 2*time.Second)
	shell("printf 'brand-new-file\\nAPI_TOKEN=hunter22\\n" + fakeAWS + "\\n' > new.txt; echo ODD_NAME=plainvalue > .env")
	wait("brand-new-file", 2*time.Second)
	appendFile(t, log, jsonl(toolUse("t2", "Bash", map[string]any{"command": "sleep 9", "description": "A brand new step"})))
	wait("A brand new step", 2*time.Second)

	appendFile(t, log, jsonl(toolUse("t3", "Bash", map[string]any{"command": "ssh web-1 uptime", "description": "Look at the server"})))
	wait(`"place":"srv","act":"ssh","host":"web-1"`, 2*time.Second)
	r.git("commit", "-qam", "A commit to see")
	wait(`"title":"A commit to see"`, 3*time.Second)

	raw := get(fmt.Sprintf("/api/item?session=%s&id=2", id), cookie, nil)
	b, _ := io.ReadAll(raw.Body)
	raw.Body.Close()
	if raw.StatusCode != 200 || !strings.Contains(string(b), "echo hi") {
		t.Fatalf("raw output: %d %s", raw.StatusCode, b)
	}
	time.Sleep(1500 * time.Millisecond)
	all := text() + string(b)
	for _, secret := range []string{fakeGitHub, fakeAWS, "hunter22", "plainvalue", "KEYFILE-CONTENT", r.dir + "/.git"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q reached the browser", secret)
		}
	}
}
