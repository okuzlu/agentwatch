package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // running, passed, failed or skipped
	Start int64  `json:"start,omitempty"`
	End   int64  `json:"end,omitempty"`
}

type PullRequest struct {
	Number  int     `json:"n"`
	Title   string  `json:"title"`
	State   string  `json:"state"` // open, merged or closed
	Branch  string  `json:"branch"`
	Created int64   `json:"created"`
	Merged  int64   `json:"merged,omitempty"`
	Hash    string  `json:"h"`
	Checks  []Check `json:"checks"`
}

type GitHubView struct {
	Slug       string        `json:"slug"`
	Pulls      []PullRequest `json:"pulls"`
	Main       string        `json:"main"`
	MainHash   string        `json:"mainHash"`
	MainChecks []Check       `json:"mainChecks"`
	Error      string        `json:"error,omitempty"`
}

func (v *GitHubView) running() bool {
	lists := [][]Check{v.MainChecks}
	for _, p := range v.Pulls {
		if p.State == "open" {
			lists = append(lists, p.Checks)
		}
	}
	for _, l := range lists {
		for _, c := range l {
			// Something stuck for hours is not worth asking about so often.
			if c.State == "running" && (c.Start == 0 || time.Since(time.UnixMilli(c.Start)) < 2*time.Hour) {
				return true
			}
		}
	}
	return false
}

type hubEntry struct {
	view  *GitHubView
	asked time.Time
	busy  bool
}

// Hub asks GitHub about pull requests and checks through the gh program, and
// so with its login. It only reads. A nil Hub asks nothing.
type Hub struct {
	ctx context.Context
	ask func(ctx context.Context, owner, name string) ([]byte, error)

	mu    sync.Mutex
	repos map[string]*hubEntry
}

func NewHub(ctx context.Context) *Hub {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil
	}
	return &Hub{ctx: ctx, repos: map[string]*hubEntry{}, ask: func(ctx context.Context, owner, name string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, gh, "api", "graphql", "-f", "query="+hubQuery, "-f", "owner="+owner, "-f", "name="+name)
		cmd.Dir = "/"
		cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
		return cmd.Output()
	}}
}

// Get returns what is known and asks again in the background when due. active
// is the last time an agent did something with this repository on GitHub.
func (h *Hub) Get(slug string, active time.Time) *GitHubView {
	if h == nil || slug == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.repos[slug]
	if e == nil {
		e = &hubEntry{}
		h.repos[slug] = e
	}
	pause := 2 * time.Minute
	quiet := time.Since(active)
	switch {
	case e.view != nil && e.view.Error != "":
	case e.view != nil && e.view.running(), quiet < 3*time.Minute:
		pause = 10 * time.Second
	case quiet > time.Hour:
		pause = 15 * time.Minute
	}
	if !e.busy && time.Since(e.asked) > pause {
		e.busy, e.asked = true, time.Now()
		go h.fetch(slug, e)
	}
	return e.view
}

func (h *Hub) fetch(slug string, e *hubEntry) {
	ctx, cancel := context.WithTimeout(h.ctx, 20*time.Second)
	defer cancel()
	owner, name, _ := strings.Cut(slug, "/")
	out, err := h.ask(ctx, owner, name)
	var view *GitHubView
	if err == nil {
		view, err = parseHub(slug, out)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e.busy = false
	if err != nil {
		// Keep the last good answer; the reason could name private things.
		if e.view == nil || e.view.Error != "" {
			e.view = &GitHubView{Slug: slug, Pulls: []PullRequest{}, MainChecks: []Check{}, Error: "GitHub didn't answer for this repository."}
		}
		return
	}
	e.view = view
}

const hubQuery = `query($owner:String!,$name:String!){repository(owner:$owner,name:$name){
defaultBranchRef{name target{...on Commit{oid ...checks}}}
pullRequests(first:5,orderBy:{field:UPDATED_AT,direction:DESC}){nodes{number title state headRefName createdAt mergedAt commits(last:1){nodes{commit{oid ...checks}}}}}}}
fragment checks on Commit{statusCheckRollup{contexts(first:40){nodes{__typename ...on CheckRun{name status conclusion startedAt completedAt} ...on StatusContext{context state createdAt}}}}}`

type hubCommit struct {
	Oid               string
	StatusCheckRollup *struct {
		Contexts struct {
			Nodes []struct {
				Typename    string `json:"__typename"`
				Name        string
				Status      string
				Conclusion  string
				StartedAt   time.Time
				CompletedAt time.Time
				Context     string
				State       string
				CreatedAt   time.Time
			}
		}
	}
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (c hubCommit) checks() []Check {
	out := []Check{}
	if c.StatusCheckRollup == nil {
		return out
	}
	for _, n := range c.StatusCheckRollup.Contexts.Nodes {
		k := Check{Name: n.Name, State: "running", Start: millis(n.StartedAt)}
		result := n.Conclusion
		if n.Typename == "StatusContext" {
			k.Name, k.Start = n.Context, millis(n.CreatedAt)
			if result = n.State; result == "PENDING" || result == "EXPECTED" {
				result = ""
			}
		}
		k.Name, _ = MaskCut(k.Name, 80)
		switch result {
		case "":
		case "SUCCESS":
			k.State = "passed"
		case "NEUTRAL", "SKIPPED", "STALE":
			k.State = "skipped"
		default:
			k.State = "failed"
		}
		if k.State != "running" {
			if k.End = millis(n.CompletedAt); k.End == 0 {
				k.End = k.Start
			}
		}
		out = append(out, k)
	}
	return out
}

func parseHub(slug string, b []byte) (*GitHubView, error) {
	var r struct {
		Data struct {
			Repository struct {
				DefaultBranchRef struct {
					Name   string
					Target hubCommit
				}
				PullRequests struct {
					Nodes []struct {
						Number      int
						Title       string
						State       string
						HeadRefName string
						CreatedAt   time.Time
						MergedAt    time.Time
						Commits     struct {
							Nodes []struct{ Commit hubCommit }
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	short := func(h string) string { return h[:min(7, len(h))] }
	repo := r.Data.Repository
	v := &GitHubView{
		Slug: slug, Pulls: []PullRequest{}, Main: Mask(repo.DefaultBranchRef.Name),
		MainHash: short(repo.DefaultBranchRef.Target.Oid), MainChecks: repo.DefaultBranchRef.Target.checks(),
	}
	for _, n := range repo.PullRequests.Nodes {
		p := PullRequest{
			Number: n.Number, State: strings.ToLower(n.State), Branch: Mask(n.HeadRefName),
			Created: millis(n.CreatedAt), Merged: millis(n.MergedAt), Checks: []Check{},
		}
		p.Title, _ = MaskCut(n.Title, 160)
		if c := n.Commits.Nodes; len(c) > 0 {
			p.Hash, p.Checks = short(c[0].Commit.Oid), c[0].Commit.checks()
		}
		v.Pulls = append(v.Pulls, p)
	}
	return v, nil
}
