package main

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

const phase2PorkInput = "不要猪肉，推荐一道正餐。"

func phase2PorkSearch(t *testing.T) string {
	t.Helper()
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	return slice3Encode(t, remediationSearch(intent, nil))
}

func TestSlice3Phase2PendingCheckpointWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name, fault string
	}{
		{"insert", `CREATE TRIGGER reject_checkpoint BEFORE INSERT ON v2_catalog_pending_addition
BEGIN SELECT RAISE(ABORT, 'checkpoint insert failed'); END;`},
		{"commit", `CREATE TABLE test_checkpoint_parent (id INTEGER PRIMARY KEY);
CREATE TABLE test_checkpoint_child (id INTEGER REFERENCES test_checkpoint_parent(id) DEFERRABLE INITIALLY DEFERRED);
CREATE TRIGGER reject_checkpoint AFTER INSERT ON v2_catalog_pending_addition
BEGIN INSERT INTO test_checkpoint_child VALUES(1); END;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			run := f.start(t, conversation, "checkpoint-fault", phase2PorkInput)
			run.rawCatalog = true
			db := f.service.runtimeDB
			if _, err := db.ExecContext(t.Context(), tc.fault); err != nil {
				t.Fatal(err)
			}
			run.send("search_dishes", phase2PorkSearch(t))
			stream := string(catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200))
			snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
			if snapshot["status"] != "failed" || strings.Contains(stream, "event: result\n") || !strings.Contains(stream, "event: done\n") {
				t.Fatalf("checkpoint fault must fail without publication, state=%v events=%s", snapshot, stream)
			}
			remediationRequireNoEvidence(t, run)
			var checkpoints int
			if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=?", run.id).Scan(&checkpoints); err != nil || checkpoints != 0 {
				t.Fatalf("checkpoint fault left durable rows, count=%d err=%v", checkpoints, err)
			}

			next := f.start(t, conversation, "checkpoint-retry", phase2PorkInput)
			next.rawCatalog = true
			if _, err := db.ExecContext(t.Context(), "DROP TRIGGER reject_checkpoint"); err != nil {
				t.Fatal(err)
			}
			other := next.tool("search_dishes", phase2PorkSearch(t))
			requireSlice3Receipt(t, "the new request can accept the hard condition after rollback", other, "not_executed", "ingredients_unverified")
			publishPreferenceQuestion(t, next, "ingredients_unverified", "zh-CN", "食材")
		})
	}
}

func TestSlice3Phase2PendingCheckpointReplayAndIsolation(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	run := f.start(t, conversation, "durable-hard", phase2PorkInput)
	run.rawCatalog = true
	args := phase2PorkSearch(t)

	// Snapshot reads on a separate goroutine overlap SDK/SQLite writes.
	readStarted := make(chan struct{})
	readDone := make(chan error, 1)
	stop := make(chan struct{})
	stopped := false
	defer func() {
		if !stopped {
			close(stop)
			<-readDone
		}
	}()
	go func() {
		close(readStarted)
		for {
			select {
			case <-stop:
				readDone <- nil
				return
			default:
			}
			snapshot, err := f.service.manager.Snapshot(t.Context(), "local-developer", run.id)
			if err != nil || snapshot.Conversation != conversation || snapshot.Recommendation != nil {
				readDone <- fmt.Errorf("overlapping Snapshot diverged: %+v, %w", snapshot, err)
				return
			}
		}
	}()
	<-readStarted

	callID := run.send("search_dishes", args)
	run.next = nextCatalogRequest(t, f.provider)
	first := run.next.toolReceipt(t, callID)
	got := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, first)))
	requireSlice3Receipt(t, "accept the typed clause without executing a query", got, "not_executed", "ingredients_unverified")
	run.next.answer(t, callID, "search_dishes", args)
	run.calls++
	run.next = nextCatalogRequest(t, f.provider)
	var copies []map[string]any
	for _, message := range run.next.Request.Messages {
		if message.Role == model.RoleTool && message.ToolID == callID {
			copies = append(copies, slice3Decode[map[string]any](t, []byte(message.Content)))
		}
	}
	if len(copies) != 2 || !reflect.DeepEqual(first, copies[1]) {
		t.Fatalf("same Call ID did not replay the first receipt, got %v", copies)
	}
	again := run.tool("search_dishes", args)
	requireSlice3Receipt(t, "a new Call ID can repeat the same clause", again, "not_executed", "ingredients_unverified")
	replay := catalogIntegrationJSON(t, f.server, "POST", "/api/v2/conversations/"+conversation+"/runs",
		slice3Encode(t, map[string]string{"client_message_id": run.clientID, "text": phase2PorkInput}), 202)
	if replay["run_id"] != run.id {
		t.Fatalf("duplicate request admitted a different Run: %v", replay)
	}
	close(stop)
	stopped = true
	if err := <-readDone; err != nil {
		t.Fatal(err)
	}

	var count, seq int
	var owner, conv string
	err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT count(*),min(p.input_seq),min(c.owner),min(c.id)
FROM v2_catalog_pending_addition p JOIN v2_run r ON r.id=p.run_id
JOIN v2_conversation c ON c.id=r.conversation
WHERE p.run_id=? AND p.kind='exclude_ingredient' AND p.value='猪肉'`, run.id).Scan(&count, &seq, &owner, &conv)
	if err != nil || count != 1 || owner != "local-developer" || conv != conversation || seq != 1 {
		t.Fatalf("checkpoint was not unique to the original source, count=%d seq=%d owner=%q conversation=%q err=%v", count, seq, owner, conv, err)
	}
	remediationRequireNoEvidence(t, run)
	if _, err := f.service.manager.Snapshot(t.Context(), "other-owner", run.id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other owner could read the source Run: %v", err)
	}
	if _, err := f.service.manager.Start(t.Context(), "other-owner", conversation, "steal", "继续推荐"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other owner could start a Run in the source conversation: %v", err)
	}
	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/cancel", "{}", 200)
	catalogIntegrationRequest(t, f.server, "GET", run.path()+"/events", "", 200)

	other := f.start(t, f.conversation(t), "other-conversation", "推荐一道正餐。")
	other.rawCatalog = true
	discovered := other.tool("search_dishes", slice3Encode(t, remediationSearch(remediationIntent{Kind: "recommend", Seq: 1}, nil)))
	requireSlice3Receipt(t, "another conversation must have no leaked restriction", discovered, "ok", "")
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, other.finish("recommend", "zh-CN", slice3Select(discovered, ref)), "recommend", ref, 1000)
}
