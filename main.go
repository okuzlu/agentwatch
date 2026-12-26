// Command agentwatch shows what local Claude Code agents are doing, live.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"
)

var version = "dev" // Set by the CI build.

func main() {
	log.SetFlags(0)
	log.SetPrefix("agentwatch: ")
	port := flag.Int("port", 23100, "port on 127.0.0.1 (0 picks a free one)")
	dir := flag.String("claude-dir", "", "Claude Code folder (default ~/.claude)")
	window := flag.Duration("window", 24*time.Hour, "show sessions active within this time")
	github := flag.Bool("github", true, "ask GitHub about checks and pull requests with your gh login")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *showVersion {
		// "go install" sets no version, but records the module's.
		if info, ok := debug.ReadBuildInfo(); ok && version == "dev" {
			version = info.Main.Version
		}
		fmt.Println(version)
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	if *dir == "" {
		*dir = filepath.Join(home, ".claude")
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := NewStore(*dir, home, *window)
	go store.Run(ctx)

	actual := ln.Addr().(*net.TCPAddr).Port
	app := NewServer(store, actual)
	if *github {
		app.hub = NewHub(ctx)
	}
	srv := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	fmt.Printf("Open http://localhost:%d/login?token=%s\n", actual, app.token)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
