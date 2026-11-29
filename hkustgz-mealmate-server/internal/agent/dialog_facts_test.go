package agent

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func TestDialogFacts(t *testing.T) {
	db := foodDB(t)
	_, err := db.Exec(`UPDATE food SET aliases_json='["小米粥"]',variants_json='[{"variant_id":"cheap","name":"小碗","price_yuan":0,"active":true},{"variant_id":"large","name":"大碗","price_yuan":null,"active":true}]';
    UPDATE restaurant SET closed_weekdays_json='[6]',sources_json='[{"source_id":"hours"}]';
    INSERT INTO restaurant(id,code,name) VALUES('other','other','南苑餐厅');
    INSERT INTO conversation VALUES('mine','a','now','now'),('new','a','now','now')`)
	if err != nil {
		t.Fatal(err)
	}
	save := func(client, cards string) {
		t.Helper()
		turn, _, err := conversation.Accept(t.Context(), db, "a", "mine", client, "推荐")
		if err != nil {
			t.Fatal(err)
		}
		err = conversation.Complete(t.Context(), db, turn.RequestID, json.RawMessage(`{"kind":"recommendation","text":"推荐","sources":[{"source_id":"oldA"},{"source_id":"oldB"}],"cards":`+cards+`}`))
		if err != nil {
			t.Fatal(err)
		}
	}
	const first = `{"food_id":"f","variant_id":"cheap","food_name":"旧粥","variant_name":"旧小碗","price_yuan":10.01,"restaurant_name":"食堂","restaurant_id":"r","location":"一楼","source_ids":["oldA"]}`
	const second = `{"food_id":"o","food_name":"旧饭","price_yuan":15,"restaurant_name":"南苑餐厅","restaurant_id":"other","location":"西门二楼","source_ids":["oldB"]}`
	save("rec", "["+first+","+second+"]")
	ask := func(owner, conv, q string, args factArgs, kind string, want, reject []string) answer {
		t.Helper()
		var requestID string
		if owner == "a" {
			turn, _, err := conversation.Accept(t.Context(), db, owner, conv, rand.Text(), q)
			if err != nil {
				t.Fatal(err)
			}
			requestID = turn.RequestID
			defer func() {
				if err := conversation.Fail(t.Context(), db, requestID, conversation.Failure{Code: "fixture"}); err != nil {
					t.Error(err)
				}
			}()
		}
		a, err := dialogFacts(t.Context(), db, Request{UserID: owner, ConversationID: conv, RequestID: requestID, Text: q, Emit: func(u Update) {
			if u.Name == TextDelta {
				t.Fatal("facts emitted uncommitted text")
			}
		}}, args, friday())
		if err != nil || a.Kind != kind {
			t.Fatalf("%s: %+v, %v", q, a, err)
		}
		for _, s := range want {
			if !strings.Contains(a.Text, s) {
				t.Fatalf("%s: missing %q in %q", q, s, a.Text)
			}
		}
		for _, s := range reject {
			if strings.Contains(a.Text, s) {
				t.Fatalf("%s: unexpected %q in %q", q, s, a.Text)
			}
		}
		return a
	}
	// A catalog lookup cannot discharge a meal recommendation or an unrelated request.
	ask("a", "mine", "帮我写一首关于粥的诗", factArgs{Kind: "dish", Name: "粥"}, "clarification", nil, []string{"0.00"})
	ask("a", "mine", "那换成粥吧", factArgs{Kind: "dish", Name: "粥"}, "clarification", nil, []string{"0.00"})
	ask("a", "mine", "第二个还开着吗？", factArgs{Kind: "snapshot", Positions: []int{2}}, "clarification", nil, []string{"15.00"})
	ask("a", "mine", "食堂和南苑餐厅几点开门？", factArgs{Kind: "hours", Name: "南苑餐厅"}, "clarification", nil, []string{"未记录"})
	ask("a", "mine", "第一道和第二道差多少钱？", factArgs{Kind: "compare", Positions: []int{1, 2}}, "answer", []string{"4.99"}, nil)
	ask("a", "mine", "食堂11月21日开门吗？", factArgs{Kind: "hours", Name: "食堂"}, "answer", []string{"2026-11-21", "休息"}, nil)
	ask("a", "mine", "食堂周五几点开？", factArgs{Kind: "hours", Name: "食堂"}, "answer", []string{"2026-11-20", "11:00"}, nil)
	ask("a", "mine", "食堂下个周末营业吗？", factArgs{Kind: "hours", Name: "食堂"}, "clarification", nil, []string{"2026-11-20"})
	ask("a", "mine", "小米粥跟别的粥哪道更便宜？", factArgs{Kind: "dish", Name: "小米粥"}, "clarification", nil, []string{"0.00"})
	dish := factArgs{Kind: "dish", Name: "小米粥"}
	a := ask("b", "new", "小米粥多少钱，有哪些规格？", dish, "answer", []string{"食堂", "粥", "小碗", "0.00 元", "大碗", "未记录"}, nil)
	if len(a.Sources) != 2 {
		t.Fatal(a.Sources)
	}
	ask("b", "new", "小米粥有没有库存？", dish, "clarification", []string{"库存"}, []string{"0.00"})
	ask("a", "mine", "学校哪家有小米粥还开着？", dish, "clarification", nil, []string{"0.00"})
	ask("b", "new", "小米粥对花生过敏的人安全吗？", dish, "clarification", nil, []string{"0.00"})
	ask("a", "mine", "推荐15元以内的粥", factArgs{Kind: "dish", Name: "粥"}, "clarification", nil, []string{"0.00"})
	ask("a", "mine", "南苑餐厅几点开？", factArgs{Kind: "hours", Name: "食堂"}, "clarification", nil, []string{"11:00"})
	hours := factArgs{Kind: "hours", Name: "食堂"}
	a = ask("a", "mine", "食堂几点开门？", hours, "answer", []string{"2026-11-20", "11:00", "14:00"}, nil)
	if len(a.Sources) != 1 {
		t.Fatal(a.Sources)
	}
	ask("a", "mine", "食堂明天几点营业？", hours, "answer", []string{"2026-11-21", "休息"}, []string{"11:00"})
	ask("a", "mine", "食堂明天几点营业？", factArgs{Kind: "hours", Name: "食堂", Date: "2030-04-05"}, "clarification", nil, []string{"2030"})
	ask("a", "mine", "南苑餐厅今天几点营业？", factArgs{Kind: "hours", Name: "南苑餐厅"}, "answer", []string{"未记录"}, nil)
	ask("a", "mine", "明天早餐再说，刚才那家几点营业？", factArgs{Kind: "hours"}, "clarification", []string{"南苑餐厅", "食堂"}, []string{"11:00"})
	ask("a", "mine", "明天早餐再说，刚才那家几点营业？", factArgs{Kind: "hours", Name: "食堂"}, "clarification", nil, []string{"11:00"})
	ask("a", "mine", "明天早餐再说，刚才那家几点营业？", factArgs{Kind: "snapshot", Positions: []int{1}}, "clarification", []string{"南苑餐厅", "食堂"}, []string{"11:00"})
	snap := factArgs{Kind: "snapshot", Positions: []int{2}}
	a = ask("a", "mine", "第二个在哪？", snap, "answer", []string{"旧饭", "南苑餐厅", "西门二楼"}, []string{"旧粥"})
	if len(a.Sources) != 1 || !strings.Contains(string(a.Sources[0]), "oldB") {
		t.Fatal(a.Sources)
	}
	ask("a", "new", "第二个在哪？", snap, "clarification", nil, []string{"旧饭"})
	ask("b", "mine", "第二个在哪？", snap, "clarification", nil, []string{"旧饭"})
	ask("a", "mine", "第九个在哪？", snap, "clarification", nil, []string{"旧饭"})
	ask("a", "mine", "第二个在哪？", factArgs{Kind: "snapshot", Positions: []int{1}}, "clarification", nil, []string{"旧粥"})
	ask("a", "mine", "这两个差多少钱？", factArgs{Kind: "compare", Positions: []int{1, 2}}, "answer", []string{"旧小碗", "10.01", "15.00", "4.99"}, nil)
	ask("a", "mine", "第一道当时多少钱？", factArgs{Kind: "dish", Positions: []int{1}}, "answer", []string{"10.01"}, []string{"0.00"})
	ask("a", "mine", "第一道现在多少钱？", factArgs{Kind: "dish", Positions: []int{1}}, "answer", []string{"小碗", "0.00"}, []string{"10.01"})
	ask("a", "mine", "第一道现在多少钱？", factArgs{Kind: "snapshot", Positions: []int{1}}, "answer", []string{"0.00"}, []string{"10.01"})
	save("same", "["+first+"]")
	ask("a", "mine", "明天早餐再说，刚才那家几点营业？", factArgs{Kind: "snapshot"}, "answer", []string{"2026-11-20", "11:00"}, []string{"10.01"})
	ask("a", "mine", "明天早餐再说，刚才那家几点营业？", factArgs{Kind: "hours"}, "answer", []string{"2026-11-20", "11:00"}, nil)
	ask("a", "mine", "刚才那家明天几点营业？", factArgs{Kind: "hours"}, "answer", []string{"2026-11-21", "休息"}, nil)
	_, err = db.Exec("UPDATE food SET active=0 WHERE id='f'")
	if err != nil {
		t.Fatal(err)
	}
	ask("a", "mine", "刚才那道有大份吗？", factArgs{Kind: "dish"}, "answer", []string{"下架"}, []string{"0.00"})
	ask("b", "new", "小米粥多少钱？", dish, "answer", []string{"下架"}, []string{"0.00"})
	_, err = db.Exec(`UPDATE food SET active=1; INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold)
    SELECT 'o','o',name,'other',variants_json,2,workbook_sha256,0 FROM food WHERE id='f'`)
	if err != nil {
		t.Fatal(err)
	}
	ask("a", "mine", "粥的价格是多少？", factArgs{Kind: "dish", Name: "粥"}, "clarification", []string{"南苑餐厅", "食堂"}, []string{"0.00"})
	ask("a", "mine", "食堂的粥多少钱？", factArgs{Kind: "dish", Name: "粥"}, "answer", []string{"食堂", "0.00"}, []string{"南苑餐厅"})
	save("unknown", "["+first+","+strings.Replace(second, `"price_yuan":15`, `"price_yuan":null`, 1)+"]")
	ask("a", "mine", "这两个差多少钱？", factArgs{Kind: "compare"}, "answer", []string{"差价", "未记录"}, []string{"0.00"})
}

func TestDialogFactsPriorReferent(t *testing.T) {
	db := foodDB(t)
	_, err := db.Exec(`INSERT INTO conversation VALUES('here','a','now','now'),('new','a','now','now');
    INSERT INTO restaurant(id,code,name) VALUES('other','other','南苑');
    INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold)
    SELECT 'o','o',name,'other','[{"variant_id":"south","price_yuan":5,"active":true}]',2,workbook_sha256,0 FROM food WHERE id='f';
    UPDATE restaurant SET sources_json='[{"source_id":"e-r"}]' WHERE id='r'`)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(id, owner, conv, text string, args factArgs) answer {
		t.Helper()
		a, err := dialogFacts(t.Context(), db, Request{UserID: owner, ConversationID: conv, Text: text}, args, friday())
		if err != nil {
			t.Fatal(err)
		}
		if id != "" {
			turn, _, err := conversation.Accept(t.Context(), db, owner, conv, id, text)
			if err != nil {
				t.Fatal(err)
			}
			result, err := json.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			if err := conversation.Complete(t.Context(), db, turn.RequestID, result); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	a := ask("which", "a", "here", "粥多少钱？", factArgs{Kind: "dish", Name: "粥"})
	if a.Kind != "clarification" {
		t.Fatal(a)
	}
	a = ask("resolve", "a", "here", "我问食堂那家", factArgs{Kind: "dish", Name: "粥"})
	if a.Kind != "answer" || !strings.Contains(a.Text, "15.00") || strings.Contains(a.Text, "南苑") {
		t.Fatal(a)
	}
	a = ask("", "a", "here", "我还想问南苑那家几点营业？", factArgs{Kind: "hours", Name: "南苑"})
	if !strings.Contains(a.Text, "南苑") || strings.Contains(a.Text, "11:00") {
		t.Fatal(a)
	}
	a = ask("hours", "a", "here", "那家中午几点营业？", factArgs{Kind: "hours"})
	if a.Kind != "answer" || !strings.Contains(a.Text, "11:00") {
		t.Fatal(a)
	}
	q := "食堂和南苑几点营业？"
	a = ask("ask-both", "a", "here", q, factArgs{Kind: "hours", Name: "食堂"})
	if a.Kind != "clarification" {
		t.Fatal(a)
	}
	a = ask("", "a", "here", "食堂", factArgs{Kind: "hours", Name: "食堂"})
	if a.Kind != "answer" || !strings.Contains(a.Text, "食堂") {
		t.Fatal(a)
	}
	for _, group := range [][2]string{{"a", "new"}, {"b", "here"}} {
		a = ask("", group[0], group[1], "那家中午几点营业？", factArgs{Kind: "hours", Name: "食堂"})
		if a.Kind != "clarification" || strings.Contains(a.Text, "11:00") {
			t.Fatal(a)
		}
	}
}

func TestDialogFactsRequireCompleteName(t *testing.T) {
	db := foodDB(t)
	for _, q := range []string{"海鲜米粥多少钱？", "小米粥多少钱？", "粥套餐多少钱？", "学校哪家有海鲜粥？", "食堂的海鲜粥多少钱？", "南食堂几点营业？"} {
		args := factArgs{Kind: "dish", Name: "粥"}
		if strings.Contains(q, "营业") {
			args = factArgs{Kind: "hours", Name: "食堂"}
		}
		a, err := dialogFacts(t.Context(), db, Request{UserID: "b", Text: q}, args, friday())
		if err != nil || a.Kind != "clarification" || len(a.Sources) != 0 || strings.Contains(a.Text, "15.00") || strings.Contains(a.Text, "11:00") {
			t.Errorf("%s: %+v, %v", q, a, err)
		}
	}
}
