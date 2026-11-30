package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
)

const bootstrapToken = "loopback-test-token-p31b"

// P3-AT03: the formal serve path must reach the listener with both valid
// databases, and reject invalid Catalog inputs before creating Runtime.
func TestDevelopmentDualDatabaseCLI(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	for _, tc := range []struct {
		name string
		want string
	}{
		{"valid", ""},
		{"catalog_only", "both -catalog-db and -catalog-sha256"},
		{"sha_only", "both -catalog-db and -catalog-sha256"},
		{"explicit_empty", "catalog path"},
		{"invalid_sha_format", "invalid catalog SHA-256"},
		{"missing_catalog", "catalog file"},
		{"wrong_sha", "SHA-256 mismatch"},
		{"bad_schema", "food_variants"},
		{"same_file", "must be different files"},
		{"symlink_alias", "must be different files"},
		{"hard_link_alias", "must be different files"},
		{"lock_alias", "must be different files"},
		{"sidecar_alias", "must be different files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogPath := filepath.Join(t.TempDir(), "published catalog.sqlite")
			setup := ""
			if tc.name == "bad_schema" {
				setup = "DROP TABLE food_variants"
			}
			createBootstrapCatalog(t, catalogPath, setup)
			sha := bootstrapSHA(t, catalogPath)
			runtimePath := filepath.Join(t.TempDir(), "runtime.db")
			switch tc.name {
			case "same_file":
				runtimePath = catalogPath
			case "symlink_alias":
				if err := os.Symlink(catalogPath, runtimePath); err != nil {
					t.Fatal(err)
				}
			case "hard_link_alias":
				if err := os.Link(catalogPath, runtimePath); err != nil {
					t.Fatal(err)
				}
			case "lock_alias":
				if err := os.Link(catalogPath, runtimePath+".lock"); err != nil {
					t.Fatal(err)
				}
			case "sidecar_alias":
				if err := os.Link(catalogPath, runtimePath+"-journal"); err != nil {
					t.Fatal(err)
				}
			}
			poolTemp := t.TempDir()
			t.Setenv("TMPDIR", poolTemp)
			occupied, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = occupied.Close() })
			args := bootstrapArgs(runtimePath, occupied.Addr().String(), "http://127.0.0.1:1/v1")
			switch tc.name {
			case "catalog_only":
				args = append(args, "-catalog-db", catalogPath)
			case "sha_only":
				args = append(args, "-catalog-sha256", sha)
			case "explicit_empty":
				args = append(args, "-catalog-db=", "-catalog-sha256=")
			case "missing_catalog":
				args = appendCatalogArgs(args, catalogPath+".missing", sha)
			case "wrong_sha":
				args = appendCatalogArgs(args, catalogPath, strings.Repeat("0", 64))
			case "invalid_sha_format":
				args = appendCatalogArgs(args, catalogPath, "not-hex")
			default:
				args = appendCatalogArgs(args, catalogPath, sha)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err = serve(ctx, args)
			if tc.name == "valid" {
				var listenError *net.OpError
				if !errors.As(err, &listenError) || listenError.Op != "listen" {
					t.Fatalf("valid configuration did not reach the real listener: %v", err)
				}
				if _, err := os.Stat(runtimePath); err != nil {
					t.Fatalf("Runtime was not initialized: %v", err)
				}
				reopened, err := runs.Open(runtimePath)
				if err != nil {
					t.Fatalf("Runtime was not initialized: %v", err)
				}
				if err := reopened.Close(); err != nil {
					t.Fatal(err)
				}
				assertBootstrapUnlocked(t, runtimePath)
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("serve error = %v, want %q", err, tc.want)
				}
				switch tc.name {
				case "same_file", "symlink_alias", "hard_link_alias":
					if got := bootstrapSHA(t, runtimePath); got != sha {
						t.Error("Catalog alias changed during invalid startup")
					}
				default:
					assertBootstrapMissing(t, runtimePath)
				}
				if tc.name != "lock_alias" {
					assertBootstrapMissing(t, runtimePath+".lock")
				}
			}
			assertBootstrapTempEmpty(t, poolTemp)
			if got := bootstrapSHA(t, catalogPath); got != sha {
				t.Error("Catalog source changed")
			}
		})
	}
}

// P3-AT04: real HTTP Calculator runs survive an ordinary SSE disconnect.
// Service shutdown with a second SSE subscription still open must settle its
// worker and release the lock, and the same Runtime must then reopen.
func TestDevelopmentDualDatabaseLifecycle(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	for _, withCatalog := range []bool{false, true} {
		name := "calculator_only"
		if withCatalog {
			name = "with_catalog"
		}
		t.Run(name, func(t *testing.T) {
			catalogPath := filepath.Join(t.TempDir(), "catalog.sqlite")
			createBootstrapCatalog(t, catalogPath, "")
			digest := bootstrapSHA(t, catalogPath)
			runtimePath := filepath.Join(t.TempDir(), "runtime.db")
			temp := t.TempDir()
			t.Setenv("TMPDIR", temp)
			calcEntered, finishCalc := make(chan struct{}), make(chan struct{})
			shutdownEntered, shutdownCancelled := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Messages []struct {
						Role, Content string
						ID            string `json:"tool_call_id"`
					}
					Tools []struct {
						Function struct{ Name string }
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					return
				}
				tools := map[string]bool{}
				for _, tool := range input.Tools {
					tools[tool.Function.Name] = true
				}
				if len(input.Tools) != 2 || !tools["calculator"] || !tools["finish"] {
					t.Error("unexpected development tool registry")
					return
				}
				id, tool, args := "multiply", "calculator", `{"op":"mul","a":6,"b":7}`
				switch calls.Add(1) {
				case 1:
					close(calcEntered)
					select {
					case <-finishCalc:
					case <-r.Context().Done():
						t.Error("closing the SSE subscriber cancelled the Calculator model")
						return
					}
				case 2:
					tail := input.Messages[len(input.Messages)-1]
					var receipt struct {
						ID    string `json:"obs_id"`
						Value float64
					}
					if err := json.Unmarshal([]byte(tail.Content), &receipt); err != nil ||
						tail.Role != "tool" || tail.ID != "multiply" || receipt.ID == "" || receipt.Value != 42 {
						t.Errorf("invalid Calculator tool receipt: %+v, %v", receipt, err)
						return
					}
					id, tool, args = "complete", "finish", fmt.Sprintf(`{"obs_id":%q}`, receipt.ID)
				case 3:
					close(shutdownEntered)
					<-r.Context().Done()
					close(shutdownCancelled)
					return
				default:
					t.Error("unexpected model request")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"stub","object":"chat.completion","model":"stub","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, id, tool, args)
			}))
			t.Cleanup(provider.Close)
			address := unusedBootstrapAddress(t)
			args := bootstrapArgs(runtimePath, address, provider.URL)
			if withCatalog {
				args = appendCatalogArgs(args, catalogPath, digest)
			}
			stop, done := launchBootstrap(t, args)
			base := "http://" + address + "/api/v2"
			conversation := waitBootstrapJSON(t, base+"/conversations", http.MethodPost, "{}", 201, func(_ map[string]any) bool { return true })
			runsURL := base + "/conversations/" + conversation["id"].(string) + "/runs"
			first := waitBootstrapJSON(t, runsURL, http.MethodPost, `{"client_message_id":"first","text":"calculate"}`, 202, func(_ map[string]any) bool { return true })
			waitBootstrapSignal(t, calcEntered, "Calculator model entry")
			firstURL := base + "/runs/" + first["run_id"].(string)
			stream := openBootstrapSSE(t, firstURL+"/events")
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			close(finishCalc)
			snapshot := waitBootstrapJSON(t, firstURL, http.MethodGet, "", 200, func(row map[string]any) bool { return row["status"] != "running" })
			if snapshot["status"] != "completed" || snapshot["value"] != 42.0 {
				t.Fatalf("Calculator did not complete after SSE disconnect: %v", snapshot)
			}
			second := waitBootstrapJSON(t, runsURL, http.MethodPost, `{"client_message_id":"shutdown","text":"hold"}`, 202, func(_ map[string]any) bool { return true })
			waitBootstrapSignal(t, shutdownEntered, "shutdown model entry")
			lastURL := base + "/runs/" + second["run_id"].(string)
			openBootstrapSSE(t, lastURL+"/events")
			stop()
			waitBootstrapExit(t, done)
			waitBootstrapSignal(t, shutdownCancelled, "worker cancellation")
			assertBootstrapTempEmpty(t, temp)
			assertBootstrapUnlocked(t, runtimePath)

			stopAgain, doneAgain := launchBootstrap(t, args)
			restored := waitBootstrapJSON(t, lastURL, http.MethodGet, "", 200, func(_ map[string]any) bool { return true })
			if restored["status"] != "failed" || restored["error_code"] != "service_stopped" {
				t.Fatalf("shutdown terminal was not persisted before restart: %v", restored)
			}
			if calls.Load() != 3 {
				t.Fatalf("expected two completed Calculator calls and one cancelled call, got %d", calls.Load())
			}
			stopAgain()
			waitBootstrapExit(t, doneAgain)
			assertBootstrapTempEmpty(t, temp)
			if got := bootstrapSHA(t, catalogPath); got != digest {
				t.Error("Catalog source changed")
			}
		})
	}
}

func unusedBootstrapAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func launchBootstrap(t *testing.T, args []string) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- serve(ctx, args)
	}()
	t.Cleanup(func() {
		cancel()
		waitBootstrapExit(t, done)
	})
	return cancel, done
}

func waitBootstrapExit(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(4 * time.Second):
		t.Error("service did not finish shutdown")
	}
}

func waitBootstrapSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func bootstrapRequest(t *testing.T, method, endpoint, body string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bootstrapToken)
	timeout := 3 * time.Second
	if strings.HasSuffix(endpoint, "/events") {
		timeout = 10 * time.Second
	}
	return (&http.Client{Timeout: timeout}).Do(req)
}

func waitBootstrapJSON(t *testing.T, endpoint, method, body string, status int, done func(map[string]any) bool) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		resp, err := bootstrapRequest(t, method, endpoint, body)
		if err == nil {
			var row map[string]any
			err = json.NewDecoder(resp.Body).Decode(&row)
			resp.Body.Close()
			if resp.StatusCode != status || err != nil {
				t.Fatalf("%s %s: status=%d body=%v err=%v", method, endpoint, resp.StatusCode, row, err)
			}
			if done(row) {
				return row
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s %s did not return the expected state", method, endpoint)
	return nil
}

func openBootstrapSSE(t *testing.T, endpoint string) io.Closer {
	t.Helper()
	resp, err := bootstrapRequest(t, http.MethodGet, endpoint, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected SSE response: %d %v", resp.StatusCode, resp.Header)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if scanner.Text() == "event: accepted" {
			return resp.Body
		}
	}
	t.Fatalf("missing accepted SSE event: %v", scanner.Err())
	return nil
}

func bootstrapArgs(database, listen, provider string) []string {
	return []string{"-dev-calculator", "-db", database, "-listen", listen, "-provider", provider}
}

func appendCatalogArgs(args []string, catalogPath, sha string) []string {
	return append(args, "-catalog-db", catalogPath, "-catalog-sha256", sha)
}

func createBootstrapCatalog(t *testing.T, path, setup string) {
	t.Helper()
	schema, err := os.ReadFile("../../../pipeline/v2_catalog.sql")
	if err != nil {
		t.Fatal(err)
	}
	uri := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), string(schema)+`
PRAGMA application_id=1296909106;
PRAGMA user_version=1;
INSERT INTO restaurant(id,code,name) VALUES ('r1','r1','测试餐厅');
INSERT INTO food(id,code,restaurant_id,name,review_hold,meal_role,review_status)
VALUES ('f1','f1','r1','测试餐',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f1:base','f1','标准份',0,1500,'listed');
INSERT INTO seed_manifest VALUES (
    1,1,printf('%064d',0),printf('%064d',0),printf('%064d',0),printf('%064d',0),printf('%064d',0),
    '{"restaurants":1,"foods":1,"variants":1,"review_hold":0}',
    '{"restaurants":1,"foods":1,"variants":1,"review_hold":0}'
);
`+setup); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func bootstrapSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func assertBootstrapMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected file %s: %v", path, err)
	}
}

func assertBootstrapTempEmpty(t *testing.T, path string) {
	t.Helper()
	files, err := os.ReadDir(path)
	if err != nil || len(files) != 0 {
		t.Errorf("Catalog temporary directory after shutdown: %v, %v", files, err)
	}
}

func assertBootstrapUnlocked(t *testing.T, path string) {
	t.Helper()
	lock, err := lockDevDatabase(path)
	if err != nil {
		t.Fatalf("Runtime lock was not released: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}
