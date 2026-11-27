package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

func foodDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "menu.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(`INSERT INTO app_user VALUES('a','a','hash','today'),('b','b','hash','today');
 INSERT INTO user_profile VALUES('a','喜欢清淡','无忌口','today');
 INSERT INTO restaurant(id,code,name,hours_json) VALUES('r','r','食堂','[{"weekdays":[5],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]');
 INSERT INTO food(id,code,name,restaurant_id,variants_json,sources_json,source_csv_row,workbook_sha256,review_hold) VALUES('f','f','粥','r','[{"variant_id":"cheap","price_yuan":15,"active":true},{"variant_id":"expensive","price_yuan":16,"active":true}]','[{"source_id":"e","scope":"food"}]',1,lower(hex(zeroblob(32))),0)`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}
func friday() time.Time { return time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC) }

func TestMealConstraints(t *testing.T) {
	for _, in := range []string{"午饭15元以内但花生过敏", "不要辣的饭", "午饭-1元", "午饭15.123元", "昨天午饭吃什么", "午饭1,5元以内", "午饭1. 5元", "预算"} {
		if _, ok := parseMeal(in, friday()); ok {
			t.Fatal(in)
		}
	}
	c, ok := parseMeal("午饭 15 元以内吃什么？", friday())
	if !ok || c.budget == nil || *c.budget != 15 || c.at.Hour() != 12 {
		t.Fatal(c)
	}
	c, ok = parseMeal("今天中午吃什么", friday())
	if !ok || c.budget != nil {
		t.Fatal(c)
	}
}

func TestMenuDecisions(t *testing.T) {
	db := foodDB(t)
	call := func(owner, query string, selectIDs selector) (answer, error) {
		raw, err := recommendation(db, friday, false, selectIDs)(t.Context(), Request{UserID: owner, Text: query})
		var a answer
		if err == nil {
			err = json.Unmarshal(raw, &a)
		}
		return a, err
	}
	pick := func(_ context.Context, _ selectionPrompt, search menuTool) ([]string, error) {
		opts, err := search(menuArgs{})
		if err != nil {
			return nil, err
		}
		return []string{opts[0].ID}, nil
	}
	for _, tc := range []struct{ owner, query, kind string }{{"a", "午饭15元以内吃什么", "recommendation"}, {"a", "午饭14元以内吃什么", "no_results"}, {"b", "午饭吃什么", "clarification"}, {"a", "午饭不要花生", "clarification"}} {
		a, err := call(tc.owner, tc.query, pick)
		if err != nil || a.Kind != tc.kind {
			t.Fatalf("%s: %+v %v", tc.query, a, err)
		}
		if a.Kind == "no_results" && (len(a.Warnings) == 0 || a.Partial) {
			t.Fatal(a)
		}
		if a.Kind == "recommendation" && (len(a.Cards) != 1 || !a.Partial || a.Cards[0].VariantID != "cheap" || *a.Cards[0].Price != 15 || len(a.Sources) != 1 || a.Cards[0].SourceIDs[0] != "e") {
			t.Fatal(a)
		}
	}
	_, err := call("a", "午饭15元以内吃什么", func(_ context.Context, _ selectionPrompt, search menuTool) ([]string, error) {
		_, _ = search(menuArgs{})
		return []string{"expensive"}, nil
	})
	if err == nil {
		t.Fatal("accepted unoffered ID")
	}
	a, err := call("a", "午饭吃什么", func(_ context.Context, _ selectionPrompt, search menuTool) ([]string, error) {
		opts, err := search(menuArgs{})
		if err != nil {
			return nil, err
		}
		_, e := db.Exec("INSERT INTO food_feedback VALUES('a','f','disliked','now')")
		return []string{opts[0].ID}, e
	})
	if err != nil || a.Kind != "no_results" || len(a.Cards) != 0 {
		t.Fatal(a, err)
	}
	if _, err = db.Exec("UPDATE user_profile SET restrictions_text='不吃花生' WHERE user_id='a'"); err != nil {
		t.Fatal(err)
	}
	a, err = call("a", "午饭吃什么", pick)
	if err != nil || a.Kind != "no_results" || !strings.Contains(a.Text, "忌口") {
		t.Fatal(a, err)
	}
}

func TestFrameworkToolLoop(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			if len(req.Tools) != 2 {
				t.Error("missing menu tool")
			}
			_, _ = w.Write([]byte(`{"id":"one","object":"chat.completion","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"call_menu","type":"function","function":{"name":"search_menu","arguments":"{}"}}]}}]}`))
		case 2:
			found := false
			for _, m := range req.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "cheap") {
					found = true
				}
			}
			if !found {
				t.Error("model did not receive real candidates")
			}
			_, _ = w.Write([]byte(`{"id":"two","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"variant_ids\":[\"cheap\"]}"}}]}`))
		default:
			t.Error("unexpected extra call")
			w.WriteHeader(400)
		}
	}))
	defer provider.Close()
	m := openai.New("test", openai.WithAPIKey("local-test"), openai.WithBaseURL(provider.URL))
	var chunks strings.Builder
	db := foodDB(t)
	if _, err := db.Exec("INSERT INTO conversation VALUES('chat','a','now','now')"); err != nil {
		t.Fatal(err)
	}
	run := NewDialogue(db, friday, m)
	raw, err := run(t.Context(), Request{UserID: "a", ConversationID: "chat", Text: "午饭15元以内吃什么", Emit: func(u Update) {
		if u.Name == TextDelta {
			chunks.WriteString(u.Text)
		}
	}})
	var a answer
	if err != nil || json.Unmarshal(raw, &a) != nil || len(a.Cards) != 1 || a.Cards[0].VariantID != "cheap" || a.Text != chunks.String() || strings.Contains(a.Text, a.Cards[0].Name) || calls.Load() != 2 {
		t.Fatalf("answer=%s err=%v calls=%d", raw, err, calls.Load())
	}
}

func TestRecommendationFillsCurrentTarget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		change      string
		repeatShort bool
		wantIDs     []string
	}{
		{name: "price increase", change: "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',18) WHERE id='f'", wantIDs: []string{"v2"}},
		{name: "new dislike", change: "INSERT INTO food_feedback VALUES('a','f','disliked','now')", wantIDs: []string{"v2"}},
		{name: "short selection", wantIDs: []string{"cheap", "v2"}},
		{name: "short twice", repeatShort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := foodDB(t)
			_, err := db.Exec(`INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold)
			VALUES('f2','f2','面','r','[{"variant_id":"v2","price_yuan":12,"active":true}]',2,lower(hex(zeroblob(32))),0)`)
			if err != nil {
				t.Fatal(err)
			}
			attempts := 0
			pick := func(_ context.Context, _ selectionPrompt, search menuTool) ([]string, error) {
				opts, err := search(menuArgs{})
				if err != nil {
					return nil, err
				}
				attempts++
				if attempts == 1 {
					if tc.change != "" {
						if _, err := db.Exec(tc.change); err != nil {
							t.Fatal(err)
						}
					}
					return []string{"cheap"}, nil
				}
				if tc.repeatShort {
					return []string{"cheap"}, nil
				}
				var ids []string
				for _, o := range opts {
					ids = append(ids, o.ID)
				}
				return ids, nil
			}
			raw, err := recommendation(db, friday, false, pick)(t.Context(), Request{UserID: "a", Text: "午饭15元以内吃什么"})
			if attempts != 2 {
				t.Errorf("expected exactly one reselection, got %d attempts", attempts)
			}
			if tc.repeatShort {
				if err == nil || raw != nil {
					t.Fatalf("expected failed turn, got %s, %v", raw, err)
				}
				return
			}
			var a answer
			if err != nil || json.Unmarshal(raw, &a) != nil {
				t.Fatalf("result %s, error %v", raw, err)
			}
			var ids []string
			for _, c := range a.Cards {
				ids = append(ids, c.VariantID)
			}
			slices.Sort(ids)
			if a.Kind != "recommendation" || !slices.Equal(ids, tc.wantIDs) || !a.Partial || !strings.Contains(strings.Join(a.Warnings, " "), fmt.Sprintf("%d 道", len(tc.wantIDs))) {
				t.Fatalf("expected current dishes %v and shortage reason, got %+v", tc.wantIDs, a)
			}
		})
	}
}
