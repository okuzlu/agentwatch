package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	tailBytes  = 2 << 20
	maxTail    = 32 << 20
	wantItems  = 50
	maxLine    = 32 << 20
	maxItems   = 300
	maxRaw     = 64 << 10
	maxDirs    = 40
	hiddenNote = "Hidden: this step names a file that usually holds secrets."
)

// Item is one entry in the activity feed. All text in it is masked already.
type Item struct {
	ID     int    `json:"id"`
	Time   string `json:"time"`
	Kind   string `json:"kind"` // prompt, say or tool
	Tool   string `json:"tool,omitempty"`
	Title  string `json:"title"`
	State  string `json:"state,omitempty"` // running, done, failed or stopped
	Raw    bool   `json:"raw"`
	Input  string `json:"-"`
	Output string `json:"-"`
	rev    int
	hide   bool
	work   work
	detail Detail
	end    string
}

// Transcript follows one session or subagent file.
type Transcript struct {
	path      string
	home      string
	offset    int64
	opened    bool
	skipping  bool
	partial   []byte
	items     []*Item
	byTool    map[string]*Item
	questions map[string]bool
	dirs      map[string]time.Time
	title     string
	cwd       string
	first     time.Time
	modified  time.Time
	nextID    int
	rev       int
}

func NewTranscript(path, home string) *Transcript {
	t := &Transcript{path: path, home: home}
	t.reset()
	return t
}

func (t *Transcript) reset() {
	t.offset, t.opened, t.skipping, t.partial = 0, false, false, nil
	t.items = nil
	t.byTool = map[string]*Item{}
	t.questions = map[string]bool{}
	t.dirs = map[string]time.Time{}
}

// Poll reads what was added since the last call.
func (t *Transcript) Poll() error {
	st, err := os.Stat(t.path)
	if err != nil {
		return err
	}
	size := st.Size()
	t.modified = st.ModTime()
	if t.opened && size == t.offset {
		return nil
	}
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if size < t.offset {
		t.reset()
	}
	if t.opened {
		return t.read(f, size)
	}
	// Transcripts can be tens of megabytes and the feed needs only the end.
	// Images take up a lot of room, so go further back if little turned up.
	for tail := int64(tailBytes); ; tail *= 4 {
		t.reset()
		t.opened = true
		t.first = firstTime(f)
		if size > tail {
			t.offset = size - tail
			t.skipping = true
		}
		err := t.read(f, size)
		if err != nil || size <= tail || tail >= maxTail || len(t.items) >= wantItems {
			return err
		}
	}
}

func (t *Transcript) read(f *os.File, size int64) error {
	buf := make([]byte, 256<<10)
	for t.offset < size {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-t.offset)], t.offset)
		if n == 0 {
			return err
		}
		t.offset += int64(n)
		t.feed(buf[:n])
	}
	return nil
}

func firstTime(f *os.File) time.Time {
	buf := make([]byte, 256<<10)
	n, _ := f.ReadAt(buf, 0)
	for _, line := range bytes.Split(buf[:n], []byte("\n")) {
		var r struct{ Timestamp string }
		if json.Unmarshal(line, &r) == nil && r.Timestamp != "" {
			if ts, err := time.Parse(time.RFC3339, r.Timestamp); err == nil {
				return ts
			}
		}
	}
	return time.Time{}
}

func (t *Transcript) feed(b []byte) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			if !t.skipping {
				t.partial = append(t.partial, b...)
				if len(t.partial) > maxLine {
					t.partial, t.skipping = nil, true
				}
			}
			return
		}
		if !t.skipping {
			t.partial = append(t.partial, b[:i]...)
			t.line(t.partial)
			t.partial = t.partial[:0]
		}
		t.skipping = false
		b = b[i+1:]
	}
}

type row struct {
	Type             string          `json:"type"`
	Timestamp        string          `json:"timestamp"`
	Cwd              string          `json:"cwd"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	AITitle          string          `json:"aiTitle"`
	Message          json.RawMessage `json:"message"`
	ToolUseID        string          `json:"toolUseId"`
	Name             string          `json:"name"`
	Input            json.RawMessage `json:"input"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (t *Transcript) line(b []byte) {
	var r row
	if json.Unmarshal(b, &r) != nil {
		return
	}
	at, _ := time.Parse(time.RFC3339, r.Timestamp)
	if r.Cwd != "" {
		t.visit(r.Cwd, at)
		t.cwd = r.Cwd
	}
	switch r.Type {
	case "ai-title":
		if r.AITitle != "" {
			t.title, _ = MaskCut(r.AITitle, 200)
		}
	case "call-started":
		// Written when a call begins, often before its assistant row.
		t.toolStart(r.ToolUseID, r.Name, r.Input, r.Timestamp, at)
	case "assistant":
		for _, c := range blocks(r.Message) {
			switch c.Type {
			case "text":
				if strings.TrimSpace(c.Text) != "" {
					text, cut := MaskCut(c.Text, 4000)
					if cut {
						text += " …"
					}
					t.add(&Item{Time: r.Timestamp, Kind: "say", Title: text, work: work{Act: "say"}})
				}
			case "tool_use":
				t.toolStart(c.ID, c.Name, c.Input, r.Timestamp, at)
			}
		}
	case "user":
		var said []string
		for _, c := range blocks(r.Message) {
			switch c.Type {
			case "tool_result":
				t.toolEnd(c, r.Timestamp)
			case "text":
				said = append(said, c.Text)
			}
		}
		if !r.IsMeta && !r.IsCompactSummary {
			t.prompt(strings.Join(said, "\n"), r.Timestamp)
		}
	}
}

// blocks reads message content, which is a string or a list.
func blocks(message json.RawMessage) []block {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(message, &m) != nil {
		return nil
	}
	return contentBlocks(m.Content)
}

func contentBlocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var list []block
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

var systemTags = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

func (t *Transcript) prompt(text, at string) {
	text = strings.TrimSpace(systemTags.ReplaceAllString(text, ""))
	for _, p := range []string{"<task-notification", "<command-", "<local-command", "[SYSTEM NOTIFICATION"} {
		if strings.HasPrefix(text, p) {
			return
		}
	}
	if text == "" {
		return
	}
	// A new prompt ends the previous turn, also after an interruption.
	for _, it := range t.items {
		if it.State == "running" {
			it.State, it.end = "stopped", at
			t.touch(it)
		}
	}
	clear(t.questions)
	title, cut := MaskCut(text, 4000)
	if cut {
		title += " …"
	}
	t.add(&Item{Time: at, Kind: "prompt", Title: title, work: work{Place: placeYou, Act: "prompt"}})
}

func (t *Transcript) add(it *Item) {
	t.nextID++
	it.ID = t.nextID
	t.touch(it)
	t.items = append(t.items, it)
	if len(t.items) > maxItems {
		drop := len(t.items) - maxItems
		gone := map[*Item]bool{}
		for _, old := range t.items[:drop] {
			gone[old] = true
		}
		for id, old := range t.byTool {
			if gone[old] {
				delete(t.byTool, id)
			}
		}
		t.items = append([]*Item(nil), t.items[drop:]...)
	}
}

func (t *Transcript) touch(it *Item) {
	t.rev++
	it.rev = t.rev
}

func (t *Transcript) toolStart(id, name string, input json.RawMessage, stamp string, at time.Time) {
	if id == "" || t.byTool[id] != nil {
		return
	}
	in := map[string]any{}
	_ = json.Unmarshal(input, &in)
	it := &Item{Time: stamp, Kind: "tool", Tool: name, State: "running", Raw: true}
	command, file := str(in, "command"), firstOf(in, "file_path", "notebook_path", "path")
	it.hide = MentionsSecretFile(command) || (file != "" && SecretFile(file))
	it.Title, _ = MaskCut(t.describe(name, in, it.hide), 400)
	switch {
	case it.hide:
		it.Input = hiddenNote
	case command != "":
		it.Input, _ = MaskCut(command, maxRaw)
	default:
		var pretty bytes.Buffer
		enc := json.NewEncoder(&pretty)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(in)
		it.Input, _ = MaskCut(pretty.String(), maxRaw)
	}
	t.inspect(it, in)
	t.byTool[id] = it
	t.add(it)
	if name == "AskUserQuestion" || name == "ExitPlanMode" {
		t.questions[id] = true
	}
	if file != "" && filepath.IsAbs(file) {
		t.visit(filepath.Dir(file), at)
	}
	for _, m := range commandPath.FindAllStringSubmatch(command, -1) {
		p := strings.Replace(m[1], "$HOME", t.home, 1)
		if strings.HasPrefix(p, "~/") {
			p = t.home + p[1:]
		}
		if filepath.IsAbs(p) {
			t.visit(filepath.Clean(p), at)
		}
	}
}

// commandPath finds folders a command works in or writes to.
var commandPath = regexp.MustCompile(`(?:\bcd|\s-C|>|\btee|\bmkdir -p|\b\w+=)\s*["']?((?:~|\$HOME|/\w)[^\s"';|&()<>$]*)`)

func (t *Transcript) toolEnd(c block, stamp string) {
	delete(t.questions, c.ToolUseID)
	it := t.byTool[c.ToolUseID]
	if it == nil {
		return
	}
	it.State, it.end = "done", stamp
	if c.IsError {
		it.State = "failed"
	}
	var out []string
	for _, b := range contentBlocks(c.Content) {
		switch b.Type {
		case "text":
			out = append(out, b.Text)
		case "":
		default:
			out = append(out, "["+b.Type+"]")
		}
	}
	if it.hide {
		it.Output = hiddenNote
	} else {
		text, cut := MaskCut(strings.Join(out, "\n"), maxRaw)
		if cut {
			text += "\n… output cut here"
		}
		it.Output = text
	}
	it.finish()
	t.touch(it)
}

func (t *Transcript) visit(dir string, at time.Time) {
	if old, ok := t.dirs[dir]; ok && old.After(at) {
		return
	}
	t.dirs[dir] = at
	if len(t.dirs) > maxDirs {
		oldest := dir
		for d, seen := range t.dirs {
			if seen.Before(t.dirs[oldest]) {
				oldest = d
			}
		}
		delete(t.dirs, oldest)
	}
}

// recentDirs lists visited folders, latest first.
func (t *Transcript) recentDirs() []string {
	list := make([]string, 0, len(t.dirs))
	for d := range t.dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := t.dirs[list[i]], t.dirs[list[j]]
		if a.Equal(b) {
			return list[i] < list[j]
		}
		return a.After(b)
	})
	return list
}

func str(in map[string]any, key string) string {
	s, _ := in[key].(string)
	return s
}

func firstOf(in map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := str(in, k); s != "" {
			return s
		}
	}
	return ""
}

func (t *Transcript) short(p string) string {
	if rest, ok := strings.CutPrefix(p, t.home+"/"); ok {
		return "~/" + rest
	}
	return p
}

// describe says in plain words what a call does.
func (t *Transcript) describe(name string, in map[string]any, hide bool) string {
	file := t.short(firstOf(in, "file_path", "notebook_path"))
	switch name {
	case "Bash":
		if d := str(in, "description"); d != "" {
			return d
		}
		if hide {
			return "Run a command (details hidden)"
		}
		first, _, _ := strings.Cut(strings.TrimSpace(str(in, "command")), "\n")
		return first
	case "Read":
		return "Read " + file
	case "Write":
		return "Write " + file
	case "Edit", "MultiEdit", "NotebookEdit":
		return "Edit " + file
	case "Grep", "Glob":
		return "Search files for " + str(in, "pattern")
	case "WebSearch":
		return "Search the web: " + str(in, "query")
	case "WebFetch":
		return "Read " + str(in, "url")
	case "Agent", "Task":
		return "Start subagent: " + str(in, "description")
	case "Skill":
		return "Use skill " + str(in, "skill")
	case "AskUserQuestion":
		return "Ask you a question"
	case "ExitPlanMode":
		return "Ask you to approve the plan"
	case "Yield":
		return "Wait for background work"
	}
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		server, tool, _ := strings.Cut(rest, "__")
		return fmt.Sprintf("%s: %s", server, strings.ReplaceAll(tool, "_", " "))
	}
	if d := str(in, "description"); d != "" {
		return d
	}
	return name
}
