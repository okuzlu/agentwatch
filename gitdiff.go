package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	emptyTree    = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	maxDiff      = 4 << 20
	maxFileText  = 200 << 10
	maxUntracked = 200
	maxNewFile   = 256 << 10
)

type FileDiff struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // new, changed, deleted or renamed
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Note    string `json:"note,omitempty"`
	Text    string `json:"text"`
	Changed int64  `json:"changed"`
	real    string
}

type DiffView struct {
	Repo  string     `json:"repo"`
	Files []FileDiff `json:"files"`
	Cut   bool       `json:"cut,omitempty"`
	Error string     `json:"error,omitempty"`
}

type seenFile struct {
	hash    uint64
	changed int64
}

// Differ compares a repository with its state when the session began.
type Differ struct {
	root        string
	since       time.Time
	uncommitted bool
	safe        []string
	seen        map[string]seenFile
}

func NewDiffer(root string, since time.Time, uncommitted bool) *Differ {
	return &Differ{root: root, since: since, uncommitted: uncommitted}
}

// git runs a read-only command with everything switched off that could take
// locks, reach the network or start programs named in the repository's config.
func (d *Differ) git(ctx context.Context, limit int64, args ...string) ([]byte, bool, error) {
	full := []string{"--no-optional-locks", "--no-pager", "-C", d.root,
		"-c", "core.fsmonitor=false", "-c", "core.quotePath=false",
		"-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false",
		"-c", "log.showSignature=false"}
	full = append(append(full, d.safe...), args...)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", full...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	if int64(len(out)) > limit {
		cancel()
		_ = cmd.Wait()
		// End on a whole line, so no half secret slips past the masks.
		return out[:bytes.LastIndexByte(out[:limit], '\n')+1], true, nil
	}
	if err := cmd.Wait(); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return nil, false, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return out, false, readErr
}

// disableFilters stops clean filters, which git diff would otherwise run.
func (d *Differ) disableFilters(ctx context.Context) error {
	d.safe = nil
	out, _, err := d.git(ctx, 1<<20, "config", "--null", "--name-only", "--get-regexp", `^filter\.`)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil // No filters configured.
		}
		return err
	}
	names := map[string]bool{}
	for _, key := range strings.Split(string(out), "\x00") {
		if name, _, ok := cutLast(key, "."); ok && !names[name] {
			names[name] = true
			if strings.Contains(name, "=") {
				return errors.New("this repository has a filter agentwatch can't switch off")
			}
			d.safe = append(d.safe, "-c", name+".clean=", "-c", name+".process=", "-c", name+".required=false")
		}
	}
	return nil
}

// base finds the commit to compare with.
func (d *Differ) base(ctx context.Context) string {
	if _, _, err := d.git(ctx, 1<<10, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return emptyTree
	}
	if d.uncommitted || d.since.IsZero() {
		return "HEAD"
	}
	base := ""
	// The reflog knows where HEAD was, also after amends and rebases.
	out, _, err := d.git(ctx, 1<<20, "log", "-g", "--date=unix", "--format=%H %gd %gs", "HEAD", "--")
	if err == nil {
		oldest := ""
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			hash, rest, ok := strings.Cut(l, " ")
			_, stamp, ok2 := strings.Cut(rest, "@{")
			stamp, subject, _ := strings.Cut(stamp, "}")
			ts, err := strconv.ParseInt(stamp, 10, 64)
			if !ok || !ok2 || err != nil {
				continue
			}
			oldest = hash
			if strings.HasPrefix(strings.TrimSpace(subject), "commit (initial)") {
				oldest = emptyTree
			}
			if ts <= d.since.Unix() {
				base = hash
				break
			}
		}
		if base == "" {
			base = oldest
		}
	}
	if base == "" {
		out, _, err := d.git(ctx, 1<<10, "rev-list", "-1", "--before="+strconv.FormatInt(d.since.Unix(), 10), "HEAD", "--")
		base = strings.TrimSpace(string(out))
		if err != nil || base == "" {
			return emptyTree
		}
	}
	if base == emptyTree {
		return base
	}
	// After a branch switch, compare from where the two branches split.
	if out, _, err := d.git(ctx, 1<<10, "merge-base", base, "HEAD"); err == nil {
		return strings.TrimSpace(string(out))
	}
	return base
}

func (d *Differ) Run(ctx context.Context) DiffView {
	view := DiffView{Repo: repoID(d.root), Files: []FileDiff{}}
	fail := func(err error) DiffView {
		view.Error, _ = MaskCut(err.Error(), 400)
		return view
	}
	if err := d.disableFilters(ctx); err != nil {
		return fail(err)
	}
	out, cut, err := d.git(ctx, maxDiff, "diff", "--no-ext-diff", "--no-textconv", "--no-color",
		"--ignore-submodules=all", "-M", "--unified=3", d.base(ctx), "--")
	if err != nil {
		return fail(err)
	}
	view.Cut = cut
	files := parseDiff(string(out))
	list, cut, err := d.git(ctx, 1<<20, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return fail(err)
	}
	names := strings.Split(string(list), "\x00")
	if len(names) > maxUntracked {
		names, cut = names[:maxUntracked], true
	}
	view.Cut = view.Cut || cut
	for _, n := range names {
		if n == "" || strings.HasSuffix(n, "/") {
			continue
		}
		if f, ok := newFile(d.root, n); ok {
			files = append(files, f)
		}
	}
	d.stamp(files)
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].Changed != files[j].Changed {
			return files[i].Changed > files[j].Changed
		}
		return files[i].real < files[j].real
	})
	view.Files = append(view.Files, files...)
	return view
}

// stamp notes when each file's diff last changed.
func (d *Differ) stamp(files []FileDiff) {
	next := map[string]seenFile{}
	now := time.Now().UnixMilli()
	for i := range files {
		f := &files[i]
		h := fnv.New64a()
		_, _ = io.WriteString(h, f.Status+"\x00"+f.Text)
		sum := h.Sum64()
		old, ok := d.seen[f.real]
		switch {
		case ok && old.hash == sum:
			f.Changed = old.changed
		case d.seen != nil:
			f.Changed = now
		default:
			if st, err := os.Lstat(filepath.Join(d.root, f.real)); err == nil {
				f.Changed = st.ModTime().UnixMilli()
			}
		}
		next[f.real] = seenFile{sum, f.Changed}
	}
	d.seen = next
}

// finish hides, masks and limits a file's diff. Nothing skips it.
func finish(f FileDiff, old, text string) FileDiff {
	f.real = f.Path
	f.Path = Mask(f.Path)
	if SecretFile(f.real) || SecretFile(old) {
		f.Note, f.Text = "Hidden: files like this usually hold secrets", ""
		return f
	}
	var cut bool
	f.Text, cut = MaskCut(text, maxFileText)
	if cut {
		f.Note = "Only the first part is shown"
	}
	return f
}

func newFile(root, name string) (FileDiff, bool) {
	f := FileDiff{Path: name, Status: "new"}
	p := filepath.Join(root, name)
	st, err := os.Lstat(p)
	if err != nil {
		return f, false
	}
	switch {
	case !st.Mode().IsRegular():
		f.Note = "Not a regular file"
		return finish(f, "", ""), true
	case st.Size() > maxNewFile:
		f.Note = "Too large to show"
		return finish(f, "", ""), true
	case SecretFile(name):
		return finish(f, "", ""), true
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return f, false
	}
	if bytes.IndexByte(b, 0) >= 0 {
		f.Note = "Binary file"
		return finish(f, "", ""), true
	}
	if len(b) == 0 {
		f.Note = "Empty file"
		return finish(f, "", ""), true
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	f.Added = len(lines)
	return finish(f, "", fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s", len(lines), strings.Join(lines, "\n+"))), true
}

func parseDiff(out string) []FileDiff {
	var files []FileDiff
	// Content lines start with a space, +, - or \, so this only hits headers.
	for _, part := range strings.Split("\n"+out, "\ndiff --git ")[1:] {
		head, body, hasBody := strings.Cut(part, "\n@@")
		lines := strings.Split(head, "\n")
		f := FileDiff{Status: "changed"}
		old := ""
		// "a/x b/x": both halves are equal unless the file was renamed.
		if n := (len(lines[0]) - 1) / 2; n > 2 {
			f.Path = unquote(lines[0][:n], "a/")
		}
		for _, l := range lines[1:] {
			switch {
			case strings.HasPrefix(l, "new file"):
				f.Status = "new"
			case strings.HasPrefix(l, "deleted file"):
				f.Status = "deleted"
			case strings.HasPrefix(l, "rename from "):
				f.Status = "renamed"
				old = unquote(l[len("rename from "):], "")
			case strings.HasPrefix(l, "rename to "):
				f.Path = unquote(l[len("rename to "):], "")
			case strings.HasPrefix(l, "--- ") && l != "--- /dev/null":
				old = unquote(l[4:], "a/")
				f.Path = old
			case strings.HasPrefix(l, "+++ ") && l != "+++ /dev/null":
				f.Path = unquote(l[4:], "b/")
			case strings.HasPrefix(l, "Binary files"):
				f.Note = "Binary file"
			}
		}
		text := ""
		if hasBody {
			text = strings.TrimSuffix("@@"+body, "\n")
			for _, l := range strings.Split(text, "\n") {
				switch {
				case strings.HasPrefix(l, "+"):
					f.Added++
				case strings.HasPrefix(l, "-"):
					f.Deleted++
				}
			}
		}
		files = append(files, finish(f, old, text))
	}
	return files
}

func unquote(p, prefix string) string {
	p = strings.TrimSuffix(p, "\t")
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	return strings.TrimPrefix(p, prefix)
}
