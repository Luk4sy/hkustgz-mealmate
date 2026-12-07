package runs

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// The two fixtures use the checked-in Catalog DDL and the actual Runtime
// initializer. Only the seed data and accepted user inputs are synthetic.
type catalogFixture struct {
	manager     *Manager
	menu        *sql.DB
	digest      string
	sourcePath  string
	runtimePath string
}

func newCatalogFixture(t *testing.T, seed ...func(*sql.DB)) *catalogFixture {
	t.Helper()
	menu, digest, source := openContractCatalog(t, "北面馆", seed...)
	path := filepath.Join(t.TempDir(), "runtime.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &catalogFixture{
		menu: menu, digest: digest, sourcePath: source, runtimePath: path,
		manager: &Manager{db: db, config: rt.Config{ModelLimit: 64, ToolLimit: 64}.Defaults()},
	}
	t.Cleanup(func() { _ = f.manager.db.Close() })
	return f
}

func openContractCatalog(t *testing.T, name string, seed ...func(*sql.DB)) (*sql.DB, string, string) {
	t.Helper()
	schema, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "pipeline", "v2_catalog.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_foreign_keys=on"}
	writer, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	sqlExec(t, writer, string(schema))
	sqlExec(t, writer, `
PRAGMA application_id=1296909106;
PRAGMA user_version=1;
INSERT INTO restaurant(id,code,name,location,hours_json,active) VALUES
 ('r1','r1','北面馆','东区一楼','[{"weekdays":[1],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]',1),
 ('r2','r2','北面馆',NULL,'[]',1),
 ('r3','r3','空馆',NULL,'[]',1),
 ('r9','r9','停用馆',NULL,'[]',0);
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,meal_role,item_type,serving_scope,review_status,active) VALUES
 ('f1','f1','r1','牛肉饭','盖饭',0,'main_meal',NULL,'unknown','confirmed',1),
 ('f2','f2','r2','牛肉饭','盖饭',0,'main_meal','standalone','unknown','confirmed',1),
 ('fv','fv','r1','鸡肉粉','粉',0,'main_meal','standalone','single_person','confirmed',1),
 ('fa','fa','r1','加料',NULL,0,'main_meal','add_on','unknown','confirmed',1),
 ('fc','fc','r1','双人套餐','套餐',0,'main_meal','combo','multi_person','confirmed',1),
 ('fs','fs','r1','米饭','主食',0,'staple','standalone','unknown','confirmed',1),
 ('fp','fp','r1','待确认','测试',0,NULL,NULL,'unknown','pending',1),
 ('fh','fh','r1','挂审饭','盖饭',1,'main_meal',NULL,'unknown','confirmed',1),
 ('fi','fi','r1','停用饭','盖饭',0,'main_meal',NULL,'unknown','confirmed',0),
 ('fr','fr','r9','闭店饭','盖饭',0,'main_meal',NULL,'unknown','confirmed',1);
UPDATE food SET aliases_json='["BEEF BOWL","牛肉盖饭"]',collector_notes='internal-note-only',
 sources_json='[{"source_id":"menu-row-7","sheet":"Menu","row":7}]' WHERE id='f1';
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis,active) VALUES
 ('v1-disabled','f1','旧规格',0,1200,'listed',0),
 ('v1','f1','标准份',1,1500,'listed',1),
 ('v1-large','f1','大份',2,1501,'listed',1),
 ('v1-free','f1','零价',3,0,'listed',1),
 ('v2','f2','参考价',0,800,'reference',1),
 ('v2-start','f2','起价',1,800,'starting_at',1),
 ('v2-unknown','f2',NULL,2,NULL,NULL,1),
 ('vv','fv','标准份',0,1800,'listed',1),
 ('va','fa',NULL,0,100,'listed',1),
 ('vc','fc',NULL,0,1200,'listed',1),
 ('vs','fs',NULL,0,200,'listed',1),
 ('vp','fp',NULL,0,1100,'listed',1),
 ('vh','fh',NULL,0,100,'listed',1),
 ('vi','fi',NULL,0,100,'listed',1),
 ('vr','fr',NULL,0,100,'listed',1);
`)
	sqlExec(t, writer, "UPDATE restaurant SET name=? WHERE id='r1'", name)
	for _, addRows := range seed {
		addRows(writer)
	}
	var counts string
	if err := writer.QueryRowContext(t.Context(), `
SELECT json_object('restaurants',(SELECT count(*) FROM restaurant),
                   'foods',(SELECT count(*) FROM food),
                   'variants',(SELECT count(*) FROM food_variants),
                   'review_hold',(SELECT count(*) FROM food WHERE review_hold=1))`).Scan(&counts); err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 64)
	sqlExec(t, writer, "INSERT INTO seed_manifest VALUES(1,1,?1,?1,?1,?1,?1,?2,?2)", zero, counts)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	digest := fixtureCatalogSHA(t, path)
	db, err := catalog.OpenReadOnly(t.Context(), path, digest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, digest, path
}

func fixtureCatalogSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sqlExec(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatalf("fixture SQL failed: %v", err)
	}
}

type catalogTestRun struct {
	fixture        *catalogFixture
	worker         *live
	conversationID string
	inputs         []rt.Input
}

func (f *catalogFixture) newRun(t *testing.T, owner string) *catalogTestRun {
	t.Helper()
	conversation, err := f.manager.Conversation(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return f.newRunInConversation(t, owner, conversation)
}

func (f *catalogFixture) newRunInConversation(t *testing.T, owner, conversation string) *catalogTestRun {
	t.Helper()
	r := &catalogTestRun{
		fixture: f, conversationID: conversation,
		worker: &live{m: f.manager, id: id(), owner: owner},
	}
	sqlExec(t, f.manager.db, "INSERT INTO v2_run(id,conversation,client_id,status) VALUES(?,?,?, 'running')",
		r.worker.id, conversation, "request-"+r.worker.id)
	r.acceptInput(t)
	return r
}

func (r *catalogTestRun) acceptInput(t *testing.T) {
	t.Helper()
	seq := len(r.inputs) + 1
	input := rt.Input{Seq: seq, Ticket: id(), Text: fmt.Sprintf("fixture input %d", seq)}
	db := r.fixture.manager.db
	sqlExec(t, db, "INSERT INTO v2_input(run_id,seq,client_id,ticket,text,state) VALUES(?, ?, ?, ?, ?, 'queued')",
		r.worker.id, seq, fmt.Sprintf("input-%d", seq), input.Ticket, input.Text)
	sqlExec(t, db, "UPDATE v2_run SET accepted_rev=? WHERE id=?", seq, r.worker.id)
	r.inputs = append(r.inputs, input)
}

func (r *catalogTestRun) proposal(t *testing.T, name, args string) catalogToolCall {
	t.Helper()
	step, err := r.worker.BeginModel(t.Context(), r.inputs, "invocation-"+r.worker.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.worker.ResponseReceived(t.Context(), step); err != nil {
		t.Fatal(err)
	}
	call := catalogToolCall{Step: step, ID: id(), Name: name, Args: json.RawMessage(args)}
	if _, err := r.worker.RecordCalls(t.Context(), step, []model.ToolCall{{
		ID: call.ID, Function: model.FunctionDefinitionParam{Name: name, Arguments: call.Args},
	}}); err != nil {
		t.Fatal(err)
	}
	return call
}

type catalogWireReceipt struct {
	Status     string          `json:"status"`
	Code       string          `json:"code"`
	ID         string          `json:"obs_id"`
	InputRev   int             `json:"input_rev"`
	Data       json.RawMessage `json:"data"`
	Warnings   []string        `json:"warnings"`
	NextCursor *string         `json:"next_cursor"`
	raw        json.RawMessage
}

func (r *catalogTestRun) execute(t *testing.T, call catalogToolCall) (catalogWireReceipt, error) {
	t.Helper()
	got, err := r.worker.executeCatalogTool(t.Context(), r.fixture.menu, r.fixture.digest, call)

	if err != nil {
		return catalogWireReceipt{}, err
	}
	var receipt catalogWireReceipt
	decodeContractJSON(t, got, &receipt)
	receipt.raw = got
	var fields map[string]json.RawMessage
	decodeContractJSON(t, got, &fields)
	for _, key := range []string{"status", "input_rev", "data", "warnings", "next_cursor"} {
		if _, exists := fields[key]; !exists {
			t.Errorf("%s receipt is missing %q: %s", call.Name, key, got)
		}
	}
	if receipt.InputRev != call.Step.Rev {
		t.Errorf("%s receipt used revision %d, want %d", call.Name, receipt.InputRev, call.Step.Rev)
	}
	if receipt.Warnings == nil || !strings.HasPrefix(strings.TrimSpace(string(receipt.Data)), "{") {
		t.Errorf("%s receipt needs warnings[] and object data: %s", call.Name, got)
	}
	if _, exists := fields["value"]; exists {
		t.Errorf("%s receipt leaked Calculator value: %s", call.Name, got)
	}
	if _, exists := fields["obs_id"]; receipt.Status == "not_executed" && exists {
		t.Errorf("rejected %s call exposed an Observation ID: %s", call.Name, got)
	}
	return receipt, nil
}

func (r *catalogTestRun) call(t *testing.T, name, args string) catalogWireReceipt {
	t.Helper()
	got, err := r.execute(t, r.proposal(t, name, args))
	if err != nil {
		t.Fatalf("%s failed: %v", name, err)
	}
	return got
}

func decodeContractJSON(t *testing.T, raw json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
}

func expectStatus(t *testing.T, got catalogWireReceipt, status, code string) {
	t.Helper()
	if got.Status != status || (code != "" && got.Code != code) {
		t.Fatalf("receipt is %s, want status %q and code %q", got.raw, status, code)
	}
}

func expectWarnings(t *testing.T, got catalogWireReceipt, warnings ...string) {
	t.Helper()
	for _, warning := range warnings {
		if !slices.Contains(got.Warnings, warning) {
			t.Errorf("warnings %v do not include %s", got.Warnings, warning)
		}
	}
}

type contractEntityRef struct {
	RestaurantID string `json:"restaurant_id"`
	FoodID       string `json:"food_id,omitempty"`
	VariantID    string `json:"variant_id,omitempty"`
}

var standardDish = contractEntityRef{RestaurantID: "r1", FoodID: "f1", VariantID: "v1"}
