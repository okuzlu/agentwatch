package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	statusWorking  = "working"
	statusWaiting  = "waiting" // Can't go on without you.
	statusIdle     = "idle"
	statusFinished = "finished"
	statusUnknown  = "unknown"
)

// live is the part of ~/.claude/sessions/<pid>.json that agentwatch uses.
type live struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	StartedAt int64  `json:"startedAt"`
	ProcStart string `json:"procStart"`
}

type agentMeta struct {
	Description string `json:"description"`
	AgentType   string `json:"agentType"`
	Finished    bool   `json:"finished"`
}

type agent struct {
	id   string
	meta agentMeta
	log  *Transcript
}

type session struct {
	id     string
	live   *live
	log    *Transcript
	agents map[string]*agent
}

type RepoView struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Shared []string `json:"shared,omitempty"`
}

type AgentView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type SessionView struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Folder  string      `json:"folder"`
	Status  string      `json:"status"`
	Detail  string      `json:"detail"`
	Updated int64       `json:"updated"`
	Agents  []AgentView `json:"agents"`
	Repos   []RepoView  `json:"repos"`
}

type cachedRepo struct {
	root string
	at   time.Time
}

// Store holds the current state of all sessions.
type Store struct {
	dir    string
	home   string
	window time.Duration

	mu       sync.Mutex
	sessions map[string]*session
	repos    map[string]cachedRepo
}

func NewStore(dir, home string, window time.Duration) *Store {
	return &Store{
		dir: dir, home: home, window: window,
		sessions: map[string]*session{},
		repos:    map[string]cachedRepo{},
	}
}

func (s *Store) Run(ctx context.Context) {
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for i := 0; ; i++ {
		s.refresh(i%5 == 0)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// refresh updates live states and transcripts; discover also looks for new files.
func (s *Store) refresh(discover bool) {
	running := s.readLive()
	s.mu.Lock()
	fresh := false
	for id := range running {
		if s.sessions[id] == nil {
			fresh = true
		}
	}
	if discover || fresh {
		s.discover(running)
	}
	var logs []*Transcript
	for id, se := range s.sessions {
		se.live = running[id]
		if se.log != nil {
			logs = append(logs, se.log)
		}
		for _, a := range se.agents {
			logs = append(logs, a.log)
		}
	}
	s.mu.Unlock()
	// One file per lock, so the page stays responsive during the first load.
	for _, l := range logs {
		s.mu.Lock()
		_ = l.Poll()
		s.mu.Unlock()
	}
}

func (s *Store) readLive() map[string]*live {
	found := map[string]*live{}
	// Only *.json: the .key files next to them are none of our business.
	files, _ := filepath.Glob(filepath.Join(s.dir, "sessions", "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var l live
		if json.Unmarshal(b, &l) != nil || l.SessionID == "" || !alive(l.PID, l.ProcStart) {
			continue
		}
		if old := found[l.SessionID]; old == nil || l.StartedAt > old.StartedAt {
			found[l.SessionID] = &l
		}
	}
	return found
}

// alive checks the process and its start time, since process IDs get reused.
func alive(pid int, start string) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// The command name may hold spaces, so count fields after the last ")".
	_, rest, ok := cutLast(string(b), ")")
	fields := strings.Fields(rest)
	if !ok || len(fields) < 20 || fields[0] == "Z" {
		return false
	}
	return start == "" || fields[19] == start
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

func (s *Store) discover(running map[string]*live) {
	oldest := time.Now().Add(-s.window)
	keep := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(s.dir, "projects", "*", "*.jsonl"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		st, err := os.Stat(f)
		if err != nil || (running[id] == nil && st.ModTime().Before(oldest)) {
			continue
		}
		keep[id] = true
		se := s.session(id)
		if se.log == nil || se.log.path != f {
			// A session that moved folders can leave an older copy behind.
			if se.log != nil {
				if cur, err := os.Stat(se.log.path); err == nil && !cur.ModTime().Before(st.ModTime()) {
					continue
				}
			}
			se.log = NewTranscript(f, s.home)
		}
		s.discoverAgents(se, strings.TrimSuffix(f, ".jsonl"), oldest)
	}
	for id := range running {
		keep[id] = true
		s.session(id)
	}
	for id := range s.sessions {
		if !keep[id] {
			delete(s.sessions, id)
		}
	}
}

func (s *Store) session(id string) *session {
	if s.sessions[id] == nil {
		s.sessions[id] = &session{id: id, agents: map[string]*agent{}}
	}
	return s.sessions[id]
}

func (s *Store) discoverAgents(se *session, dir string, oldest time.Time) {
	files, _ := filepath.Glob(filepath.Join(dir, "subagents", "agent-*.jsonl"))
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil || st.ModTime().Before(oldest) {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "agent-"), ".jsonl")
		a := se.agents[id]
		if a == nil {
			a = &agent{id: id, log: NewTranscript(f, s.home)}
			se.agents[id] = a
		}
		if !a.meta.Finished {
			if b, err := os.ReadFile(strings.TrimSuffix(f, ".jsonl") + ".meta.json"); err == nil {
				_ = json.Unmarshal(b, &a.meta)
			}
		}
	}
}

// status explains a session in terms of what the user has to do.
func (se *session) status() (string, string) {
	if se.live == nil {
		return statusFinished, "Session closed"
	}
	if se.log != nil && len(se.log.questions) > 0 {
		return statusWaiting, "Asked you something"
	}
	switch se.live.Status {
	case "busy":
		return statusWorking, "Working"
	case "idle":
		return statusIdle, "Done, your turn"
	case "waiting":
		return statusWaiting, "Needs your OK or an answer"
	case "":
		return statusUnknown, "Open, status not reported"
	}
	detail, _ := MaskCut(se.live.Status, 60)
	return statusUnknown, "Reported as " + detail
}

func (se *session) name() string {
	n := ""
	if se.live != nil {
		n, _ = MaskCut(se.live.Name, 200)
	}
	if n == "" && se.log != nil {
		n = se.log.title
	}
	if n == "" {
		n = "Session " + se.id[:min(8, len(se.id))]
	}
	return n
}

func (a *agent) name() string {
	if a.meta.Description != "" {
		return Mask(a.meta.Description)
	}
	return strings.TrimSpace("Subagent " + a.meta.AgentType)
}

func (se *session) agentStatus(a *agent) string {
	if a.meta.Finished || se.live == nil || time.Since(a.log.modified) > 10*time.Minute {
		return statusFinished
	}
	return statusWorking
}

// started is when the changes shown for a session begin.
func (se *session) started() time.Time {
	if se.live != nil && se.live.StartedAt > 0 {
		return time.UnixMilli(se.live.StartedAt)
	}
	if se.log != nil {
		return se.log.first
	}
	return time.Time{}
}

// roots lists the repositories a session was in, latest first.
func (s *Store) roots(se *session) []string {
	var dirs []string
	if se.log != nil {
		dirs = se.log.recentDirs()
	}
	if se.live != nil {
		dirs = append(dirs, se.live.Cwd)
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if r := s.repo(d); r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

func (s *Store) repo(dir string) string {
	if c, ok := s.repos[dir]; ok && time.Since(c.at) < 5*time.Second {
		return c.root
	}
	root := findRepo(dir, s.home)
	if len(s.repos) > 2000 {
		clear(s.repos)
	}
	s.repos[dir] = cachedRepo{root, time.Now()}
	return root
}

// findRepo walks up to the folder holding .git. The home folder itself never
// counts, since diffing it would touch everything the user owns.
func findRepo(dir, home string) string {
	for d := filepath.Clean(dir); filepath.IsAbs(d) && d != "/" && d != home; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
	}
	return ""
}

func repoID(root string) string {
	h := sha256.Sum256([]byte(root))
	return hex.EncodeToString(h[:8])
}

func (s *Store) Views() []SessionView {
	s.mu.Lock()
	defer s.mu.Unlock()
	roots := map[string][]string{}
	users := map[string][]string{}
	for id, se := range s.sessions {
		roots[id] = s.roots(se)
		for _, r := range roots[id] {
			users[r] = append(users[r], id)
		}
	}
	out := make([]SessionView, 0, len(s.sessions))
	for id, se := range s.sessions {
		v := SessionView{ID: id, Name: se.name(), Agents: []AgentView{}, Repos: []RepoView{}}
		v.Status, v.Detail = se.status()
		switch {
		case se.live != nil:
			v.Folder = se.live.Cwd
		case se.log != nil:
			if d := se.log.recentDirs(); len(d) > 0 {
				v.Folder = d[0]
			}
		}
		if rest, ok := strings.CutPrefix(v.Folder, s.home); ok && (rest == "" || rest[0] == '/') {
			v.Folder = "~" + rest
		}
		v.Folder = Mask(v.Folder)
		if se.log != nil {
			v.Updated = se.log.modified.UnixMilli()
		}
		for _, r := range roots[id] {
			rv := RepoView{ID: repoID(r), Name: Mask(filepath.Base(r))}
			for _, other := range users[r] {
				if other != id {
					rv.Shared = append(rv.Shared, s.sessions[other].name())
				}
			}
			sort.Strings(rv.Shared)
			v.Repos = append(v.Repos, rv)
		}
		for _, a := range se.agents {
			v.Agents = append(v.Agents, AgentView{ID: a.id, Name: a.name(), Status: se.agentStatus(a)})
		}
		sort.Slice(v.Agents, func(i, j int) bool { return v.Agents[i].ID < v.Agents[j].ID })
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Status == statusFinished) != (b.Status == statusFinished) {
			return b.Status == statusFinished
		}
		if a.Status == statusFinished && a.Updated != b.Updated {
			return a.Updated > b.Updated
		}
		return a.ID < b.ID // Open sessions keep their place.
	})
	return out
}

func (s *Store) log(id, agentID string) *Transcript {
	se := s.sessions[id]
	if se == nil {
		return nil
	}
	if agentID == "" {
		return se.log
	}
	if a := se.agents[agentID]; a != nil {
		return a.log
	}
	return nil
}

// Feed returns copies of the items changed after rev.
func (s *Store) Feed(id, agentID string, rev int) ([]Item, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.log(id, agentID)
	if l == nil {
		return nil, rev
	}
	var out []Item
	for _, it := range l.items {
		if it.rev > rev {
			out = append(out, *it)
		}
	}
	return out, l.rev
}

func (s *Store) Item(id, agentID string, item int) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.log(id, agentID); l != nil {
		for _, it := range l.items {
			if it.ID == item {
				return *it, true
			}
		}
	}
	return Item{}, false
}

// Repo finds a repository of a session. Only folders the session worked in
// can be asked for, never a path from the browser.
func (s *Store) Repo(id, repo string) (root string, since time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se := s.sessions[id]
	if se == nil {
		return "", time.Time{}
	}
	for _, r := range s.roots(se) {
		if repo == "" || repoID(r) == repo {
			return r, se.started()
		}
	}
	return "", time.Time{}
}
