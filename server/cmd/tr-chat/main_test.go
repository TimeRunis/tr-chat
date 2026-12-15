package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/gofrs/flock"
)

func TestVersionWithoutConfigOrDatabase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TR_CHAT_CONFIG", filepath.Join(dir, "missing.json"))
	t.Setenv("TR_CHAT_DATA", filepath.Join(dir, "data"))
	for _, arg := range []string{"version", "--version"} {
		var out bytes.Buffer
		if err := runWithOutput(t.Context(), []string{arg}, &out); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); got != "TR Chat Light "+version+"\n" {
			t.Fatalf("unexpected version output %q", got)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("version should leave the directory empty: %v, %v", entries, err)
	}
}

func TestDefaultListener(t *testing.T) {
	cfg, err := readConfig("config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil || port != "8080" {
		t.Fatalf("unexpected default address %q", cfg.Addr)
	}
	ln, err := listen(net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := ln.Addr().(*net.TCPAddr).IP; !got.Equal(net.IPv4zero) {
		t.Fatalf("expected all IPv4 interfaces, got %v", got)
	}
}

func TestServeAndShutdown(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	listener, err := listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, db, auth.RegistrationInvite, nil) }()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + listener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestRejectSecondServer(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	lock := flock.New(filepath.Join(dir, "server.lock"))
	if ok, err := lock.TryLock(); !ok || err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := run(ctx, []string{"serve", "-data", dir, "-addr", "127.0.0.1:0"}); err == nil || ctx.Err() != nil {
		t.Fatal("expected immediate rejection of a second process", err)
	}
}
