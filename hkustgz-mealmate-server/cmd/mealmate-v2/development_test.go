package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A second dev service must not interrupt pending runs owned by the first.
func TestDevelopmentExclusiveRecovery(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", "local-test-token-for-slice1")
	entered := make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
	}))
	defer stub.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	db := filepath.Join(t.TempDir(), "slice1.db")
	args := []string{"-dev-calculator", "-db", db, "-provider", stub.URL, "-listen", addr}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, args) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	request := func(method, path, body string) (map[string]any, error) {
		r, _ := http.NewRequest(method, "http://"+addr+"/api/v2"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer local-test-token-for-slice1")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var data map[string]any
		err = json.NewDecoder(resp.Body).Decode(&data)
		return data, err
	}
	var c map[string]any
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		c, err = request("POST", "/conversations", "{}")
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	run, err := request("POST", "/conversations/"+c["id"].(string)+"/runs", `{"client_message_id":"primary","text":"calculate"}`)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("development service did not call local provider")
	}
	for _, tc := range []struct {
		name, want string
		link       func(string, string) error
	}{
		{name: "same_path", want: "lock unavailable"},
		{name: "symlink", want: "lock unavailable", link: os.Symlink},
		{name: "hard_link", want: "hard link", link: os.Link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			otherPath := db
			if tc.link != nil {
				otherPath = filepath.Join(t.TempDir(), "runtime-alias.db")
				if err := tc.link(db, otherPath); err != nil {
					t.Fatal(err)
				}
			}
			// The primary already holds this address. A wrongly admitted
			// startup still runs recovery before hitting the listen error.
			other, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			err := serve(other, []string{"-dev-calculator", "-db", otherPath, "-provider", stub.URL, "-listen", addr})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("second startup error = %v, want %q", err, tc.want)
			}
			if tc.link != nil {
				if _, err := os.Lstat(otherPath + ".lock"); !os.IsNotExist(err) {
					t.Errorf("second startup touched the alias lock path: %v", err)
				}
			}
			snapshot, err := request("GET", "/runs/"+run["run_id"].(string), "")
			if err != nil || snapshot["status"] != "running" || snapshot["error_code"] != nil {
				t.Fatalf("primary Run changed after the rejected startup: %v, %v", snapshot, err)
			}
		})
	}
}
