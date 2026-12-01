package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const slice3Menu = `
UPDATE restaurant SET name='沙县小吃' WHERE id='r1';
UPDATE food SET name='招牌拌面',category='面食' WHERE id='f1';
INSERT INTO restaurant(id,code,name) VALUES
 ('r2','r2','兰州拉面'),('r3','r3','时段未录餐厅');
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,meal_role,review_status) VALUES
 ('f2','f2','r1','土豆盖饭','盖饭',0,'main_meal','confirmed'),
 ('f3','f3','r1','番茄盖饭','盖饭',0,'main_meal','confirmed'),
 ('f4','f4','r1','鸡肉盖饭','盖饭',0,'main_meal','confirmed'),
 ('f5','f5','r1','蘑菇盖饭','盖饭',0,'main_meal','confirmed'),
 ('f6','f6','r1','牛肉盖饭','盖饭',0,'main_meal','confirmed'),
 ('f7','f7','r2','土豆盖饭','盖饭',0,'main_meal','confirmed'),
 ('f8','f8','r3','时段测试饭','盖饭',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis) VALUES
 ('f2:base','f2','标准份',0,1000,'listed'),('f3:base','f3','标准份',0,1200,'listed'),
 ('f4:base','f4','标准份',0,1300,'listed'),('f5:base','f5','标准份',0,1400,'listed'),
 ('f6:base','f6','标准份',0,1501,'listed'),('f7:base','f7','标准份',0,900,'listed'),
 ('f8:base','f8','标准份',0,1100,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":8,"review_hold":0}' WHERE id=1;
`

type slice3Fixture struct {
	service  *developmentService
	server   *httptest.Server
	provider *catalogTestModel
}

func newSlice3Fixture(t *testing.T) *slice3Fixture {
	t.Helper()
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	dir := t.TempDir()
	menu := filepath.Join(dir, "catalog.sqlite")
	createBootstrapCatalog(t, menu, slice3Menu)
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", filepath.Join(dir, "runtime.sqlite"),
		"-listen", "127.0.0.1:0", "-provider", "http://127.0.0.1:1/v1"}, menu, bootstrapSHA(t, menu))
	provider := &catalogTestModel{requests: make(chan catalogModelRequest, 8)}
	service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model { return provider })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.close() })
	server := httptest.NewServer(service.server.Handler)
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(server.Close)
	return &slice3Fixture{service: service, server: server, provider: provider}
}

func (f *slice3Fixture) conversation(t *testing.T) string {
	t.Helper()
	return catalogIntegrationJSON(t, f.server, "POST", "/api/v2/conversations", "{}", 201)["id"].(string)
}

type slice3Run struct {
	t              *testing.T
	fixture        *slice3Fixture
	conversation   string
	id             string
	clientID       string
	next           catalogModelRequest
	calls          int
	rawCatalog     bool
	declaredIntent int
}

func (f *slice3Fixture) start(t *testing.T, conversation, clientID, text string) *slice3Run {
	t.Helper()
	started := catalogIntegrationJSON(t, f.server, "POST", "/api/v2/conversations/"+conversation+"/runs",
		slice3Encode(t, map[string]string{"client_message_id": clientID, "text": text}), 202)
	r := &slice3Run{t: t, fixture: f, conversation: conversation, id: started["run_id"].(string), clientID: clientID}
	r.next = nextCatalogRequest(t, f.provider)
	t.Cleanup(func() {
		if r.next.Reply != nil {
			close(r.next.Reply)
		}
	})
	// The real Run hands the current user text to the SDK with its input ticket.
	for _, message := range r.next.Request.Messages {
		if message.Role != model.RoleUser {
			continue
		}
		var input rt.Input
		if json.Unmarshal([]byte(message.Content), &input) == nil && input.Ticket != "" &&
			input.Seq == 1 && input.Text == text {
			return r
		}
	}
	t.Fatalf("SDK request did not contain the accepted user input %q", text)
	return nil
}

func slice3Encode(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func slice3Decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	return value
}

func (r *slice3Run) send(tool, args string) string {
	r.t.Helper()
	r.calls++
	id := fmt.Sprintf("slice3-call-%d", r.calls)
	if !r.rawCatalog {
		args = catalogFixtureArgs(r.t, r.next.Request, tool, args, &r.declaredIntent)
	}
	r.next.answer(r.t, id, tool, args)
	r.next = catalogModelRequest{}
	return id
}

type slice3Receipt struct {
	Status   string          `json:"status"`
	Code     string          `json:"code"`
	ID       string          `json:"obs_id"`
	InputRev int             `json:"input_rev"`
	Warnings []string        `json:"warnings"`
	Data     json.RawMessage `json:"data"`
}

func (r *slice3Run) tool(name, args string) slice3Receipt {
	r.t.Helper()
	id := r.send(name, args)
	r.next = nextCatalogRequest(r.t, r.fixture.provider)
	wire := r.next.toolReceipt(r.t, id)
	return slice3Decode[slice3Receipt](r.t, []byte(slice3Encode(r.t, wire)))
}

func requireSlice3Receipt(t *testing.T, operation string, got slice3Receipt, status, code string) {
	t.Helper()
	if got.Status != status || got.Code != code {
		t.Fatalf("%s: want %s/%s, got %s/%s", operation, status, code, got.Status, got.Code)
	}
	if status == "not_executed" && (got.ID != "" || string(got.Data) != "{}") {
		t.Fatalf("%s: rejected tool returned evidence: obs_id=%q data=%s", operation, got.ID, got.Data)
	}
	if status != "not_executed" && (got.ID == "" || got.InputRev != 1) {
		t.Fatalf("%s: executed tool lost current Observation binding: %+v", operation, got)
	}
}

type slice3FinishRef struct {
	ObservationID string             `json:"obs_id"`
	Entity        *catalog.Reference `json:"entity_ref,omitempty"`
}

func slice3Select(observation slice3Receipt, ref catalog.Reference) slice3FinishRef {
	return slice3FinishRef{ObservationID: observation.ID, Entity: &ref}
}

type slice3Item struct {
	catalog.Reference
	Name     string `json:"name"`
	PriceFen *int64 `json:"price_fen"`
}

type slice3Published struct {
	MessageID    string
	Kind         string       `json:"kind"`
	Text         string       `json:"text"`
	Items        []slice3Item `json:"items"`
	Alternatives []slice3Item `json:"alternatives"`
}

func (r *slice3Run) path() string { return "/api/v2/runs/" + r.id }

func (r *slice3Run) assertNoPublication() {
	r.t.Helper()
	var count int
	err := r.fixture.service.runtimeDB.QueryRowContext(r.t.Context(), `
SELECT (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?)
     + (SELECT count(*) FROM v2_event WHERE run_id=? AND kind='result')`, r.id, r.id).Scan(&count)
	if err != nil || count != 0 {
		r.t.Fatalf("rejected proposal published a result: count=%d err=%v", count, err)
	}
}

func (r *slice3Run) finish(kind, locale string, refs ...slice3FinishRef) slice3Published {
	r.t.Helper()
	return r.publish(slice3Encode(r.t, map[string]any{"kind": kind, "locale": locale, "refs": refs}))
}

func (r *slice3Run) publish(args string) slice3Published {
	r.t.Helper()
	id := r.send("finish", args)
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case extra := <-r.fixture.provider.requests:
			close(extra.Reply)
			r.t.Fatalf("expected commit, but SDK requested another model call after finish: %+v", extra.toolReceipt(r.t, id))
		case <-deadline.C:
			r.t.Fatal("finish did not settle")
		case <-tick.C:
			snapshot := catalogIntegrationJSON(r.t, r.fixture.server, "GET", r.path(), "", 200)
			switch snapshot["status"] {
			case "completed":
				return r.readCommitted(snapshot)
			case "running":
			default:
				r.t.Fatalf("expected completed Run, got %v/%v", snapshot["status"], snapshot["error_code"])
			}
		}
	}
}

func (r *slice3Run) readCommitted(snapshot map[string]any) slice3Published {
	r.t.Helper()
	path := "/api/v2/conversations/" + r.conversation
	value := snapshot["recommendation_result"]
	raw := []byte(slice3Encode(r.t, value))
	final := slice3Decode[slice3Published](r.t, raw)
	final.MessageID, _ = snapshot["message_id"].(string)
	if final.MessageID == "" || final.Kind == "" || final.Text == "" {
		r.t.Fatalf("terminal Snapshot is missing a committed assistant reply: %s", raw)
	}

	history := catalogIntegrationJSON(r.t, r.fixture.server, "GET", path+"/messages", "", 200)["messages"].([]any)
	last := history[len(history)-1].(map[string]any)
	if last["id"] != final.MessageID || !reflect.DeepEqual(last["recommendation_result"], value) {
		r.t.Fatal("History disagrees with the committed Snapshot")
	}
	located := catalogIntegrationJSON(r.t, r.fixture.server, "GET", path+"/requests/"+r.clientID, "", 200)
	if !reflect.DeepEqual(located, snapshot) {
		r.t.Fatal("Locate disagrees with the committed Snapshot")
	}

	stream := string(catalogIntegrationRequest(r.t, r.fixture.server, "GET", r.path()+"/events", "", 200))
	resultParts := strings.Split(stream, "event: result\ndata: ")
	if len(resultParts) != 2 {
		r.t.Fatalf("expected one SSE result: %s", stream)
	}
	line, remaining, _ := strings.Cut(resultParts[1], "\n")
	event := slice3Decode[map[string]any](r.t, []byte(line))
	if event["message_id"] != final.MessageID || !strings.Contains(remaining, "event: done\ndata: ") ||
		!strings.Contains(remaining, `"status":"completed"`) {
		r.t.Fatal("SSE did not publish the committed assistant result before completion")
	}
	want := value.(map[string]any)
	for _, key := range []string{"kind", "text", "items", "alternatives", "catalog_sha256"} {
		if !reflect.DeepEqual(event[key], want[key]) {
			r.t.Fatalf("SSE disagrees with the committed Snapshot for %s", key)
		}
	}
	var models, invocations, results int
	err := r.fixture.service.runtimeDB.QueryRowContext(r.t.Context(), `
SELECT (SELECT count(*) FROM v2_model WHERE run_id=?),
       (SELECT count(DISTINCT invocation_id) FROM v2_model WHERE run_id=?),
       (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?)`, r.id, r.id, r.id).Scan(&models, &invocations, &results)
	if err != nil || models != r.calls || invocations != 1 || results != 1 {
		r.t.Fatalf("Run ledger: models=%d want %d, SDK invocations=%d results=%d err=%v", models, r.calls, invocations, results, err)
	}
	return final
}
