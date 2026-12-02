package httpapi_test

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const (
	phase21HardText = "不要猪肉，预算最多15元。"
	phase21HardArgs = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,
"clauses":[{"kind":"exclude_ingredient","value":"猪肉","strength":"hard","quote":"不要猪肉"}],
"budget":{"op":"lte","amount_fen":1500,"quote":"预算最多15元"}}}`
	phase21NewSearch = `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`
)

func startPhase21(t *testing.T, f *fixture, clientID, text string) string {
	t.Helper()
	wire := fmt.Sprintf(`{"client_message_id":%q,"text":%q}`, clientID, text)
	f.id = f.json(t, "POST", "/conversations/"+f.conversation+"/runs", wire, 202)["run_id"].(string)
	return f.id
}

func requirePhase21Blocked(t *testing.T, receipt object) {
	t.Helper()
	if receipt["status"] != "not_executed" || receipt["code"] != "ingredients_unverified" || receipt["obs_id"] != nil {
		t.Fatalf("expected accepted hard condition without query evidence: %v", receipt)
	}
}

func requirePhase21Journal(t *testing.T, observer *sql.DB, id, conversation, digest string) {
	t.Helper()
	var gotOwner, gotConversation, gotDigest, kind, value, code, source string
	var rev, accepted, applied, count int
	err := observer.QueryRowContext(t.Context(), `
SELECT c.owner,c.id,p.catalog_sha256,p.kind,p.value,p.code,i.text,i.seq,r.accepted_rev,r.applied_rev,
       (SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=p.run_id)
FROM v2_catalog_pending_addition p JOIN v2_run r ON r.id=p.run_id
JOIN v2_conversation c ON c.id=r.conversation
JOIN v2_input i ON i.run_id=r.id AND i.seq=p.input_seq
WHERE p.run_id=?`, id).Scan(&gotOwner, &gotConversation, &gotDigest, &kind, &value, &code, &source, &rev, &accepted, &applied, &count)
	if err != nil || gotOwner != "local-developer" || gotConversation != conversation || gotDigest != digest ||
		kind != "exclude_ingredient" || value != "猪肉" || code != "ingredients_unverified" || source != phase21HardText ||
		rev != 1 || accepted < rev || applied < rev || count != 1 {
		t.Fatalf("pending checkpoint provenance mismatch: owner=%q conv=%q digest=%q kind=%q value=%q code=%q source=%q input=%d accepted=%d applied=%d count=%d err=%v",
			gotOwner, gotConversation, gotDigest, kind, value, code, source, rev, accepted, applied, count, err)
	}
}

func requirePhase21NoChanges(t *testing.T, observer *sql.DB, id string) {
	t.Helper()
	var audits, observations, states, results int
	err := observer.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?1),
       (SELECT count(*) FROM v2_catalog_observation WHERE run_id=?1),
       (SELECT count(*) FROM v2_constraint_state WHERE run_id=?1),
       (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?1)`, id).Scan(&audits, &observations, &states, &results)
	if err != nil || audits != 0 || observations != 0 || states != 0 || results != 0 {
		t.Fatalf("checkpoint altered task or publication state: audits=%d observations=%d states=%d results=%d err=%v", audits, observations, states, results, err)
	}
}

func TestCatalogPendingCheckpointSurvivesLostCommitAckAndReplay(t *testing.T) {
	menu, digest := catalogForRESTTest(t)
	provider := newModel()
	f, observer, ack, release := setupAck(t, provider, runs.WithCatalog(rt.Config{}, menu, digest),
		"CREATE TRIGGER tag_pending AFTER INSERT ON v2_catalog_pending_addition BEGIN SELECT tag_commit(NEW.run_id); END;")
	defer release()
	id := startPhase21(t, f, "req", phase21HardText)
	proposal := call("hard", "search_dishes", phase21HardArgs)
	receive(t, provider.requests).send(proposal)

	if got := receive(t, ack.committed); got != id || ack.nativeErr != nil {
		t.Fatalf("expected native SQLite COMMIT before withheld ack, run=%q err=%v", got, ack.nativeErr)
	}
	requirePhase21Journal(t, observer, id, f.conversation, digest)
	requirePhase21NoChanges(t, observer, id)
	t.Log("a separate read-only SQLite connection verified the intact source-bound checkpoint before the driver returned")
	release()
	next := awaitPhase21Readback(t, provider, observer, id)
	first := next.obs(t, "hard")
	requirePhase21Blocked(t, first)
	next.send(proposal)
	next = receive(t, provider.requests)
	if replay := next.obs(t, "hard"); !ack.lost.Load() || !reflect.DeepEqual(replay, first) {
		t.Fatalf("committed prefix did not survive the discarded ack and same Call ID replay: %v", replay)
	}
	next.send(call("hard-again", "search_dishes", phase21HardArgs))
	next = receive(t, provider.requests)
	requirePhase21Blocked(t, next.obs(t, "hard-again"))
	replayedID := startPhase21(t, f, "req", phase21HardText)
	if replayedID != id {
		t.Fatalf("duplicate request admitted a new Run: %q", replayedID)
	}
	requirePhase21Journal(t, observer, id, f.conversation, digest)
	requirePhase21NoChanges(t, observer, id)
	if ack.successWrites.Load() != 1 {
		t.Fatalf("replay retriggered the native checkpoint write %d times", ack.successWrites.Load())
	}
	f.json(t, "POST", "/runs/"+id+"/cancel", "{}", 200)
	f.end(t, "cancelled")

	var checkpointRows, pendingClauses, capRows, audits, observations int
	err := observer.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=?1),
       (SELECT count(*) FROM v2_constraint_state s, json_each(s.state_json,'$.pending_intent') p
        WHERE s.run_id=?1 AND s.version=1 AND json_extract(p.value,'$.run_id')=?1 AND json_extract(p.value,'$.source_input_seq')=1),
       (SELECT count(*) FROM v2_constraint_state WHERE run_id=?1 AND json_extract(state_json,'$.max_price_fen') IS NOT NULL),
       (SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?1),
       (SELECT count(*) FROM v2_catalog_observation WHERE run_id=?1)`, id).Scan(&checkpointRows, &pendingClauses, &capRows, &audits, &observations)
	if err != nil || checkpointRows != 0 || pendingClauses != 1 || capRows != 0 || audits != 0 || observations != 0 {
		t.Fatalf("terminal promotion was not exactly once: checkpoint=%d pending=%d budget=%d audits=%d obs=%d err=%v",
			checkpointRows, pendingClauses, capRows, audits, observations, err)
	}
	t.Log("same Call ID, fresh Call ID, and client request replay kept one checkpoint, zero budget changes and zero observations")
}

func TestCatalogPendingReleaseCommitAckBoundary(t *testing.T) {
	for _, tc := range []struct {
		label   string
		commits bool
	}{
		{"committed_release_lost_ack", true},
		{"rolled_back_release", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			menu, digest := catalogForRESTTest(t)
			config := runs.WithCatalog(rt.Config{}, menu, digest)
			provider := newModel()
			trigger := "CREATE TRIGGER tag_release AFTER INSERT ON v2_recommendation_result BEGIN SELECT tag_commit(NEW.run_id); END;"
			if !tc.commits {
				trigger += rejectCommit("v2_recommendation_result")
			}
			f, observer, ack, release := setupAck(t, provider, config, trigger)
			defer release()
			id := startPhase21(t, f, "req", phase21HardText)
			receive(t, provider.requests).send(call("hard", "search_dishes", phase21HardArgs))
			correction := receive(t, provider.requests)
			requirePhase21Blocked(t, correction.obs(t, "hard"))
			requirePhase21Journal(t, observer, id, f.conversation, digest)

			f.json(t, "POST", "/runs/"+id+"/inputs", `{"client_input_id":"release","text":"取消不吃猪肉的限制，继续推荐。"}`, 202)
			correction.send(call("stale-finish", "finish", `{"kind":"chat","locale":"zh-CN"}`))
			search := receive(t, provider.requests)
			if stale := search.obs(t, "stale-finish"); stale["code"] != "input_changed" {
				t.Fatalf("earlier revision was not refused: %v", stale)
			}
			search.send(call("released-search", "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":2,"clauses":[{"kind":"release","value":"exclude_ingredient:猪肉","strength":"hard","quote":"取消不吃猪肉的限制"}]}}`))
			finishRequest := receive(t, provider.requests)
			obs := finishRequest.obs(t, "released-search")
			if obs["status"] != "ok" || obs["obs_id"] == nil || obs["input_rev"] != 2.0 {
				t.Fatalf("no eligible revision-two observation: %v", obs)
			}
			requirePhase21Journal(t, observer, id, f.conversation, digest)
			finishRequest.send(call("commit-release", "finish", fmt.Sprintf(`{"kind":"recommend","locale":"zh-CN","refs":[{"obs_id":%q,"entity_ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1"}}]}`, obs["obs_id"])))
			if got := receive(t, ack.committed); got != id || (ack.nativeErr == nil) != tc.commits {
				t.Fatalf("unexpected native SQLite release status at barrier: run=%q err=%v", got, ack.nativeErr)
			}
			var journal, results, published, audits int
			err := observer.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_catalog_pending_addition WHERE run_id=?1),
       (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?1),
       (SELECT count(*) FROM v2_event WHERE run_id=?1 AND kind='result'),
       (SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?1)`, id).Scan(&journal, &results, &published, &audits)
			if err != nil || audits != 0 || tc.commits && (journal != 0 || results != 1 || published != 1) ||
				!tc.commits && (journal != 1 || results != 0 || published != 0) {
				t.Fatalf("release disagreed with native commit: journal=%d results=%d events=%d audits=%d err=%v", journal, results, published, audits, err)
			}
			t.Logf("before the driver returned, independent SQLite readback saw journal=%d result=%d published=%d audit=%d", journal, results, published, audits)
			release()
			terminal := "failed"
			if tc.commits {
				terminal = "completed"
			}
			f.end(t, terminal)

			reopened, restartedProvider := reopenPhase21(t, f, observer, config)
			var durablePending, durableResult int
			err = observer.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_constraint_state s, json_each(s.state_json,'$.pending_intent') p
        WHERE s.run_id=?1 AND json_extract(p.value,'$.kind')='exclude_ingredient'
          AND json_extract(p.value,'$.value')='猪肉' AND json_extract(p.value,'$.source_input_seq')=1),
       (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?1 AND input_rev=2)`, id).Scan(&durablePending, &durableResult)
			if err != nil || tc.commits && (durablePending != 0 || durableResult != 1) ||
				!tc.commits && (durablePending != 1 || durableResult != 0) {
				t.Fatalf("reopened SQLite diverged from the commit outcome: pending=%d result=%d err=%v", durablePending, durableResult, err)
			}
			newRun := startPhase21(t, reopened, "after-reopen", "继续推荐一道正餐。")
			receive(t, restartedProvider.requests).send(call("search-after-reopen", "search_dishes", phase21NewSearch))
			got := receive(t, restartedProvider.requests).obs(t, "search-after-reopen")
			if tc.commits {
				if got["status"] != "ok" || got["obs_id"] == nil {
					t.Fatalf("committed release did not survive restart: %v", got)
				}
			} else {
				requirePhase21Blocked(t, got)
				requirePhase21NoChanges(t, observer, newRun)
			}
		})
	}
}

// Report a terminal failure immediately if disabling readback makes the
// committed checkpoint unrecoverable to the live SDK invocation.
func awaitPhase21Readback(t *testing.T, provider *controlled, observer *sql.DB, id string) request {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		select {
		case next := <-provider.requests:
			return next
		case <-tick.C:
			var status, code string
			if err := observer.QueryRowContext(t.Context(), "SELECT status,error_code FROM v2_run WHERE id=?", id).Scan(&status, &code); err != nil {
				t.Fatal(err)
			}
			if status != "running" {
				t.Fatalf("native COMMIT was durable but Runtime settled before recovering the tool receipt: %s/%s", status, code)
			}
		case <-timer.C:
			t.Fatal("durable checkpoint could not be read back")
		}
	}
}

func reopenPhase21(t *testing.T, old *fixture, observer *sql.DB, config rt.Config) (*fixture, *controlled) {
	t.Helper()
	var seq int
	var name, path string
	if err := observer.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &name, &path); err != nil || name != "main" || path == "" {
		t.Fatalf("resolve committed SQLite path: name=%q path=%q err=%v", name, path, err)
	}
	old.manager.Close()
	if err := old.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := runs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	provider := newModel()
	manager, err := runs.NewManager(t.Context(), db, provider, config)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.DevelopmentHandler(manager, "test-token"))
	t.Cleanup(func() { manager.Close(); server.Close(); db.Close() })
	return &fixture{url: server.URL + "/api/v2", client: server.Client(), db: db, manager: manager, conversation: old.conversation}, provider
}
