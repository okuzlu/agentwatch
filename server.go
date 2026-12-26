package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

//go:embed web
var web embed.FS

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

type Server struct {
	store  *Store
	token  string // In the printed link.
	cookie string // What the browser keeps instead.
	name   string
	hosts  map[string]bool
	mux    *http.ServeMux
	hub    *Hub

	mu    sync.Mutex
	slugs map[string]cachedRepo
}

func NewServer(store *Store, port int) *Server {
	s := &Server{
		store: store, token: rand.Text(), cookie: rand.Text(),
		name:  fmt.Sprintf("agentwatch_%d", port),
		hosts: map[string]bool{},
		mux:   http.NewServeMux(),
		slugs: map[string]cachedRepo{},
	}
	for _, h := range []string{"localhost", "127.0.0.1"} {
		s.hosts[fmt.Sprintf("%s:%d", h, port)] = true
	}
	s.mux.HandleFunc("GET /login", s.login)
	s.mux.HandleFunc("GET /{$}", page("index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /app.js", page("app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /orbit.js", page("orbit.js", "text/javascript; charset=utf-8"))
	for _, f := range []string{"inter.woff2", "jakarta.woff2"} {
		s.mux.HandleFunc("GET /"+f, page(f, "font/woff2"))
	}
	s.mux.HandleFunc("GET /app.css", page("app.css", "text/css; charset=utf-8"))
	s.mux.HandleFunc("GET /api/world", s.world)
	s.mux.HandleFunc("GET /api/events", s.events)
	s.mux.HandleFunc("GET /api/item", s.item)
	return s
}

func same(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	// The Host check stops DNS rebinding, the others stop foreign pages.
	origin := r.Header.Get("Origin")
	site := r.Header.Get("Sec-Fetch-Site")
	login := r.URL.Path == "/login"
	if !s.hosts[r.Host] || (origin != "" && origin != "http://"+r.Host) ||
		(!login && site != "" && site != "same-origin" && site != "none") {
		http.Error(w, "Refused: this request came from another site.", http.StatusForbidden)
		return
	}
	if !login {
		c, err := r.Cookie(s.name)
		if err != nil || !same(c.Value, s.cookie) {
			http.Error(w, "Open the link that agentwatch printed in your terminal.", http.StatusUnauthorized)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !same(r.URL.Query().Get("token"), s.token) {
		http.Error(w, "This link is no longer valid. Use the one agentwatch printed last.", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.name, Value: s.cookie, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	// A page instead of a redirect: a redirect that began on another site
	// would arrive without the strict cookie.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><meta http-equiv="refresh" content="0;url=/"><title>agentwatch</title><a href="/">Open agentwatch</a>`)
}

func page(name, kind string) http.HandlerFunc {
	b, err := web.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", kind)
		_, _ = w.Write(b)
	}
}

func (s *Server) item(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, _ := strconv.Atoi(q.Get("id"))
	it, ok := s.store.Item(q.Get("session"), q.Get("agent"), id)
	if !ok {
		http.Error(w, "This step is no longer in memory.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"input": it.Input, "output": it.Output, "state": it.State})
}

// stream prepares a response for server-sent events.
func stream(w http.ResponseWriter) (send func(event string, v any) error, ping func() error) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	send = func(event string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return err
		}
		return rc.Flush()
	}
	ping = func() error {
		if _, err := fmt.Fprint(w, ": still here\n\n"); err != nil {
			return err
		}
		return rc.Flush()
	}
	return send, ping
}

// world streams the list of sessions and everything the agents do.
func (s *Server) world(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	send, ping := stream(w)
	views := make(chan WorldView)
	go s.watchWorld(ctx, r.URL.Query().Get("session"), views)
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	alive := time.NewTicker(15 * time.Second)
	defer alive.Stop()
	var last []byte
	for {
		list := s.store.Views()
		if b, _ := json.Marshal(list); !bytes.Equal(b, last) {
			last = b
			if send("sessions", list) != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case v := <-views:
			if send("world", v) != nil {
				return
			}
		case <-alive.C:
			if ping() != nil {
				return
			}
		case <-tick.C:
		}
	}
}

// events streams the chosen session's feed and its diff.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, agentID := q.Get("session"), q.Get("agent")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	send, ping := stream(w)
	diffs := make(chan DiffView)
	go s.watchDiff(ctx, id, q.Get("repo"), q.Get("mode") == "uncommitted", diffs)
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	alive := time.NewTicker(15 * time.Second)
	defer alive.Stop()
	rev := 0
	for {
		if items, next := s.store.Feed(id, agentID, rev); next < rev {
			rev = 0 // The transcript was replaced; send it again.
		} else if len(items) > 0 {
			rev = next
			if send("feed", items) != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case d := <-diffs:
			if send("diff", d) != nil {
				return
			}
		case <-alive.C:
			if ping() != nil {
				return
			}
		case <-tick.C:
		}
	}
}

// watchDiff polls git only while someone looks at the repository.
func (s *Server) watchDiff(ctx context.Context, id, repo string, uncommitted bool, out chan<- DiffView) {
	var d *Differ
	var last []byte
	for {
		root, since := s.store.Repo(id, repo)
		view := DiffView{Files: []FileDiff{}}
		begin := time.Now()
		if root != "" {
			if d == nil || d.root != root || !d.since.Equal(since) {
				d = NewDiffer(root, since, uncommitted)
			}
			view = d.Run(ctx)
		}
		if b, _ := json.Marshal(view); !bytes.Equal(b, last) {
			last = b
			select {
			case out <- view:
			case <-ctx.Done():
				return
			}
		}
		// Slow repositories get a longer pause, so git never runs nonstop.
		pause := max(time.Second, 3*time.Since(begin))
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}
