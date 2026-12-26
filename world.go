package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	firstSteps = 120 // Per agent, when a page opens.
	maxRepos   = 8
	showLines  = 9
	showWidth  = 110
)

// Actor is one agent on the page.
type Actor struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Parent string `json:"parent,omitempty"`
	Repo   string `json:"repo,omitempty"`
	Seen   int64  `json:"seen"`
}

// Detail is what a card shows of a step. All of it is masked and short.
type Detail struct {
	File   string   `json:"file,omitempty"`
	Del    []string `json:"del,omitempty"`
	Add    []string `json:"add,omitempty"`
	Cmd    []string `json:"cmd,omitempty"`
	Out    []string `json:"out,omitempty"`
	Query  string   `json:"query,omitempty"`
	Passed int      `json:"passed,omitempty"`
	Failed int      `json:"failed,omitempty"`
}

type Step struct {
	Actor string `json:"actor"`
	ID    int    `json:"id"`
	Time  string `json:"time"`
	End   string `json:"end,omitempty"`
	Title string `json:"title"`
	State string `json:"state,omitempty"`
	work
	Detail
}

type RepoState struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	RepoLog
	GitHub *GitHubView `json:"github,omitempty"`
}

type WorldView struct {
	Actors []Actor     `json:"actors"`
	Steps  []Step      `json:"steps"`
	Repos  []RepoState `json:"repos,omitempty"`
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func clip(s string, width int) string {
	r := []rune(s)
	if len(r) > width {
		return strings.TrimRight(string(r[:width-1]), " ") + "…"
	}
	return s
}

// lines picks the first or, for output, the last lines of masked text.
func lines(text string, last bool) []string {
	var out []string
	for _, l := range strings.Split(ansi.ReplaceAllString(text, ""), "\n") {
		if i := strings.LastIndexByte(strings.TrimRight(l, "\r"), '\r'); i >= 0 {
			l = l[i+1:] // Progress bars overwrite their line.
		}
		l = strings.TrimRight(strings.ReplaceAll(l, "\t", "  "), " \r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		out = append(out, clip(l, showWidth))
		if !last && len(out) == showLines {
			break
		}
	}
	return out[max(0, len(out)-showLines):]
}

func maskedLines(text string) []string {
	text, _ = MaskCut(text, 4000)
	return lines(text, false)
}

// changed drops the lines both texts start and end with.
func changed(old, text string) (string, string) {
	a, b := strings.Split(old, "\n"), strings.Split(text, "\n")
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return strings.Join(a, "\n"), strings.Join(b, "\n")
}

// inspect fills in what the cards show when a call starts.
func (t *Transcript) inspect(it *Item, in map[string]any) {
	command, file := str(in, "command"), firstOf(in, "file_path", "notebook_path")
	if it.Tool == "Bash" {
		it.work = classify(command)
		it.work.Host = Mask(it.work.Host)
	} else {
		it.work = toolWork(it.Tool)
	}
	if it.hide {
		return
	}
	d := &it.detail
	if name, body := writtenFile(command); name != "" && it.work.Place == placeCode {
		it.work.Act = "write"
		d.File, d.Add = Mask(filepath.Base(name)), maskedLines(body)
	} else if command != "" {
		d.Cmd = maskedLines(strings.TrimSpace(dropHeredocs(command)))
	}
	if file != "" {
		d.File = Mask(filepath.Base(file))
	}
	switch it.Tool {
	case "Edit", "NotebookEdit":
		old, text := changed(str(in, "old_string"), firstOf(in, "new_string", "new_source"))
		d.Del, d.Add = maskedLines(old), maskedLines(text)
	case "Write":
		d.Add = maskedLines(str(in, "content"))
	case "WebSearch", "WebFetch":
		d.Query, _ = MaskCut(firstOf(in, "query", "url"), 200)
	case "ExitPlanMode":
		d.Query = "Is the plan OK?"
	case "AskUserQuestion":
		if list, _ := in["questions"].([]any); len(list) > 0 {
			q, _ := list[0].(map[string]any)
			d.Query, _ = MaskCut(str(q, "question"), 300)
		}
	default:
		if it.work.Place == placeWeb && command == "" {
			d.Query, _ = MaskCut(firstOf(in, "url", "query"), 200)
		}
	}
}

var (
	countPassed = regexp.MustCompile(`(?i)\b(\d+)\s+(?:tests?\s+)?pass(?:ed|ing)?\b|^\W*pass\s+(\d+)\b`)
	countFailed = regexp.MustCompile(`(?i)\b(\d+)\s+(?:tests?\s+)?fail(?:ed|ing|ures?)?\b|^\W*fail\s+(\d+)\b`)
	goResult    = regexp.MustCompile(`^\s*--- (PASS|FAIL): `)
	goPackage   = regexp.MustCompile(`^(?:FAIL|ok)\s+\S+`)
)

// testCounts reads results from the output of common test programs. Zero for
// both means the output doesn't say.
func testCounts(out string) (passed, failed int) {
	goPassed, goFailed := 0, 0
	count := func(m []string) int {
		n, _ := strconv.Atoi(m[1] + m[2])
		return n
	}
	for _, l := range strings.Split(ansi.ReplaceAllString(out, ""), "\n") {
		if m := goResult.FindStringSubmatch(l); m != nil {
			if m[1] == "PASS" {
				goPassed++
			} else {
				goFailed++
			}
		}
		if goPackage.MatchString(l) && strings.HasPrefix(l, "FAIL") {
			goFailed = max(1, goFailed)
		}
		// The last summary wins: jest prints suites first, then tests.
		if m := countPassed.FindStringSubmatch(l); m != nil {
			passed = count(m)
		}
		if m := countFailed.FindStringSubmatch(l); m != nil {
			failed = count(m)
		}
	}
	if passed+failed == 0 {
		return goPassed, goFailed
	}
	return passed, failed
}

// finish fills in what the cards show once a call has ended.
func (it *Item) finish() {
	if it.hide {
		return
	}
	switch {
	case it.work.Place == placeTest:
		it.detail.Passed, it.detail.Failed = testCounts(it.Output)
		it.detail.Out = lines(it.Output, true)
	case it.Tool == "Read":
		it.detail.Out = lines(it.Output, false)
	case it.Tool == "Bash":
		it.detail.Out = lines(it.Output, true)
	}
}

// World returns all agents and what they did since the last call. revs
// remembers how far each transcript was read. picked is shown even if closed.
func (s *Store) World(picked string, revs map[string]int) (actors []Actor, steps []Step, roots map[string]time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	actors, steps, roots = []Actor{}, []Step{}, map[string]time.Time{}
	add := func(a Actor, l *Transcript, root string) {
		if l == nil {
			actors = append(actors, a)
			return
		}
		a.Seen = l.modified.UnixMilli()
		actors = append(actors, a)
		known, items := revs[a.ID], l.items
		if known > l.rev {
			known = 0
		}
		if known == 0 {
			items = items[max(0, len(items)-firstSteps):]
		}
		for _, it := range items {
			if it.work.Place == placeGit && root != "" {
				// The end counts too: a long wait for checks is recent work.
				for _, stamp := range []string{it.Time, it.end} {
					if at, err := time.Parse(time.RFC3339, stamp); err == nil && at.After(roots[root]) {
						roots[root] = at
					}
				}
			}
			if it.rev <= known {
				continue
			}
			steps = append(steps, Step{
				Actor: a.ID, ID: it.ID, Time: it.Time, End: it.end, Title: clip(it.Title, 280), State: it.State,
				work: it.work, Detail: it.detail,
			})
		}
		revs[a.ID] = l.rev
	}
	for id, se := range s.sessions {
		if se.live == nil && id != picked {
			continue
		}
		status, _ := se.status()
		a := Actor{ID: id, Name: se.name(), Status: status}
		root := ""
		if list := s.roots(se); len(list) > 0 {
			root = list[0]
			a.Repo = repoID(root)
			roots[root] = time.Time{}
		}
		add(a, se.log, root)
		for _, sub := range se.agents {
			state := se.agentStatus(sub)
			if state != statusWorking && id != picked {
				continue
			}
			add(Actor{ID: id + "/" + sub.id, Name: sub.name(), Status: state, Parent: id, Repo: a.Repo}, sub.log, root)
		}
	}
	sort.Slice(actors, func(i, j int) bool { return actors[i].ID < actors[j].ID })
	return actors, steps, roots
}

// repoStates reads the git log of every repository in use.
func (s *Server) repoStates(ctx context.Context, roots map[string]time.Time) []RepoState {
	list := make([]string, 0, len(roots))
	for r := range roots {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := roots[list[i]], roots[list[j]]
		if a.Equal(b) {
			return list[i] < list[j]
		}
		return a.After(b)
	})
	out := []RepoState{}
	for _, root := range list[:min(maxRepos, len(list))] {
		r := RepoState{ID: repoID(root), Name: Mask(filepath.Base(root)), RepoLog: ReadRepoLog(root, time.Now().Add(-s.store.window))}
		active := roots[root]
		for _, p := range r.Pushes {
			if at := time.UnixMilli(p.Time); at.After(active) {
				active = at
			}
		}
		r.GitHub = s.hub.Get(s.slug(ctx, root), active)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// slug finds the GitHub name of a repository, and remembers it for a while.
func (s *Server) slug(ctx context.Context, root string) string {
	if s.hub == nil {
		return ""
	}
	s.mu.Lock()
	c, ok := s.slugs[root]
	s.mu.Unlock()
	if ok && time.Since(c.at) < time.Minute {
		return c.root
	}
	url, _, _ := NewDiffer(root, time.Time{}, true).git(ctx, 64<<10, "config", "--get", "remote.origin.url")
	c = cachedRepo{remoteSlug(string(url)), time.Now()}
	s.mu.Lock()
	s.slugs[root] = c
	s.mu.Unlock()
	return c.root
}

// watchWorld sends steps quickly and looks at git and GitHub once a second.
func (s *Server) watchWorld(ctx context.Context, picked string, out chan<- WorldView) {
	revs := map[string]int{}
	var lastActors, lastRepos []byte
	var next time.Time
	for {
		view := WorldView{}
		var roots map[string]time.Time
		view.Actors, view.Steps, roots = s.store.World(picked, revs)
		news := len(view.Steps) > 0
		if begin := time.Now(); begin.After(next) {
			repos := s.repoStates(ctx, roots)
			next = time.Now().Add(max(time.Second, 5*time.Since(begin)))
			if b, _ := json.Marshal(repos); !bytes.Equal(b, lastRepos) {
				lastRepos, view.Repos, news = b, repos, true
			}
		}
		if b, _ := json.Marshal(view.Actors); !bytes.Equal(b, lastActors) {
			lastActors, news = b, true
		}
		if news {
			select {
			case out <- view:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}
