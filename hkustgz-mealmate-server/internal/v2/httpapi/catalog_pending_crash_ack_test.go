//go:build darwin || linux

package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const pendingCrashRuntimeEnv = "MEALMATE_TEST_PENDING_ACK_RUNTIME"

func TestCatalogPendingCheckpointCrashBeforeCommitAck(t *testing.T) {
	if path := os.Getenv(pendingCrashRuntimeEnv); path != "" {
		pendingAckCrashChild(t, path, os.Getenv("MEALMATE_TEST_PENDING_ACK_CATALOG"), os.Getenv("MEALMATE_TEST_PENDING_ACK_CATALOG_SHA256"))
		return
	}

	dir := t.TempDir()
	runtimePath := filepath.Join(dir, "runtime.sqlite")
	menu, digest := catalogForRESTTest(t)
	var seq int
	var schema, menuPath string
	if err := menu.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &schema, &menuPath); err != nil || schema != "main" || menuPath == "" {
		t.Fatalf("find the fixture's verified Catalog path: schema=%q path=%q err=%v", schema, menuPath, err)
	}
	crashCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pipe, childPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	defer childPipe.Close()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	cmd := exec.CommandContext(crashCtx, binary, "-test.run=^TestCatalogPendingCheckpointCrashBeforeCommitAck$")
	cmd.Env = []string{pendingCrashRuntimeEnv + "=" + runtimePath, "MEALMATE_TEST_PENDING_ACK_CATALOG=" + menuPath,
		"MEALMATE_TEST_PENDING_ACK_CATALOG_SHA256=" + digest, "TMPDIR=" + dir}
	cmd.ExtraFiles = []*os.File{childPipe}
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	_ = childPipe.Close()
	var source struct{ Run, Conversation string }
	if err := json.NewDecoder(pipe).Decode(&source); err != nil {
		cancel()
		exit := cmd.Wait()
		t.Fatalf("child never reached the native COMMIT barrier: decode=%v exit=%v output=%s", err, exit, &output)
	}
	if source.Run == "" || source.Conversation == "" {
		t.Fatalf("post-COMMIT checkpoint did not identify its source: %+v", source)
	}

	u := url.URL{Scheme: "file", Path: runtimePath}
	observer, err := sql.Open("sqlite3", u.String()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	// The writer is still suspended inside the driver after the native COMMIT.
	// This independent physical connection proves exactly what got to disk.
	requireDurablePendingAckSource(t, observer, source.Run, source.Conversation, digest)
	t.Log("independent SQLite reader saw the unique hard-clause journal entry while Commit acknowledgement remained blocked")
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	status, signaled := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if killErr != nil || waitErr == nil || !signaled || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("child did not die by SIGKILL at the acknowledgement barrier: kill=%v exit=%v output=%s", killErr, waitErr, &output)
	}
	requireDurablePendingAckSource(t, observer, source.Run, source.Conversation, digest)
	t.Log("SIGKILL preserved the exact journal row, with the source Run still running and no result")

	db, err := runs.Open(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	model := newModel()
	manager, err := runs.NewManager(t.Context(), db, model, runs.WithCatalog(rt.Config{}, menu, digest))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.CatalogHandler(manager, "test-token"))
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(func() { manager.Close(); server.Close() })
	f := &fixture{url: server.URL + "/api/v2", client: server.Client(), db: db, manager: manager,
		conversation: source.Conversation, id: source.Run}
	recovered := f.end(t, "failed")
	if recovered["error_code"] != "server_interrupted" || recovered["recommendation_result"] != nil || model.count.Load() != 0 {
		t.Fatalf("startup must settle the existing Run without fabricating a result or replaying its model: %v", recovered)
	}
	var pendingCount, sourceSeq, journalRows int
	var runID, kind, value, code string
	err = db.QueryRowContext(t.Context(), `
SELECT json_array_length(state_json,'$.pending_intent'),
 json_extract(state_json,'$.pending_intent[0].run_id'),json_extract(state_json,'$.pending_intent[0].source_input_seq'),
 json_extract(state_json,'$.pending_intent[0].kind'),json_extract(state_json,'$.pending_intent[0].value'),
 json_extract(state_json,'$.pending_intent[0].code'),
 (SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=?1)
FROM v2_constraint_state WHERE run_id=?1`, source.Run).Scan(&pendingCount, &runID, &sourceSeq, &kind, &value, &code, &journalRows)
	if err != nil || pendingCount != 1 || runID != source.Run || sourceSeq != 1 || kind != "exclude_ingredient" || value != "猪肉" ||
		code != "ingredients_unverified" || journalRows != 0 {
		t.Fatalf("startup did not promote and drain exactly the original private addition: count=%d source=%s/%d clause=%s/%s/%s journal=%d err=%v",
			pendingCount, runID, sourceSeq, kind, value, code, journalRows, err)
	}

	f.id = f.json(t, http.MethodPost, "/conversations/"+f.conversation+"/runs",
		`{"client_message_id":"next","text":"按原来的条件继续推荐。"}`, http.StatusAccepted)["run_id"].(string)
	if f.id == source.Run {
		t.Fatal("a subsequent turn must have its own Run")
	}
	receive(t, model.requests).send(call("recover", "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`))
	next := receive(t, model.requests)
	if receipt := next.obs(t, "recover"); receipt["status"] != "not_executed" || receipt["code"] != "ingredients_unverified" || receipt["obs_id"] != nil {
		t.Fatalf("reopened Runtime failed to preserve the hard clause: %v", receipt)
	}
	terminal := f.json(t, http.MethodPost, "/runs/"+f.id+"/cancel", `{}`, http.StatusOK)
	if terminal["status"] != "cancelled" || terminal["recommendation_result"] != nil {
		t.Fatalf("recovered constraint must not publish unverified cards: %v", terminal)
	}
	t.Log("startup promoted the hard clause and the next SDK Run rejected the unsupported recommendation")
}

func requireDurablePendingAckSource(t *testing.T, observer *sql.DB, sourceRun, sourceConversation, digest string) {
	t.Helper()
	var seq, accepted, applied, journalRows, otherRows int
	var kind, value, code, sha, owner, conversation, runStatus, inputState string
	err := observer.QueryRowContext(t.Context(), `
SELECT p.input_seq,p.kind,p.value,p.code,p.catalog_sha256,c.owner,c.id,r.status,r.accepted_rev,r.applied_rev,i.state,
       (SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=r.id),
       (SELECT count(*) FROM v2_catalog_observation WHERE run_id=r.id)
        +(SELECT count(*) FROM v2_constraint_state WHERE run_id=r.id)
        +(SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=r.id)
        +(SELECT count(*) FROM v2_recommendation_result WHERE run_id=r.id)
        +(SELECT count(*) FROM v2_event WHERE run_id=r.id AND kind IN ('result','done'))
FROM v2_catalog_pending_addition p JOIN v2_run r ON r.id=p.run_id
JOIN v2_conversation c ON c.id=r.conversation JOIN v2_input i ON i.run_id=r.id AND i.seq=p.input_seq
WHERE p.run_id=?`, sourceRun).Scan(&seq, &kind, &value, &code, &sha, &owner, &conversation, &runStatus,
		&accepted, &applied, &inputState, &journalRows, &otherRows)
	if err != nil || seq != 1 || accepted != seq || applied != seq || runStatus != "running" || inputState != "response_received" ||
		kind != "exclude_ingredient" || value != "猪肉" || code != "ingredients_unverified" || sha != digest ||
		owner != "local-developer" || conversation != sourceConversation || journalRows != 1 || otherRows != 0 {
		t.Fatalf("unexpected durable checkpoint: source=%s/%s/%d accepted=%d applied=%d run=%s input=%s clause=%s/%s/%s catalog=%s journal=%d other=%d err=%v",
			owner, conversation, seq, accepted, applied, runStatus, inputState, kind, value, code, sha, journalRows, otherRows, err)
	}
}

func pendingAckCrashChild(t *testing.T, runtimePath, menuPath, digest string) {
	t.Helper()
	menu, err := catalog.OpenReadOnly(t.Context(), menuPath, digest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = menu.Close() })
	seed, err := runs.Open(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: runtimePath}
	ack := &ackConnector{dsn: u.String() + "?mode=rw&_foreign_keys=on&_busy_timeout=50&_txlock=immediate",
		committed: make(chan string, 1), release: make(chan struct{})}
	db := sql.OpenDB(ack)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER tag_pending_after_insert AFTER INSERT ON v2_catalog_pending_addition
BEGIN SELECT tag_commit(NEW.run_id); END`); err != nil {
		t.Fatal(err)
	}
	model := newModel()
	manager, err := runs.NewManager(t.Context(), db, model, runs.WithCatalog(rt.Config{}, menu, digest))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.CatalogHandler(manager, "test-token"))
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(func() { close(ack.release); manager.Close(); server.Close() })
	f := &fixture{url: server.URL + "/api/v2", client: server.Client(), db: db, manager: manager}
	f.conversation = f.json(t, http.MethodPost, "/conversations", "{}", http.StatusCreated)["id"].(string)
	f.id = f.json(t, http.MethodPost, "/conversations/"+f.conversation+"/runs",
		`{"client_message_id":"req","text":"不要猪肉，推荐一道正餐。"}`, http.StatusAccepted)["run_id"].(string)
	receive(t, model.requests).send(call("hard", "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"exclude_ingredient","value":"猪肉","strength":"hard","quote":"不要猪肉"}]}}`))
	if runID := receive(t, ack.committed); runID != f.id || ack.nativeErr != nil || ack.lost.Load() || model.count.Load() != 1 || ack.successWrites.Load() != 1 {
		t.Fatalf("expected one successful native COMMIT with acknowledgement blocked before any tool receipt: run=%q want=%q err=%v calls=%d writes=%d",
			runID, f.id, ack.nativeErr, model.count.Load(), ack.successWrites.Load())
	}
	pipe := os.NewFile(3, "native-commit-ready")
	if err := json.NewEncoder(pipe).Encode(struct{ Run, Conversation string }{f.id, f.conversation}); err != nil {
		t.Fatal(err)
	}
	if err := pipe.Close(); err != nil {
		t.Fatal(err)
	}
	select {} // Keep the acknowledgement blocked until the parent kills this process.
}
