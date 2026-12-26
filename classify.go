package main

import (
	"os"
	"regexp"
	"strings"
)

// Places are the stations around the agents on the page. An empty place means
// the agent is thinking or busy with itself.
const (
	placeCode = "code"
	placeTest = "test"
	placeGit  = "git"
	placeSrv  = "srv"
	placeWeb  = "web"
	placeYou  = "you"

	hostHere = "This computer"
	hostMany = "Several servers"
	hostSome = "A server"
)

// work is what one step is about.
type work struct {
	Place string   `json:"place,omitempty"`
	Act   string   `json:"act"`
	Host  string   `json:"host,omitempty"`
	Chain []string `json:"chain,omitempty"` // What a longer command does, in order.
	rank  int
}

var (
	heredoc    = regexp.MustCompile(`<<-?\s*["']?(\w+)["']?`)
	heredocTo  = regexp.MustCompile(`(?:^|[^>0-9])>>?\s*["']?([^\s"'<>|;&]+)["']?\s*<<-?\s*["']?(\w+)["']?|<<-?\s*["']?(\w+)["']?\s*>>?\s*["']?([^\s"'<>|;&]+)`)
	hostName   = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*$`)
	remotePath = regexp.MustCompile(`^(?:[\w.-]+@)?([A-Za-z0-9][\w.-]+):`)
	assigned   = regexp.MustCompile(`^([A-Za-z_]\w*)=(.*)$`)
	localURL   = regexp.MustCompile(`^(?:https?://)?(?:localhost|127\.|0\.0\.0\.0|\[::1\])`)
	webURL     = regexp.MustCompile(`^(?:https?://[\w-]+\.|[\w-]+(?:\.[\w-]+)*\.[a-z]{2,}/)`)
	testScript = regexp.MustCompile(`^(?:test|e2e|vitest|jest)(?:$|[:\-])`)
	deploys    = regexp.MustCompile(`\b(?:up\s+(?:\S+\s+)*-d|restart|rollout|deploy|redeploy|helm\s+upgrade|service\s+update|ansible-playbook)\b`)
	sshValue   = "BbcDEeFIiJLlmOopQRSWw" // ssh options that take a value.
)

// dropHeredocs removes embedded files, whose text is not about this command.
func dropHeredocs(command string) string {
	var out []string
	end := ""
	for _, l := range strings.Split(command, "\n") {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		out = append(out, l)
		if m := heredoc.FindStringSubmatch(l); m != nil {
			end = m[1]
		}
	}
	return strings.Join(out, "\n")
}

// writtenFile finds a file that a command writes from embedded text.
func writtenFile(command string) (name, body string) {
	lines := strings.Split(command, "\n")
	for i, l := range lines {
		m := heredocTo.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		name, end := m[1], m[2]
		if name == "" {
			name, end = m[4], m[3]
		}
		if strings.HasPrefix(name, "/dev/") {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == end {
				return name, strings.Join(lines[i+1:j], "\n")
			}
		}
		return name, strings.Join(lines[i+1:], "\n")
	}
	return "", ""
}

// segments splits a script into its single commands and their words. It knows
// quotes, so text such as echo "ssh x" does not count as a command.
func segments(script string) [][]string {
	var out [][]string
	var words []string
	var word []rune
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, string(word))
		}
		word, inWord = nil, false
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
		}
		words = nil
	}
	r := []rune(script)
	at := func(i int) rune {
		if i < 0 || i >= len(r) {
			return 0
		}
		return r[i]
	}
	var quote rune
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(r) {
				i++
				word = append(word, r[i])
			} else {
				word = append(word, c)
			}
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == '\\':
			if i++; i < len(r) && r[i] != '\n' {
				word, inWord = append(word, r[i]), true
			}
		case c == '#' && !inWord:
			for i+1 < len(r) && r[i+1] != '\n' {
				i++
			}
		case c == '&' && (at(i-1) == '>' || at(i+1) == '>'):
			word, inWord = append(word, c), true
		case strings.ContainsRune(";|&\n()`", c):
			endCommand()
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		default:
			word, inWord = append(word, c), true
		}
	}
	endCommand()
	return out
}

// skipOptions returns the words after leading options.
func skipOptions(words []string, takesValue func(string) bool) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		n := 1
		if takesValue(words[0]) {
			n = 2
		}
		words = words[min(n, len(words)):]
	}
	return words
}

func oneOf(options ...string) func(string) bool {
	return func(s string) bool {
		for _, o := range options {
			if s == o {
				return true
			}
		}
		return false
	}
}

func first(words []string) string {
	if len(words) == 0 {
		return ""
	}
	return words[0]
}

// classify says where a shell command does its work.
func classify(command string) work {
	command = dropHeredocs(command)
	vars := map[string]string{}
	best := work{Place: placeCode, Act: "run"}
	seen := map[string]bool{}
	var chain []string
	for _, words := range segments(command) {
		for i, w := range words {
			words[i] = os.Expand(w, func(name string) string { return vars[name] })
		}
		w := commandWork(words, vars)
		if w.rank > best.rank {
			best = w
		}
		for _, c := range w.Chain {
			if !seen[c] && len(chain) < 6 {
				seen[c] = true
				chain = append(chain, c)
			}
		}
	}
	best.Chain = chain
	if best.Place == placeSrv && deploys.MatchString(command) {
		best.Act = "deploy"
	}
	return best
}

func commandWork(words []string, vars map[string]string) work {
	for len(words) > 0 {
		w := words[0]
		if m := assigned.FindStringSubmatch(w); m != nil {
			vars[m[1]] = m[2]
			words = words[1:]
			continue
		}
		switch w {
		case "for":
			if len(words) > 1 {
				vars[words[1]] = hostMany
			}
			return work{}
		case "sudo", "env", "time", "nohup", "command", "exec", "do", "then", "else", "if", "elif", "while", "until", "!", "{", "nice", "xargs", "ionice", "stdbuf", "npx", "bunx":
			words = skipOptions(words[1:], oneOf("-n", "-u", "-I", "-c", "-P", "-L"))
			continue
		case "timeout":
			words = skipOptions(words[1:], oneOf("-s", "-k"))
			words = words[min(1, len(words)):]
			continue
		case "sshpass":
			words = skipOptions(words[1:], oneOf("-p", "-f"))
			continue
		}
		break
	}
	if len(words) == 0 {
		return work{}
	}
	args := words[1:]
	step := func(rank int, place, act, host, label string) work {
		w := work{Place: place, Act: act, Host: host, rank: rank}
		if label != "" {
			w.Chain = []string{label}
		}
		return w
	}
	name := words[0][strings.LastIndex(words[0], "/")+1:]
	switch name {
	case "ssh":
		return step(60, placeSrv, "ssh", sshHost(args), "Server")
	case "scp", "rsync", "sftp":
		for _, a := range args {
			if strings.HasPrefix(a, hostMany+":") {
				return step(60, placeSrv, "copy", hostMany, "Copy")
			}
			if m := remotePath.FindStringSubmatch(a); m != nil {
				return step(60, placeSrv, "copy", m[1], "Copy")
			}
		}
	case "ansible", "ansible-playbook":
		return step(60, placeSrv, "ssh", "Ansible", "Ansible")
	case "docker", "podman", "docker-compose", "systemctl", "journalctl":
		return step(40, placeSrv, "docker", hostHere, strings.ToUpper(name[:1])+name[1:])
	case "kubectl", "helm", "k9s":
		return step(41, placeSrv, "docker", "Kubernetes", "Kubernetes")
	case "cf", "wrangler", "cloudflared":
		return step(41, placeSrv, "cloud", "Cloudflare", "Cloudflare")
	case "psql", "mysql", "mariadb", "redis-cli", "mongosh":
		return step(41, placeSrv, "data", "Database", "Database")
	case "git":
		args = skipOptions(args, oneOf("-C", "-c", "--git-dir", "--work-tree"))
		switch first(args) {
		case "push":
			return step(52, placeGit, "push", "", "Push")
		case "commit":
			return step(35, placeGit, "commit", "", "Commit")
		case "fetch", "pull", "clone", "ls-remote":
			return step(34, placeGit, "fetch", "", "Fetch")
		case "merge", "rebase", "cherry-pick":
			return step(33, placeGit, "merge", "", "Merge")
		}
	case "gh":
		verb := ""
		if len(args) > 1 {
			verb = args[1]
		}
		switch first(args) + " " + verb {
		case "pr create":
			return step(51, placeGit, "pr", "", "Pull request")
		case "pr merge":
			return step(53, placeGit, "merge", "", "Merge")
		case "pr checks", "run watch", "run view", "run list":
			return step(50, placeGit, "checks", "", "Checks")
		}
		return step(49, placeGit, "github", "", "GitHub")
	case "go", "cargo", "deno", "mvn", "gradle", "make", "mix", "dotnet", "npm", "pnpm", "yarn", "bun", "playwright":
		args = skipOptions(args, oneOf("--prefix", "-C", "--filter", "-w"))
		if a := first(args); a == "run" || a == "exec" {
			args = args[1:]
		}
		if testScript.MatchString(first(args)) || first(args) == "t" && name == "npm" {
			return step(45, placeTest, "test", "", "Tests")
		}
	case "vitest", "jest", "pytest", "phpunit", "rspec", "mocha", "tox":
		return step(45, placeTest, "test", "", "Tests")
	case "node", "python", "python3":
		for i, a := range args {
			if a == "--test" || a == "-m" && i+1 < len(args) && (args[i+1] == "pytest" || args[i+1] == "unittest") {
				return step(45, placeTest, "test", "", "Tests")
			}
		}
	case "curl", "wget", "http", "xh":
		for _, a := range args {
			if strings.HasPrefix(a, "https://api.cloudflare.com") {
				return step(41, placeSrv, "cloud", "Cloudflare", "Cloudflare")
			}
			if localURL.MatchString(a) {
				return step(30, placeSrv, "http", hostHere, "")
			}
		}
		for _, a := range args {
			if webURL.MatchString(a) {
				return step(29, placeWeb, "http", "", "Web")
			}
		}
	}
	return work{}
}

func sshHost(args []string) string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		o := args[0]
		args = args[1:]
		if len(o) == 2 && strings.Contains(sshValue, o[1:]) && len(args) > 0 {
			args = args[1:]
		}
	}
	host := first(args)
	host = host[strings.LastIndex(host, "@")+1:]
	if host == hostMany || hostName.MatchString(host) {
		return host
	}
	return hostSome
}

// toolWork says where a call of another tool does its work.
func toolWork(tool string) work {
	switch tool {
	case "Read":
		return work{Place: placeCode, Act: "read"}
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return work{Place: placeCode, Act: "write"}
	case "Grep", "Glob":
		return work{Place: placeCode, Act: "search"}
	case "WebSearch", "WebFetch":
		return work{Place: placeWeb, Act: "web"}
	case "Agent", "Task":
		return work{Act: "spawn"}
	case "AskUserQuestion", "ExitPlanMode":
		return work{Place: placeYou, Act: "ask"}
	}
	if rest, ok := strings.CutPrefix(tool, "mcp__"); ok {
		server, _, _ := strings.Cut(rest, "__")
		switch {
		case strings.Contains(server, "github"):
			return work{Place: placeGit, Act: "github"}
		case !strings.Contains(server, "memory"):
			return work{Place: placeWeb, Act: "web"}
		}
	}
	return work{Act: "other"}
}
