package httpapi_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

func catalogForRESTTest(t *testing.T) (*sql.DB, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "menu.sqlite")
	raw, err := os.ReadFile("../../../../pipeline/v2_catalog.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(t.Context(), string(raw)+`
PRAGMA application_id=1296909106;
PRAGMA user_version=1;
INSERT INTO restaurant(id,code,name) VALUES ('r1','r1','测试餐厅');
INSERT INTO food(id,code,name,restaurant_id,review_hold,meal_role,review_status)
 VALUES ('f1','f1','鸡肉饭','r1',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
 VALUES ('v1','f1','标准份',0,1200,'listed');
INSERT INTO seed_manifest VALUES (1,1,printf('%064d',0),printf('%064d',0),printf('%064d',0),printf('%064d',0),printf('%064d',0),
 '{"restaurants":1,"foods":1,"variants":1,"review_hold":0}','{"restaurants":1,"foods":1,"variants":1,"review_hold":0}');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	reader, err := catalog.OpenReadOnly(t.Context(), p, digest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader, digest
}

func TestCatalogFinishReadsOriginalRunAfterCommitAckFailure(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("native_failure_%t", failed), func(t *testing.T) {
			db, digest := catalogForRESTTest(t)
			model := newModel()
			trigger := "CREATE TRIGGER tag_catalog_publish AFTER INSERT ON v2_recommendation_result BEGIN SELECT tag_commit(NEW.run_id); END;"
			if failed {
				trigger += rejectCommit("v2_recommendation_result")
			}
			f, observer, ack, release := setupAck(t, model, runs.WithCatalog(rt.Config{}, db, digest), trigger)
			defer release()
			f.start(t)
			receive(t, model.requests).send(call("lookup", "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend","source_input_seq":1,"clauses":[]}}`))
			final := receive(t, model.requests)
			observation := final.obs(t, "lookup")
			final.send(call("commit", "finish", fmt.Sprintf(`{"kind":"recommend","refs":[{"obs_id":%q,
 "entity_ref":{"restaurant_id":"r1","food_id":"f1","variant_id":"v1"}}],"locale":"zh-CN"}`, observation["obs_id"])))
			if incoming := receive(t, ack.committed); incoming != f.id {
				t.Fatalf("native COMMIT targeted %q instead of %q", incoming, f.id)
			}
			var count int
			if err := observer.QueryRow("SELECT count(*) FROM v2_recommendation_result WHERE run_id=?", f.id).Scan(&count); err != nil {
				t.Fatal(err)
			}
			expectStatus, expectRows := "completed", 1
			if failed {
				expectStatus, expectRows = "failed", 0
			}
			if count != expectRows || (ack.nativeErr != nil) != failed {
				t.Fatalf("native result was rows=%d commit error=%v", count, ack.nativeErr)
			}
			release()
			snapshot := f.end(t, expectStatus)
			if ack.successWrites.Load() != 1 || snapshot["model_calls"] != float64(2) {
				t.Fatalf("finish reexecuted or summarized: attempts=%d snapshot=%v", ack.successWrites.Load(), snapshot)
			}
			again := f.json(t, "POST", "/conversations/"+f.conversation+"/runs", `{"client_message_id":"req","text":"calculate"}`, 202)
			if again["run_id"] != f.id || again["status"] != expectStatus {
				t.Fatalf("original Run replay changed: %+v", again)
			}
		})
	}
}
