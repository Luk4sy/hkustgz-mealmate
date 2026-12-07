package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func replaySlice3IntentObservation(t *testing.T, run *slice3Run, callID, args string, first slice3Receipt) {
	t.Helper()
	run.next.answer(t, callID, "search_dishes", args)
	run.calls++
	run.next = nextCatalogRequest(t, run.fixture.provider)
	var seen []slice3Receipt
	for _, message := range run.next.Request.Messages {
		if message.Role == model.RoleTool && message.ToolID == callID {
			seen = append(seen, slice3Decode[slice3Receipt](t, []byte(message.Content)))
		}
	}
	if len(seen) != 2 || !reflect.DeepEqual(seen[0], seen[1]) || seen[1].ID != first.ID {
		t.Fatalf("same SDK Call ID must return the original Observation: first=%+v repeated=%+v", first, seen)
	}
}

func TestSlice3RemediationReviewObservationWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name, fault string
	}{
		{"insert", `CREATE TRIGGER reject_test_observation BEFORE INSERT ON v2_catalog_observation
BEGIN SELECT RAISE(ABORT, 'test observation insert failed'); END;`},
		{"commit", `CREATE TABLE test_observation_parent (id INTEGER PRIMARY KEY);
CREATE TABLE test_observation_child (id INTEGER REFERENCES test_observation_parent(id) DEFERRABLE INITIALLY DEFERRED);
CREATE TRIGGER reject_test_observation AFTER INSERT ON v2_catalog_observation
BEGIN INSERT INTO test_observation_child VALUES(1); END;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), "write-failure", "请推荐沙县小吃15元以内的正餐。")
			if _, err := f.service.runtimeDB.ExecContext(t.Context(), tc.fault); err != nil {
				t.Fatal(err)
			}
			run.rawCatalog = true
			declaration := remediationIntent{
				Kind: "recommend", Seq: 1,
				Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
				Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
			}
			run.send("search_dishes", slice3Encode(t, remediationSearch(declaration, nil)))
			events := string(catalogIntegrationRequest(t, f.server, http.MethodGet, run.path()+"/events", "", http.StatusOK))
			terminal := catalogIntegrationJSON(t, f.server, http.MethodGet, run.path(), "", http.StatusOK)
			if terminal["status"] != "failed" || terminal["model_calls"] != float64(1) ||
				!strings.Contains(events, `"status":"failed"`) || strings.Contains(events, "event: result") {
				t.Fatalf("expected the write fault to settle without a published result: state=%v events=%s", terminal, events)
			}
			remediationRequireNoEvidence(t, run)
		})
	}
}
