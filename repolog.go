package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	logTail    = 32 << 10
	maxCommits = 12
	maxPushes  = 8
)

type Commit struct {
	Hash   string `json:"h"`
	Time   int64  `json:"t"`
	Title  string `json:"title"`
	Branch string `json:"branch"`
}

type Push struct {
	Hash   string `json:"h"`
	Time   int64  `json:"t"`
	Branch string `json:"branch"`
}

// RepoLog is what git itself wrote down about commits and pushes. That makes
// it exact, even while a long command is still running.
type RepoLog struct {
	Branch  string   `json:"branch"`
	Commits []Commit `json:"commits"`
	Pushes  []Push   `json:"pushes"`
}

// gitDirs finds the folder of this checkout and the one its worktrees share.
func gitDirs(root string) (own, common string) {
	own = filepath.Join(root, ".git")
	if b, err := os.ReadFile(own); err == nil {
		dir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return own, own
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		own = dir
	}
	common = own
	if b, err := os.ReadFile(filepath.Join(own, "commondir")); err == nil {
		common = strings.TrimSpace(string(b))
		if !filepath.IsAbs(common) {
			common = filepath.Join(own, common)
		}
	}
	return own, common
}

type refEntry struct {
	old, new, text string
	at             time.Time
}

func readRefLog(path string) []refEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	from := max(0, st.Size()-logTail)
	b, err := io.ReadAll(io.NewSectionReader(f, from, logTail))
	if err != nil {
		return nil
	}
	if from > 0 {
		_, b, _ = bytes.Cut(b, []byte("\n"))
	}
	var out []refEntry
	for _, l := range strings.Split(string(b), "\n") {
		head, text, _ := strings.Cut(l, "\t")
		w := strings.Fields(head)
		if len(w) < 4 || len(w[0]) < 40 || len(w[1]) < 40 {
			continue
		}
		sec, err := strconv.ParseInt(w[len(w)-2], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, refEntry{w[0], w[1], text, time.Unix(sec, 0)})
	}
	return out
}

var githubRemote = regexp.MustCompile(`^(?:https?://(?:[^@/]*@)?github\.com/|(?:ssh://)?(?:[\w.-]+@)?[\w.-]*github[\w.-]*[:/])([\w.-]+)/([\w.-]+?)(?:\.git)?/?$`)

func remoteSlug(url string) string {
	if m := githubRemote.FindStringSubmatch(strings.TrimSpace(url)); m != nil {
		return m[1] + "/" + m[2]
	}
	return ""
}

// ReadRepoLog reads the commits and pushes made since a moment.
func ReadRepoLog(root string, since time.Time) RepoLog {
	l := RepoLog{Commits: []Commit{}, Pushes: []Push{}}
	own, common := gitDirs(root)
	if b, err := os.ReadFile(filepath.Join(own, "HEAD")); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: refs/heads/"); ok {
			l.Branch = Mask(ref)
		}
	}
	open := 0 // From here on the branch of the commits isn't known yet.
	on := func(branch string) {
		for ; open < len(l.Commits); open++ {
			l.Commits[open].Branch = branch
		}
	}
	for _, e := range readRefLog(filepath.Join(own, "logs", "HEAD")) {
		if move, ok := strings.CutPrefix(e.text, "checkout: moving from "); ok {
			from, _, _ := strings.Cut(move, " to ")
			on(Mask(from))
		}
		kind, title, ok := strings.Cut(e.text, ": ")
		if !ok || !strings.HasPrefix(kind, "commit") || e.at.Before(since) {
			continue
		}
		title, _ = MaskCut(title, 160)
		l.Commits = append(l.Commits, Commit{Hash: e.new[:7], Time: e.at.UnixMilli(), Title: title})
	}
	on(l.Branch)
	remotes := filepath.Join(common, "logs", "refs", "remotes")
	_ = filepath.WalkDir(remotes, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if st, err := d.Info(); err != nil || st.ModTime().Before(since) {
			return nil
		}
		rel, _ := filepath.Rel(remotes, p)
		_, branch, _ := strings.Cut(rel, "/")
		for _, e := range readRefLog(p) {
			if e.text == "update by push" && !e.at.Before(since) {
				l.Pushes = append(l.Pushes, Push{e.new[:7], e.at.UnixMilli(), Mask(branch)})
			}
		}
		return nil
	})
	sort.SliceStable(l.Pushes, func(i, j int) bool { return l.Pushes[i].Time < l.Pushes[j].Time })
	l.Commits = l.Commits[max(0, len(l.Commits)-maxCommits):]
	l.Pushes = l.Pushes[max(0, len(l.Pushes)-maxPushes):]
	return l
}
