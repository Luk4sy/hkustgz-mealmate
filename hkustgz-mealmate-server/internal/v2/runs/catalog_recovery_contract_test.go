package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

type catalogRecoveryModel struct {
	calls atomic.Int32
}

func (*catalogRecoveryModel) Info() model.Info { return model.Info{Name: "catalog-recovery"} }
func (m *catalogRecoveryModel) GenerateContent(context.Context, *model.Request) (<-chan *model.Response, error) {
	m.calls.Add(1)
	return nil, errors.New("replay must not call the model")
}

func readDurableCatalogResult(t *testing.T, db *sql.DB, runID string) ([]byte, object) {
	t.Helper()
	var payload []byte
	var digest string
	var version int
	if err := db.QueryRowContext(t.Context(), `
SELECT payload_json,catalog_sha256,schema_version FROM v2_recommendation_result WHERE run_id=?`, runID).
		Scan(&payload, &digest, &version); err != nil {
		t.Fatal(err)
	}
	var fields object
	decodeContractJSON(t, payload, &fields)
	fields["catalog_sha256"] = digest
	fields["schema_version"] = float64(version)
	return payload, fields
}

func requireRecoveredCatalogFields(t *testing.T, label string, fields any, want object) {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var got object
	decodeContractJSON(t, raw, &got)
	for _, key := range []string{"schema_version", "catalog_sha256", "kind", "text", "items", "alternatives"} {
		expected, exists := want[key]
		if !exists || !reflect.DeepEqual(got[key], expected) {
			t.Errorf("%s field %s=%v, want %v from authoritative result", label, key, got[key], expected)
		}
	}
}

func requireRecoveredCatalogSnapshot(t *testing.T, label string, snap Snapshot, messageID string, want object) {
	t.Helper()
	if snap.Status != "completed" || snap.Value != nil || snap.MessageID != messageID || snap.Text != want["text"] {
		t.Fatalf("%s did not read the committed Run: %+v", label, snap)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var fields object
	decodeContractJSON(t, raw, &fields)
	requireRecoveredCatalogFields(t, label, fields["recommendation_result"], want)
}

func TestRecommendationResultRecovery(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	observed := r.observeDish(t)
	got := r.call(t, "finish", finishSelection(t, observed.ID, standardDish))
	requireSuccessfulFinish(t, r, got, "recommend")

	originalPayload, originalResult := readDurableCatalogResult(t, fixture.manager.db, r.worker.id)
	before, err := fixture.manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
	if err != nil {
		t.Fatal(err)
	}
	beforeEvents, err := fixture.manager.Events(t.Context(), r.worker.owner, r.worker.id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.manager.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := fixture.menu.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(fixture.runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	provider := &catalogRecoveryModel{}
	manager, err := NewManager(t.Context(), reopened, provider, rt.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	for _, read := range []struct {
		name string
		run  func() (Snapshot, error)
	}{
		{"Snapshot", func() (Snapshot, error) {
			return manager.Snapshot(t.Context(), r.worker.owner, r.worker.id)
		}},
		{"Locate", func() (Snapshot, error) {
			return manager.Locate(t.Context(), r.worker.owner, r.conversationID, "request-"+r.worker.id)
		}},
		{"Same-client Start", func() (Snapshot, error) {
			return manager.Start(t.Context(), r.worker.owner, r.conversationID, "request-"+r.worker.id, r.inputs[0].Text)
		}},
	} {
		snapshot, err := read.run()
		if err != nil || snapshot.ID != before.ID {
			t.Fatalf("%s did not recover the original Run: %+v, %v", read.name, snapshot, err)
		}
		requireRecoveredCatalogSnapshot(t, read.name, snapshot, before.MessageID, originalResult)
	}
	history, err := manager.History(t.Context(), r.worker.owner, r.conversationID)
	if err != nil || len(history) != 2 || history[1]["id"] != before.MessageID {
		t.Fatalf("history did not recover the original messages: %+v, %v", history, err)
	}
	requireRecoveredCatalogFields(t, "History", history[1]["recommendation_result"], originalResult)
	events, err := manager.Events(t.Context(), r.worker.owner, r.worker.id, 0)
	if err != nil || !reflect.DeepEqual(events, beforeEvents) {
		t.Fatalf("event replay changed after restart: %+v, %v", events, err)
	}
	resultEvent := events[len(events)-2]
	var event object
	decodeContractJSON(t, json.RawMessage(resultEvent.Data), &event)
	if resultEvent.Kind != "result" || event["message_id"] != before.MessageID {
		t.Fatalf("unexpected committed event: %+v", resultEvent)
	}
	requireRecoveredCatalogFields(t, "Events", event, originalResult)
	var rows int
	if err := reopened.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_recommendation_result WHERE run_id=?", r.worker.id).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("replay changed the number of durable results: rows=%d err=%v", rows, err)
	}
	afterPayload, _ := readDurableCatalogResult(t, reopened, r.worker.id)
	if string(afterPayload) != string(originalPayload) || provider.calls.Load() != 0 {
		t.Fatalf("replay changed the result or invoked the provider: calls=%d", provider.calls.Load())
	}
}

func TestRecommendationResultRejectsDuplicateOrOverwrite(t *testing.T) {
	fixture := newCatalogFixture(t)
	r := fixture.newRun(t, "student")
	observed := r.observeDish(t)
	requireSuccessfulFinish(t, r, r.call(t, "finish", finishSelection(t, observed.ID, standardDish)), "recommend")
	db := fixture.manager.db
	before, _ := readDurableCatalogResult(t, db, r.worker.id)

	for _, mutation := range []string{`
INSERT INTO v2_recommendation_result(run_id,schema_version,catalog_sha256,input_rev,proposal_sha256,payload_json)
SELECT run_id,schema_version,catalog_sha256,input_rev,proposal_sha256,payload_json
FROM v2_recommendation_result WHERE run_id=?`, `
UPDATE v2_recommendation_result SET payload_json=json_set(payload_json,'$.text','overwritten') WHERE run_id=?`, `
INSERT OR REPLACE INTO v2_recommendation_result(run_id,schema_version,catalog_sha256,input_rev,proposal_sha256,payload_json)
SELECT run_id,schema_version,catalog_sha256,input_rev,proposal_sha256,json_set(payload_json,'$.text','overwritten')
FROM v2_recommendation_result WHERE run_id=?`} {
		_, err := db.ExecContext(t.Context(), mutation, r.worker.id)
		var sqliteErr sqlite3.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrConstraint {
			t.Errorf("result mutation was not rejected by a SQLite constraint: %v", err)
		}
	}
	after, _ := readDurableCatalogResult(t, db, r.worker.id)
	if string(after) != string(before) {
		t.Fatal("committed result bytes changed")
	}
}
