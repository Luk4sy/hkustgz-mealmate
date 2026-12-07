package runs

import (
	"bytes"
	"fmt"
	"testing"
)

func TestCatalogFinishRejectsInvalidTopLevelFields(t *testing.T) {
	const dialogue = `"dialogue":{"code":"budget_base_missing","source_input_seq":1}`
	for _, tc := range []struct{ name, fields string }{
		{"duplicate_issue_then_null", `"issue":{"obs_id":"unused","code":"price_unknown"},"issue":null,` + dialogue},
		{"duplicate_refs_then_empty", `"refs":[{"obs_id":"unused"}],"refs":[],` + dialogue},
		{"noncanonical_dialogue_key", `"DIALOGUE":{"code":"budget_base_missing","source_input_seq":1}`},
		{"escaped_duplicate_issue", `"issue":{"obs_id":"unused","code":"price_unknown"},"\u0069ssue":null,` + dialogue},
		{"issue_null_with_dialogue", `"issue":null,` + dialogue},
		{"null_refs_with_dialogue", `"refs":null,` + dialogue},
		{"null_alternatives_with_dialogue", `"alternative_refs":null,` + dialogue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newCatalogFixture(t).newRun(t, "student")
			receipt := run.call(t, "finish", `{"kind":"clarify","locale":"zh-CN",`+tc.fields+"}")
			expectStatus(t, receipt, "not_executed", "invalid_arguments")
			expectObservationCount(t, run, 0)
			requireNoPublication(t, run)

			var stateWrites int
			err := run.fixture.manager.db.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_constraint_state WHERE run_id=?)
     + (SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?)`,
				run.worker.id, run.worker.id).Scan(&stateWrites)
			if err != nil || stateWrites != 0 {
				t.Fatalf("malformed finish changed constraint state: writes=%d err=%v", stateWrites, err)
			}
			t.Logf("rejected before publication: %s/%s, no Observation, result, or state write", receipt.Status, receipt.Code)
		})
	}
}

func TestCatalogFinishDialogueAllowsEmptyRefs(t *testing.T) {
	run := newCatalogFixture(t).newRun(t, "student")
	receipt := run.call(t, "finish", `{"kind":"clarify","locale":"zh-CN","refs":[],"alternative_refs":[],"dialogue":{"code":"budget_base_missing","source_input_seq":1}}`)
	requireSuccessfulFinish(t, run, receipt, "clarify")
	expectObservationCount(t, run, 0)
}

func TestCatalogFinishLegacyIssueDigestAndReplay(t *testing.T) {
	const legacySHA = "7104865747bf07b8607880d2ba63f6dde6555b67ca75603672781af4dd0acce2"
	const legacyNullRefs = `{"kind":"clarify","locale":"zh-CN","refs":null,"alternative_refs":null,"issue":{"obs_id":%q,"code":"price_unknown"}}`
	proposal, err := parseCatalogFinish([]byte(fmt.Sprintf(legacyNullRefs, "diagnostic-1")))
	if err != nil {
		t.Fatal(err)
	}
	if digest, err := catalogJSONDigest(proposal); err != nil || digest != legacySHA {
		t.Fatalf("legacy proposal digest changed: %q, %v", digest, err)
	}

	run := newCatalogFixture(t).newRun(t, "student")
	gap := run.call(t, "search_dishes", unclearPriceQuery)
	expectStatus(t, gap, "insufficient_evidence", "")
	expectWarnings(t, gap, "price_unknown")
	call := run.proposal(t, "finish", fmt.Sprintf(legacyNullRefs, gap.ID))
	first, err := run.execute(t, call)
	if err != nil {
		t.Fatal(err)
	}
	requireSuccessfulFinish(t, run, first, "clarify")
	replayed, err := run.execute(t, call)
	if err != nil || !bytes.Equal(first.raw, replayed.raw) {
		t.Fatalf("legacy issue replay changed the receipt: %s, %v", replayed.raw, err)
	}
	requireSuccessfulFinish(t, run, replayed, "clarify")
	expectObservationCount(t, run, 1)
}
