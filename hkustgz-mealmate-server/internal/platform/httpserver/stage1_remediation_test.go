package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestStage1RemediationRoutes(t *testing.T) {
	for _, c := range []struct {
		name, q, kind, food, to    string
		explicit, list, move, fail bool
	}{
		{"exact_after_admit", "这个现在多少钱？", "dish", "r4", "n", true, false, true, false},
		{"exact_commit", "这个现在多少钱？", "dish", "r4", "n", true, false, false, true},
		{"A_list", "有哪些规格和价格？", "dish", "r4", "n", true, true, false, false},
		{"A_list_move", "有哪些规格和价格？", "dish", "r4", "n", true, true, true, false},
		{"A_list_commit", "有哪些规格和价格？", "dish", "r4", "n", true, true, false, true},
		{"B_ordinal", "上次推荐的第一道菜现在多少钱？", "snapshot", "n2", "r", false, false, false, false},
		{"B_ordinal_move", "上次推荐的第一道菜现在多少钱？", "snapshot", "n2", "r", false, false, true, false},
		{"B_ordinal_commit", "上次推荐的第一道菜现在多少钱？", "snapshot", "n2", "r", false, false, false, true},
		{"clicked_specs_move", "这个有哪些规格？", "dish", "r4", "n", true, false, true, false},
		{"clicked_specs_commit", "这个有哪些规格？", "dish", "r4", "n", true, false, false, true},
		{"clicked_price_wording_move", "这道菜现在卖多少块钱？", "dish", "r4", "n", true, false, true, false},
		{"clicked_price_wording_commit", "这道菜现在卖多少块钱？", "dish", "r4", "n", true, false, false, true},
		{"clicked_history_commit", "这张卡片当时多少钱？", "snapshot", "r4", "n", true, false, false, true},
		{"ordinal_history_commit", "上次推荐的第一道菜当时多少钱？", "snapshot", "n2", "r", false, false, false, true},
		{"combined_location_price_commit", "第一家在哪？第二个现在多少钱？", "snapshot", "r4", "n", false, false, false, true},
		{"combined_addon_price_commit", "第一家在哪？第二个加蛋多少钱？", "snapshot", "r4", "n", false, false, false, true},
		{"named_history_move", "刚才推荐的禾香档牛肉面现在多少钱？", "dish", "r4", "n", false, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, ref := stage1Source(t)
			trace := stage1Capture(t)
			path := "conversations/" + d.conv
			if c.list {
				d.sql("UPDATE food SET variants_json=json_insert(variants_json,'$[#]',json('{\"variant_id\":\"review-xl\",\"name\":\"大份\",\"price_yuan\":31.25,\"active\":true}')) WHERE id='r4'")
			}
			in := map[string]any{"client_message_id": "review", "text": c.q}
			if c.explicit {
				in["card_ref"] = ref
			}
			body, _ := json.Marshal(in)
			if c.fail {
				d.sql("CREATE TRIGGER review_refuse BEFORE UPDATE OF status ON conversation_turn WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fixture'); END")
			}
			// Modify the ordinary test menu while the model is answering, after admission.
			d.model.scripts <- func(ctx context.Context, _ *model.Request) (model.Message, error) {
				q := "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',24.68) WHERE id=?"
				if c.move {
					q = "UPDATE food SET restaurant_id='" + c.to + "',variants_json=json_set(variants_json,'$[0].price_yuan',45.67) WHERE id=?"
				}
				_, err := d.db.ExecContext(ctx, q, c.food)
				arguments := map[string]string{"kind": c.kind}
				if c.name == "named_history_move" {
					arguments["name"] = "牛肉面"
				}
				raw, _ := json.Marshal(arguments)
				return askTool("lookup_fact", string(raw)), err
			}
			stream := d.request("POST", path+"/messages", d.token, string(body))
			look := d.request("GET", path+"/requests/review", d.token, "")
			var turn conversation.Turn
			if look.Code != 200 || json.Unmarshal(look.Body.Bytes(), &turn) != nil {
				t.Fatal(look.Body)
			}
			status := "completed"
			if c.fail {
				status = "failed"
			}
			stage1Terminal(t, stream, turn, status)
			var events []string
			var transcript string
			for _, frame := range strings.Split(stream.Body.String(), "\n\n") {
				lines := strings.Split(frame, "\n")
				if len(lines) < 2 {
					continue
				}
				event := strings.TrimPrefix(lines[0], "event: ")
				events = append(events, event)
				if event == "text_delta" {
					var v struct{ Text string }
					if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &v); err != nil {
						t.Fatal(err)
					}
					transcript += v.Text
				}
			}
			stages := []string{}
			for _, line := range strings.Split(trace.text(), "\n") {
				var v map[string]any
				if json.Unmarshal([]byte(line), &v) == nil && v["request_id"] == turn.RequestID {
					stages = append(stages, fmt.Sprint(v["msg"]))
				}
			}
			var text struct{ Text string }
			if len(turn.Result) > 0 {
				_ = json.Unmarshal(turn.Result, &text)
			}
			stage1Replay(t, d, trace, string(body), look)
			history := d.request("GET", path+"/messages", d.token, "")
			var page conversation.HistoryPage
			if json.Unmarshal(history.Body.Bytes(), &page) != nil {
				t.Fatal("invalid history")
			}
			ok := false
			for _, m := range page.Items {
				if m.ID == turn.AssistantMessage {
					ok = true
					if m.Status != turn.Status || m.Text != text.Text || string(m.Result) != string(turn.Result) {
						t.Fatal("history differs", m, text.Text)
					}
				}
			}
			if !ok {
				t.Fatal("assistant missing")
			}
			t.Logf("request=%s events=%v status=%s preview=%q persisted=%q error=%s trace=%v replay_and_history=consistent", turn.RequestID, events, status, transcript, text.Text, turn.Error, stages)
			wantRestaurant, wantVariant := ref.RestaurantID, ref.VariantID
			if c.food == "n2" {
				wantRestaurant, wantVariant = "n", "n2-v"
			}
			stage1RequirePriceCorrelation(t, trace.text(), turn, ref.MessageID,
				map[string]string{c.food: wantRestaurant + "/" + wantVariant})
			if c.fail && (strings.Contains(transcript, "元") || !strings.Contains(stream.Body.String(), "event: progress")) {
				t.Error("price appeared before rejected completion")
			}
			if c.move && (strings.Contains(transcript+text.Text, "45.67") || !strings.Contains(text.Text, "与原餐厅不匹配")) {
				t.Error("old card must report the original restaurant mismatch")
			}
			if !c.move && !c.fail && !strings.Contains(text.Text, "24.68") {
				t.Error("ordinary fixture price missing")
			}
		})
	}
}
func TestStage1RemediationNamedSingleCard(t *testing.T) {
	for _, tc := range []struct {
		name, question, dish string
		matches              bool
	}{
		{"matching", "刚才推荐的北面馆新面现在多少钱？", "新面", true},
		{"earlier", "之前推荐的禾香档牛肉面现在多少钱？", "牛肉面", false},
		{"absent", "刚才推荐的禾香档炒河粉现在多少钱？", "炒河粉", false},
		{"same_dish_wrong_restaurant", "刚才推荐的禾香档新面现在多少钱？", "新面", false},
		{"ordinal_conflicts_with_name", "刚才推荐的第一道禾香档牛肉面现在多少钱？", "牛肉面", false},
		{"unnamed_reference", "它现在多少钱？", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := stage1Source(t)
			d.send("oldprice", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
			switched := d.send("switch", "换一家", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["unknown-v"]}`))
			if len(switched.Cards) != 1 || switched.Cards[0].ID != "unknown-v" {
				t.Fatal(switched)
			}
			d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',24.68) WHERE id='unknown'")
			path := "conversations/" + d.conv
			var source conversation.Turn
			saved := d.request("GET", path+"/requests/switch", d.token, "")
			if saved.Code != 200 || json.Unmarshal(saved.Body.Bytes(), &source) != nil || source.AssistantMessage == "" {
				t.Fatalf("missing single-card snapshot: %s", saved.Body)
			}
			trace := stage1Capture(t)
			body, _ := json.Marshal(map[string]string{"client_message_id": "named", "text": tc.question})
			args, _ := json.Marshal(map[string]string{"kind": "dish", "name": tc.dish})
			stream, stored, turn := stage1Submit(t, d, "named", string(body), askTool("lookup_fact", string(args)))
			stage1Terminal(t, stream, turn, "completed")
			stage1Replay(t, d, trace, string(body), stored)

			var result struct{ Kind, Text string }
			if err := json.Unmarshal(turn.Result, &result); err != nil {
				t.Fatal(err)
			}
			history := d.request("GET", path+"/messages", d.token, "")
			var page conversation.HistoryPage
			if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil {
				t.Fatal(history.Body)
			}
			var found bool
			for _, msg := range page.Items {
				if msg.ID == turn.AssistantMessage {
					found = msg.Text == result.Text && string(msg.Result) == string(turn.Result)
				}
			}
			if !found {
				t.Fatalf("history differs from lookup: %s", history.Body)
			}
			if tc.matches {
				if result.Kind != "answer" || !strings.Contains(result.Text, "北面馆") || !strings.Contains(result.Text, "新面") ||
					!strings.Contains(result.Text, "24.68 元") {
					t.Fatalf("matching single card: %s", stream.Body)
				}
				stage1RequirePriceCorrelation(t, trace.text(), turn, source.AssistantMessage, map[string]string{"unknown": "n/unknown-v"})
			} else if result.Kind != "clarification" || strings.Contains(stream.Body.String(), "24.68") ||
				strings.Contains(trace.text(), `"msg":"tool_execution"`) {
				t.Fatalf("unmatched name or restaurant must clarify before executing: %s", stream.Body)
			}
		})
	}
}

func TestStage1RemediationOriginalVariant(t *testing.T) {
	for _, change := range []string{"json_set(variants_json,'$[0].active',json('false'))", "json_remove(variants_json,'$[0]')"} {
		t.Run(change[:strings.IndexByte(change, '(')], func(t *testing.T) {
			d, ref := stage1Source(t)
			trace := stage1Capture(t)
			d.sql(`UPDATE food SET variants_json=json_insert(` + change + `,'$[#]',json('{"variant_id":"review-xl","name":"大份","price_yuan":31.25,"active":true}')) WHERE id='r4'`)
			for _, tc := range []struct {
				id, question, want, forbidden string
			}{
				{"original-variant", "原规格现在多少钱？", "上次推荐的规格已下架", "31.25"},
				{"decline-list", "只查原规格现在多少钱，不用列出全部规格。", "上次推荐的规格已下架", "31.25"},
				{"decline-list-only", "不用列出全部规格，这道菜现在多少钱？", "上次推荐的规格已下架", "31.25"},
				{"all-variants", "列出全部规格和价格", "大份 31.25 元", "标准份"},
				{"all-variants-with-unrelated-negation", "不用解释，列出全部规格和价格。", "大份 31.25 元", "标准份"},
			} {
				body := stage1BodyWithText(t, tc.id, tc.question, ref)
				stream, read, turn := stage1Submit(t, d, tc.id, body, askTool("lookup_fact", `{"kind":"dish"}`))
				stage1Terminal(t, stream, turn, "completed")
				stage1HistoryWithText(t, d, turn, ref, tc.question)
				stage1Replay(t, d, trace, body, read)
				if !strings.Contains(string(turn.Result), tc.want) || strings.Contains(stream.Body.String(), tc.forbidden) {
					t.Fatalf("%s: %s", tc.id, stream.Body)
				}
				stage1RequirePriceCorrelation(t, trace.text(), turn, ref.MessageID, map[string]string{"r4": "r/r4-v"})
			}
		})
	}
}

func TestStage1RemediationHistoricalComparison(t *testing.T) {
	d, ref := stage1Source(t)
	trace := stage1Capture(t)
	d.sql("UPDATE food SET restaurant_id='n',variants_json=json_set(variants_json,'$[0].price_yuan',45.67) WHERE id='r4'")
	const id = "history-comparison"
	const body = `{"client_message_id":"history-comparison","text":"刚才第一道和第二道当时差价多少？"}`
	stream, read, turn := stage1Submit(t, d, id, body, askTool("lookup_fact", `{"kind":"compare","positions":[1,2]}`))
	stage1Terminal(t, stream, turn, "completed")
	stage1Replay(t, d, trace, body, read)
	if !strings.Contains(string(turn.Result), "禾香档") || !strings.Contains(string(turn.Result), "14.00 元") ||
		!strings.Contains(string(turn.Result), "当时的差价") || strings.Contains(stream.Body.String(), "45.67") {
		t.Fatalf("expected historical prices from both original cards: %s", stream.Body)
	}
	stage1RequirePriceCorrelation(t, trace.text(), turn, ref.MessageID, map[string]string{"n2": "n/n2-v", "r4": "r/r4-v"})
}

func stage1RequirePriceCorrelation(t *testing.T, logs string, turn conversation.Turn, source string, expected map[string]string) {
	t.Helper()
	executions, publications := map[string]map[string]any{}, map[string]map[string]any{}
	for _, line := range strings.Split(logs, "\n") {
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil || event["request_id"] != turn.RequestID {
			continue
		}
		id, _ := event["observation_id"].(string)
		if id == "" {
			continue
		}
		switch event["msg"] {
		case "tool_execution":
			executions[id] = event
		case "result_publication":
			publications[id] = event
		}
	}
	if len(executions) != len(expected) || len(publications) != len(expected) {
		t.Fatalf("expected %d observations with execution and publication: %v %v", len(expected), executions, publications)
	}
	for id, execution := range executions {
		food, _ := execution["source_food_id"].(string)
		key := fmt.Sprintf("%s/%s", execution["source_restaurant_id"], execution["source_variant_id"])
		publication := publications[id]
		if execution["source_message_id"] != source || expected[food] != key || execution["status"] == "" ||
			publication["persisted_status"] != turn.Status || publication["sse_terminal_written"] != true {
			t.Fatalf("unbound price observation %s: %v %v", id, execution, publication)
		}
		if turn.Status == "failed" {
			if publication["adopted_observation_id"] != "" || publication["commit_result"] != "failed" || publication["sse_terminal_event"] != "error" ||
				publication["sse_committed_delta_attempted"] != false {
				t.Fatalf("failed commit adopted a price: %v", publication)
			}
		} else if publication["adopted_observation_id"] != id || publication["commit_result"] != "committed" || publication["sse_terminal_event"] != "result" ||
			publication["sse_committed_delta_written"] != true {
			t.Fatalf("completed price was not adopted: %v", publication)
		}
	}
}
func TestStage1RemediationLostCommitAck(t *testing.T) {
	d, ref := stage1Source(t)
	trace := stage1Capture(t)
	oldCommit := d.handler.turns.commit
	d.handler.turns.commit = func(ctx context.Context, db *sql.DB, id string, result json.RawMessage, change conversation.MealSearchChange) error {
		if err := oldCommit(ctx, db, id, result, change); err != nil {
			return err
		}
		return errors.New("test-only lost acknowledgment")
	}
	d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',24.68) WHERE id='r4'")
	body := stage1Body(t, "lost-ack", ref)
	stream, read, turn := stage1Submit(t, d, "lost-ack", body, stage1ToolReply())
	stage1Terminal(t, stream, turn, "completed")
	stage1History(t, d, turn, ref)
	obs := stage1CheckTrace(t, trace, turn, "model", "priced", "recovered_completed", "result", 2468)
	stage1Replay(t, d, trace, body, read)
	t.Logf("request=%s obs=%s recovered_completed price=2468 fen; SSE/history/replay match", turn.RequestID, obs)
}
