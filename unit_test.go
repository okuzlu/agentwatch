package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Built from pieces, so secret scanners don't mistake the tests for a leak.
var (
	fakeAWS    = "AKIA" + "ABCDEFGHIJKLMNOP"
	fakeGitHub = "ghp_" + strings.Repeat("aB3", 12)
	fakeKey    = "-----BEGIN RSA PRIVATE " + "KEY-----\n" + strings.Repeat("Qm9n", 16) + "\n-----END RSA PRIVATE " + "KEY-----"
)

func TestMask(t *testing.T) {
	for _, c := range []struct{ in, secret string }{
		{"id " + fakeAWS, fakeAWS},
		{"x=" + fakeGitHub, fakeGitHub},
		{fakeKey, "Qm9n"},
		{fakeKey[:60], "Qm9n"},
		{"+" + strings.ReplaceAll(fakeKey, "\n", "\n+"), "Qm9n"},
		{" context\n+" + strings.Repeat("Qm9n", 16), "Qm9n"},
		{"Authorization: Bearer abcdef1234567890", "abcdef1234567890"},
		{"postgres://bob:hunter22@db/x", "hunter22"},
		{"DB_PASSWORD=hunter22", "hunter22"},
		{"+DB_PASSWORD=hunter22", "hunter22"},
		{`{"password": "hunter22"}`, "hunter22"},
		{`{\"password\": \"hunter22\"}`, "hunter22"},
		{`apiKey := "hunter22"`, "hunter22"},
		{"  password: hunter22", "hunter22"},
		{"mysql --password hunter22 db", "hunter22"},
		{"     5\tpassword: hunter22", "hunter22"},
		{"     5→  password: hunter22", "hunter22"},
		{"app.yml:5:password: hunter22", "hunter22"},
		{"app.yml:  password: hunter22", "hunter22"},
		{"password = hunter22", "hunter22"},
		{"aws_secret_access_key = hunter22/abc", "hunter22"},
		{"[Interface]\nPrivateKey = " + strings.Repeat("Qm9n", 10) + "Qm8=\nDNS = 1.1.1.1", "Qm9n"},
		{"PresharedKey = " + strings.Repeat("Qm9n", 10) + "Qm8=", "Qm9n"},
		{"mysql --password=hunter22 db", "hunter22"},
	} {
		if got := Mask(c.in); strings.Contains(got, c.secret) {
			t.Errorf("Mask(%q) = %q", c.in, got)
		}
	}
	for _, s := range []string{
		"token := readToken(r)", "if token == other {", "export TOKEN=$OTHER",
		"git commit -m 'add token store'", "check bad-token responses", "func Mask(s string) string {",
	} {
		if got := Mask(s); got != s {
			t.Errorf("Mask(%q) changed it to %q", s, got)
		}
	}
}

func TestMaskCutLeavesNoPieces(t *testing.T) {
	for pad := 0; pad < 60; pad++ {
		got, cut := MaskCut(strings.Repeat("x ", 30)+strings.Repeat(" ", pad)+fakeGitHub+strings.Repeat(" y", 5000), 100)
		if !cut || strings.Contains(got, "aB3aB3") {
			t.Fatalf("pad %d: %v %q", pad, cut, got)
		}
	}
}

func TestSecretFile(t *testing.T) {
	for _, n := range []string{".env", "a/.env.local", "prod.env", "x/server.key", "id_rsa", ".npmrc", "secrets.yaml", "a.tfvars", ".cf_api_token", "x/api_token", "wg0.conf"} {
		if !SecretFile(n) {
			t.Errorf("%s should be hidden", n)
		}
	}
	for _, n := range []string{".env.example", "main.go", ".key", "process.env", "environment.ts", "secret.go", "token.go", "tokens.css", "nginx.conf"} {
		if SecretFile(n) {
			t.Errorf("%s should be shown", n)
		}
	}
	if !MentionsSecretFile("cat ~/app/.env | head") || MentionsSecretFile("jq .key a.json") ||
		!MentionsSecretFile("cat ~/.cf_api_token") || MentionsSecretFile("grep -r token main.go") {
		t.Error("MentionsSecretFile is wrong")
	}
}

func jsonl(rows ...map[string]any) string {
	var b strings.Builder
	for _, r := range rows {
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "timestamp": "2026-01-02T03:04:05.000Z", "message": map[string]any{
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}}
}

func toolResult(id string, content any) map[string]any {
	return map[string]any{"type": "user", "message": map[string]any{
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": content}}}}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestTranscript(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	l := NewTranscript(p, "/home/x")
	input := map[string]any{"command": "cd /home/x/app && make test", "description": "Run the tests"}
	call := map[string]any{"type": "call-started", "toolUseId": "t1", "name": "Bash", "input": input, "timestamp": "2026-01-02T03:04:05.000Z"}
	whole := jsonl(
		map[string]any{"type": "strange-new-row", "message": "not an object"},
		map[string]any{"type": "user", "timestamp": "2026-01-02T03:04:04.000Z", "message": map[string]any{"content": "Fix it <system-reminder>noise</system-reminder>"}},
		call, toolUse("t1", "Bash", input))
	// The last line arrives in two writes.
	appendFile(t, p, whole[:len(whole)-20])
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p, whole[len(whole)-20:])
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if len(l.items) != 2 {
		t.Fatalf("want a prompt and one step, got %d", len(l.items))
	}
	if l.items[0].Title != "Fix it" || l.items[1].Title != "Run the tests" || l.items[1].State != "running" {
		t.Fatalf("%+v %+v", l.items[0], l.items[1])
	}
	if l.recentDirs()[0] != "/home/x/app" {
		t.Fatal(l.recentDirs())
	}
	appendFile(t, p, jsonl(
		toolResult("t1", "ok DB_PASSWORD=hunter22"),
		toolUse("t2", "Read", map[string]any{"file_path": "/home/x/app/.env"}),
		toolResult("t2", []any{map[string]any{"type": "text", "text": "ODD_NAME=plainvalue"}}),
		toolUse("t3", "AskUserQuestion", map[string]any{})))
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if it := l.items[1]; it.State != "done" || strings.Contains(it.Output, "hunter22") {
		t.Fatalf("%+v", it)
	}
	if it := l.items[2]; it.Output != hiddenNote || it.Input != hiddenNote {
		t.Fatalf("%+v", it)
	}
	if len(l.questions) != 1 {
		t.Fatal("the open question was missed")
	}
	appendFile(t, p, jsonl(map[string]any{"type": "user", "message": map[string]any{"content": "never mind"}}))
	_ = l.Poll()
	if len(l.questions) != 0 || l.items[3].State != "stopped" {
		t.Fatal("a new prompt should end open steps")
	}
}

func TestLongTranscriptReadsTheEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendFile(t, p, jsonl(map[string]any{"type": "x", "timestamp": "2026-01-01T00:00:00.000Z"}))
	big := strings.Repeat("z", 3<<20)
	prompt := func(s string) map[string]any {
		return map[string]any{"type": "user", "message": map[string]any{"content": s}}
	}
	appendFile(t, p, jsonl(prompt("early"), prompt(big), prompt("the end")))
	l := NewTranscript(p, "/home/x")
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if len(l.items) != 3 || l.items[0].Title != "early" || l.first.Year() != 2026 {
		t.Fatalf("a short feed should reach further back: %d items, first %v", len(l.items), l.first)
	}
	for range wantItems {
		appendFile(t, p, jsonl(prompt("late")))
	}
	l = NewTranscript(p, "/home/x")
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if len(l.items) != wantItems+1 || l.items[0].Title != "the end" {
		t.Fatalf("a full feed should read only the end: %d items", len(l.items))
	}
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repo) gitAt(at time.Time, args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	stamp := fmt.Sprintf("%d +0000", at.Unix())
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (r repo) git(args ...string) { r.t.Helper(); r.gitAt(time.Now(), args...) }

func (r repo) write(name, text string) {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r repo) diff(since time.Time, uncommitted bool) map[string]FileDiff {
	r.t.Helper()
	v := NewDiffer(r.dir, since, uncommitted).Run(context.Background())
	if v.Error != "" {
		r.t.Fatal(v.Error)
	}
	out := map[string]FileDiff{}
	for _, f := range v.Files {
		out[f.real] = f
	}
	return out
}

func TestDiffSinceSessionStart(t *testing.T) {
	r := newRepo(t)
	start := time.Now().Add(-time.Hour)
	r.write("old.txt", "before\n")
	r.write("gone.txt", "x\n")
	r.write("move me.txt", "one\ntwo\nthree\nfour\n")
	r.git("add", ".")
	r.gitAt(start.Add(-time.Hour), "commit", "-qm", "before the session")
	r.write("old.txt", "after\n")
	r.git("add", ".")
	r.gitAt(start.Add(time.Minute), "commit", "-qm", "during the session")
	r.git("mv", "move me.txt", "moved ü.txt")
	r.git("rm", "-q", "gone.txt")
	r.write("dir/new file.txt", "hello\nDB_PASSWORD=hunter22\n")
	r.write(".env", "ODD_NAME=plainvalue\n")

	got := r.diff(start, false)
	if f := got["old.txt"]; f.Added != 1 || f.Deleted != 1 || !strings.Contains(f.Text, "+after") {
		t.Errorf("committed change is missing: %+v", f)
	}
	if got["gone.txt"].Status != "deleted" || got["moved ü.txt"].Status != "renamed" {
		t.Errorf("%+v", got)
	}
	if f := got["dir/new file.txt"]; f.Status != "new" || f.Added != 2 || strings.Contains(f.Text, "hunter22") {
		t.Errorf("%+v", f)
	}
	if f := got[".env"]; f.Text != "" || f.Note == "" {
		t.Errorf("%+v", f)
	}
	if _, ok := r.diff(start, true)["old.txt"]; ok {
		t.Error("a committed file shows as not committed")
	}
}

func TestDiffWithoutCommits(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "a\n")
	r.git("add", ".")
	if got := r.diff(time.Now(), false); got["a.txt"].Added != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestDiffWhenRepoIsBornInTheSession(t *testing.T) {
	r := newRepo(t)
	start := time.Now().Add(-time.Hour)
	r.write("a.txt", "a\n")
	r.git("add", ".")
	r.gitAt(start.Add(time.Minute), "commit", "-qm", "first")
	if got := r.diff(start, false); got["a.txt"].Status != "new" {
		t.Fatalf("%+v", got)
	}
}

func TestDiffAfterBranchSwitch(t *testing.T) {
	r := newRepo(t)
	start := time.Now().Add(-time.Hour)
	r.write("a.txt", "a\n")
	r.git("add", ".")
	r.gitAt(start.Add(-3*time.Hour), "commit", "-qm", "base")
	r.gitAt(start.Add(-2*time.Hour), "checkout", "-qb", "other")
	r.write("other.txt", "x\n")
	r.git("add", ".")
	r.gitAt(start.Add(-2*time.Hour), "commit", "-qm", "other work")
	r.gitAt(start.Add(time.Minute), "checkout", "-q", "main")
	r.write("mine.txt", "x\n")
	got := r.diff(start, false)
	if len(got) != 1 || got["mine.txt"].Status != "new" {
		t.Fatalf("the other branch leaked in: %+v", got)
	}
}

func TestDiffRunsNoConfiguredPrograms(t *testing.T) {
	r := newRepo(t)
	flag := filepath.Join(t.TempDir(), "ran")
	r.write("a.txt", "a\n")
	r.write(".gitattributes", "*.txt filter=evil diff=evil\n")
	r.git("add", ".")
	r.git("commit", "-qm", "x")
	evil := "touch " + flag + "; cat"
	for _, k := range []string{"filter.evil.clean", "filter.evil.process", "diff.evil.textconv", "diff.evil.command", "diff.external", "core.fsmonitor"} {
		r.git("config", k, evil)
	}
	r.git("config", "filter.evil.required", "true")
	// A signed commit, since git only checks signatures it finds.
	script := "tree=$(git rev-parse HEAD^{tree}); parent=$(git rev-parse HEAD); " +
		"printf 'tree %s\\nparent %s\\nauthor t <t@example.com> 1 +0000\\ncommitter t <t@example.com> 1 +0000\\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\\n \\n x\\n -----END PGP SIGNATURE-----\\n\\nsigned\\n' $tree $parent | " +
		"git hash-object -t commit -w --stdin | xargs git update-ref -m signed HEAD"
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	gpg := filepath.Join(t.TempDir(), "gpg")
	if err := os.WriteFile(gpg, []byte("#!/bin/sh\ntouch "+flag+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("config", "gpg.program", gpg)
	r.git("config", "log.showSignature", "true")
	r.git("log", "-g", "HEAD")
	if err := os.Remove(flag); err != nil {
		t.Fatal("the trap does not work, so this test would prove nothing")
	}
	r.write("a.txt", "b\n")
	if got := r.diff(time.Now(), false); got["a.txt"].Added != 1 {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(flag); err == nil {
		t.Fatal("a program from the repository's config was run")
	}
}

func TestClassify(t *testing.T) {
	for command, want := range map[string]work{
		"cd app && ls -la":                                               {Place: placeCode, Act: "run"},
		"echo \"ssh prod; git push\"":                                    {Place: placeCode, Act: "run"},
		"cat > x.sh <<'E'\nssh prod\nE":                                  {Place: placeCode, Act: "run"},
		"H=web-1; ssh -i ~/.ssh/k -p 22 root@$H 'uptime'":                {Place: placeSrv, Act: "ssh", Host: "web-1"},
		"ssh web-1 'docker compose up -d web'":                           {Place: placeSrv, Act: "deploy", Host: "web-1"},
		"for h in a b; do timeout 9 ssh $h uptime; done":                 {Place: placeSrv, Act: "ssh", Host: hostMany},
		"ssh $UNKNOWN uptime":                                            {Place: placeSrv, Act: "ssh", Host: hostSome},
		"scp a.txt me@web-2:/tmp/ 2>&1 | tail -1":                        {Place: placeSrv, Act: "copy", Host: "web-2"},
		"sudo docker ps":                                                 {Place: placeSrv, Act: "docker", Host: hostHere},
		"curl -s localhost:3000/health":                                  {Place: placeSrv, Act: "http", Host: hostHere},
		"curl -s https://example.com":                                    {Place: placeWeb, Act: "http"},
		"curl -s \"$U\" -o x.txt":                                        {Place: placeCode, Act: "run"},
		"npm run test:unit":                                              {Place: placeTest, Act: "test"},
		"go test ./... && git commit -m x && git push":                   {Place: placeGit, Act: "push"},
		"git -C /x push -u origin b; gh pr create; gh pr checks --watch": {Place: placeGit, Act: "push"},
	} {
		got := classify(command)
		if got.Place != want.Place || got.Act != want.Act || got.Host != want.Host {
			t.Errorf("%q: got %+v", command, got)
		}
	}
	if c := strings.Join(classify("npm test && git commit -m x && git push && gh pr checks").Chain, " "); c != "Tests Commit Push Checks" {
		t.Error(c)
	}
	if name, body := writtenFile("cat > web/x.js <<'E'\none\ntwo\nE\nls"); name != "web/x.js" || body != "one\ntwo" {
		t.Errorf("%q %q", name, body)
	}
}

func TestTestCounts(t *testing.T) {
	for out, want := range map[string][2]int{
		"Tests:       1 failed, 41 passed, 42 total":                      {41, 1},
		"===== 7 passed in 0.12s =====":                                   {7, 0},
		"# pass 3\n# fail 0":                                              {3, 0},
		"--- PASS: TestA (0.00s)\n--- FAIL: TestB (0.00s)\nFAIL\tx\t0.1s": {1, 1},
		"ok  \tx\t0.1s":                                                   {0, 0},
	} {
		if p, f := testCounts(out); p != want[0] || f != want[1] {
			t.Errorf("%q: %d passed, %d failed", out, p, f)
		}
	}
}

func TestCardsShowNoSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendFile(t, p, jsonl(
		toolUse("a", "Edit", map[string]any{"file_path": "/x/a.go", "old_string": "same\nold\nend", "new_string": "same\nDB_PASSWORD=hunter22\nend"}),
		toolUse("b", "Write", map[string]any{"file_path": "/x/.env", "content": "ODD_NAME=plainvalue"}),
		toolUse("c", "Bash", map[string]any{"command": "ssh web-1 env"}),
		toolResult("c", "DB_PASSWORD=hunter22\nHOME=/root"),
		toolUse("d", "Bash", map[string]any{"command": "cat > .env <<'E'\nODD_NAME=plainvalue\nE"}),
		toolResult("d", "ODD_NAME=plainvalue")))
	l := NewTranscript(p, "/home/x")
	if err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if d := l.items[0].detail; d.File != "a.go" || len(d.Del) != 1 || d.Del[0] != "old" || len(d.Add) != 1 {
		t.Errorf("%+v", d)
	}
	if it := l.items[2]; it.work.Host != "web-1" || len(it.detail.Out) != 2 {
		t.Errorf("%+v", it)
	}
	for _, it := range l.items {
		if s := fmt.Sprintf("%+v", it.detail); strings.Contains(s, "hunter22") || strings.Contains(s, "plainvalue") {
			t.Error(s)
		}
	}
}

func TestRepoLog(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.git("add", ".")
	r.gitAt(time.Now().Add(-48*time.Hour), "commit", "-qm", "long ago")
	bare := t.TempDir()
	r.git("init", "-q", "--bare", bare)
	r.git("remote", "add", "origin", bare)
	r.git("checkout", "-qb", "fix/one")
	r.git("commit", "-q", "--allow-empty", "-m", "Fix it: now")
	r.git("push", "-q", "-u", "origin", "fix/one")
	r.git("checkout", "-q", "main")
	r.git("commit", "-q", "--allow-empty", "-m", "On main")
	r.git("checkout", "-q", "fix/one")
	check := func(root string) {
		t.Helper()
		l := ReadRepoLog(root, time.Now().Add(-time.Hour))
		if len(l.Pushes) != 1 || l.Pushes[0].Branch != "fix/one" {
			t.Errorf("%+v", l)
		}
		if root == r.dir && (l.Branch != "fix/one" || len(l.Commits) != 2 || l.Commits[0].Title != "Fix it: now" ||
			l.Commits[0].Branch != "fix/one" || l.Commits[1].Branch != "main" || l.Commits[0].Hash != l.Pushes[0].Hash) {
			t.Errorf("%+v", l)
		}
	}
	check(r.dir)
	tree := filepath.Join(t.TempDir(), "w")
	r.git("worktree", "add", "-q", "-b", "two", tree)
	check(tree)
	if b := ReadRepoLog(tree, time.Now()).Branch; b != "two" {
		t.Error(b)
	}
}

func TestRemoteSlug(t *testing.T) {
	for url, want := range map[string]string{
		"git@github.com:me/app.git\n":            "me/app",
		"git@github-work:me/my.app.git":          "me/my.app",
		"https://user:pass@github.com/me/app":    "me/app",
		"ssh://git@github.com/me/app.git":        "me/app",
		"https://evil.example/github.com/me/app": "",
		"git@gitlab.com:me/app.git":              "",
	} {
		if got := remoteSlug(url); got != want {
			t.Errorf("%s: %q", url, got)
		}
	}
}

func TestHub(t *testing.T) {
	const answer = `{"data":{"repository":{"defaultBranchRef":{"name":"main","target":{"oid":"1e640861ebd4","statusCheckRollup":null}},
"pullRequests":{"nodes":[{"number":7,"title":"Fix it","state":"OPEN","headRefName":"fix","createdAt":"2026-12-25T17:37:14Z","mergedAt":null,
"commits":{"nodes":[{"commit":{"oid":"85f2079d66c8","statusCheckRollup":{"contexts":{"nodes":[
{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-12-25T17:43:31Z","completedAt":"2026-12-25T17:45:27Z"},
{"__typename":"CheckRun","name":"build","status":"IN_PROGRESS","conclusion":null,"startedAt":"2026-12-25T17:43:31Z","completedAt":null},
{"__typename":"StatusContext","context":"deploy","state":"FAILURE","createdAt":"2026-12-25T17:43:31Z"}]}}}}]}}]}}}}`
	asked := make(chan string, 9)
	h := &Hub{ctx: context.Background(), repos: map[string]*hubEntry{}, ask: func(_ context.Context, owner, name string) ([]byte, error) {
		asked <- owner + " " + name
		return []byte(answer), nil
	}}
	var v *GitHubView
	for begin := time.Now(); v == nil && time.Since(begin) < 5*time.Second; time.Sleep(5 * time.Millisecond) {
		v = h.Get("me/app", time.Now())
	}
	if v == nil || len(asked) != 1 || <-asked != "me app" {
		t.Fatalf("%+v, asked %d more times", v, len(asked))
	}
	p := v.Pulls[0]
	if p.State != "open" || p.Merged != 0 || p.Hash != "85f2079" || len(p.Checks) != 3 || len(v.MainChecks) != 0 {
		t.Fatalf("%+v", v)
	}
	if p.Checks[0].State != "passed" || p.Checks[1].State != "running" || p.Checks[2].State != "failed" {
		t.Errorf("%+v", p.Checks)
	}
	if (*Hub)(nil).Get("me/app", time.Now()) != nil {
		t.Error("a missing gh should mean no answer")
	}
}
