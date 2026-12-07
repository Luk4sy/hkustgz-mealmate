package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func TestDialogMealContinuity(t *testing.T) {
	db := foodDB(t)
	ctx := t.Context()
	conv, err := conversation.Create(ctx, db, "a")
	if err != nil {
		t.Fatal(err)
	}
	now := friday()
	start := func(text string) (dialogContext, *mealTurn) {
		t.Helper()
		turn, _, err := conversation.Accept(ctx, db, "a", conv.ID, text, text)
		if err != nil {
			t.Fatal(err)
		}
		in := Request{UserID: "a", ConversationID: conv.ID, RequestID: turn.RequestID, Text: text, MealSearchChange: &conversation.MealSearchChange{}}
		d, err := loadDialogContext(ctx, db, in, now)
		if err != nil {
			t.Fatal(err)
		}
		return d, &mealTurn{db: db, in: in, now: now}
	}
	finish := func(d dialogContext, turn *mealTurn, kind string, cards []card) {
		t.Helper()
		if cards != nil {
			turn.saveSearch(cards)
		}
		d.finish(turn, kind)
		reply := "上一轮回复"
		if turn.in.Text == "今天不知道吃啥，有点想吃面。" {
			reply = "这次想哪一餐吃面？"
		}
		b, err := json.Marshal(answer{Kind: kind, Text: reply, Cards: cards})
		if err != nil {
			t.Fatal(err)
		}
		if err := conversation.CompleteWithMealSearch(ctx, db, turn.in.RequestID, b, *turn.in.MealSearchChange); err != nil {
			t.Fatal(err)
		}
	}
	d, turn := start("今天不知道吃啥，有点想吃面。")
	if err := d.bindSearch(turn, menuArgs{}); err != nil || turn.criteria.keyword != "面" || !turn.criteria.at.Equal(now) {
		t.Fatal("casual meal should use current time", err)
	}
	firstSource := turn.in.RequestID
	finish(d, turn, "clarification", nil)
	for i := 0; i < 10; i++ {
		d, turn = start(strings.Repeat("你好", i+1))
		finish(d, turn, "answer", nil)
	}
	d, turn = start("就午饭，十五块以内。")
	if !strings.Contains(d.prompt(), "这次想哪一餐吃面？") || !strings.Contains(d.prompt(), "喜欢清淡") {
		t.Fatal(d.prompt())
	}
	budget15 := "15"
	if err := d.bindSearch(turn, menuArgs{Budget: &budget15}); err != nil {
		t.Fatal(err)
	}
	if c := turn.criteria; c.meal != "lunch" || c.keyword != "面" || c.budget == nil || *c.budget != 15 || c.at.Hour() != 12 {
		t.Fatal(c)
	}
	finish(d, turn, "recommendation", []card{{FoodID: "f", Name: "头一碗"}, {FoodID: "g", Name: "第二碗"}})
	saved, err := conversation.ReadMealSearch(ctx, db, "a", conv.ID)
	if err != nil || saved == nil || saved.Origins["keyword"] != firstSource || saved.Origins["budget"] != turn.in.RequestID || saved.Origins["meal"] != turn.in.RequestID {
		t.Fatal(saved, err)
	}
	d, turn = start("那换成饭吧，钱还是刚才那么多。")
	prompt := d.prompt()
	if strings.Index(prompt, "头一碗") < 0 || strings.Index(prompt, "第二碗") < strings.Index(prompt, "头一碗") {
		t.Fatal(prompt)
	}
	wrong := "20"
	if err := d.bindSearch(turn, menuArgs{Budget: &wrong}); err == nil {
		t.Fatal("accepted invented increase")
	}
	if err := d.bindSearch(turn, menuArgs{}); err != nil {
		t.Fatal(err)
	}
	if c := turn.criteria; c.meal != "lunch" || c.keyword != "饭" || c.budget == nil || *c.budget != 15 || len(turn.seen) != 0 {
		t.Fatal(c, turn.seen)
	}
	finish(d, turn, "recommendation", []card{{FoodID: "rice"}})
	d, turn = start("明天早餐再说，刚才那家几点营业？")
	if err := d.bindSearch(turn, menuArgs{}); err == nil {
		t.Fatal("searched on hours question")
	}
	finish(d, turn, "clarification", nil)
	d, turn = start("换一批")
	if err := d.bindSearch(turn, menuArgs{}); err != nil || !turn.nextBatch || !turn.seen["rice"] || turn.criteria.keyword != "饭" {
		t.Fatal(turn, err)
	}
	finish(d, turn, "no_results", nil)
	d, turn = start("还是吃面，最多二十块")
	budget20 := "20"
	if err := d.bindSearch(turn, menuArgs{Budget: &budget20}); err != nil || turn.criteria.budget == nil || *turn.criteria.budget != 20 {
		t.Fatal(turn, err)
	}
	finish(d, turn, "recommendation", []card{{FoodID: "new"}})
	d, turn = start("再贵一点也行")
	if err := d.bindSearch(turn, menuArgs{}); err == nil {
		t.Fatal("accepted unknown new ceiling")
	}
	finish(d, turn, "clarification", nil)
	d, turn = start("我明天早餐想吃牛肉面")
	if err := d.bindSearch(turn, menuArgs{}); err == nil {
		t.Fatal("searched today's menu for tomorrow")
	}
	finish(d, turn, "clarification", nil)
	d, turn = start("再换一批")
	if err := d.bindSearch(turn, menuArgs{}); err == nil {
		t.Fatal("old lunch survived new meal")
	}
}

func TestDialogChecksEntireUtterance(t *testing.T) {
	now := friday()
	for _, tc := range []struct{ text, raw, kind string }{
		{"现在来点面", "{}", "ok"},
		{"15 元以内推荐点吃的", `{"max_budget_yuan":"15"}`, "ok"},
		{"午饭15元以内吃面", `{"max_budget_yuan":"16"}`, "clarification"},
		{"午饭15元以内吃面", `{"max_budget_yuan":"cat"}`, "error"},
		{"中午不吃花生、对虾", `{"exclusions":["不吃花生"]}`, "clarification"},
		{"中午我对花生似乎过敏", `{}`, "clarification"},
		{"中午我对花生过敏？", `{}`, "clarification"},
		{"中午想吃面，别放花生", `{"meal":"lunch","keyword":"面","exclusions":["别放花生"]}`, "restricted"},
		{"来碗面，至少十五块", `{"keyword":"面","max_budget_yuan":"15"}`, "clarification"},
		{"明天吃面", `{"keyword":"面"}`, "clarification"},
		{"便宜点", `{}`, "clarification"},
		{"中午想来碗面，手头就十五块", `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`, "ok"},
		{"中午想来碗面，手头就十五块", `{"meal":"lunch","keyword":"面"}`, "clarification"},
		{"中午想来碗面，手头就十五块", `{}`, "clarification"},
		{"午饭15元以内吃面", `{}`, "ok"},
		{"中午吃面就行，别超过十五块钱，我对花生过敏", `{"meal":"lunch","keyword":"面","max_budget_yuan":"15","exclusions":["我对花生过敏"]}`, "restricted"},
	} {
		t.Run(tc.text+tc.raw, func(t *testing.T) {
			var a menuArgs
			if err := json.Unmarshal([]byte(tc.raw), &a); err != nil {
				t.Fatal(err)
			}
			turn := mealTurn{in: Request{Text: tc.text}, now: now}
			d := dialogContext{current: tc.text, now: now}
			err := d.bindSearch(&turn, a)
			kind := "ok"
			if err != nil {
				if out, ok := err.(*menuOutcome); ok {
					kind = out.kind
				} else {
					kind = "error"
				}
			} else if len(turn.exclusions) > 0 {
				kind = "restricted"
			}
			if kind != tc.kind {
				t.Fatalf("got %s %v", kind, err)
			}
			if tc.text == "15 元以内推荐点吃的" && (turn.criteria.budget == nil || *turn.criteria.budget != 15 || !turn.criteria.at.Equal(now)) {
				t.Fatal(turn.criteria)
			}
		})
	}
}

func TestDialogExpiryAndOwner(t *testing.T) {
	db := foodDB(t)
	ctx := t.Context()
	conv, _ := conversation.Create(ctx, db, "a")
	a, _, _ := conversation.Accept(ctx, db, "a", conv.ID, "p", "想吃面")
	in := Request{UserID: "a", ConversationID: conv.ID, RequestID: a.RequestID, Text: "想吃面", MealSearchChange: &conversation.MealSearchChange{}}
	d, err := loadDialogContext(ctx, db, in, friday())
	if err != nil {
		t.Fatal(err)
	}
	d.finish(&mealTurn{in: in, now: friday()}, "clarification")
	if err := conversation.CompleteWithMealSearch(ctx, db, a.RequestID, json.RawMessage(`{"kind":"clarification","text":"想吃哪一餐？"}`), *in.MealSearchChange); err != nil {
		t.Fatal(err)
	}
	wrong := Request{UserID: "b", ConversationID: conv.ID, Text: "午饭"}
	other, err := loadDialogContext(ctx, db, wrong, friday())
	if err == nil && (strings.Contains(other.prompt(), "想吃面") || strings.Contains(other.prompt(), "喜欢清淡")) {
		t.Fatal(other.prompt())
	}
	tomorrow := friday().Add(24 * time.Hour)
	in.Text = "午饭"
	later, err := loadDialogContext(ctx, db, in, tomorrow)
	if err != nil {
		t.Fatal(err)
	}
	turn := mealTurn{in: in, now: tomorrow}
	if err := later.bindSearch(&turn, menuArgs{}); err != nil || turn.criteria.keyword != "" {
		t.Fatal(err, turn.criteria)
	}
}

func TestDialogResolvesSupportedParaphrases(t *testing.T) {
	now := friday()
	cap := 15.0
	for _, tc := range []struct {
		text, meal, keyword string
		budget              float64
		state               bool
		wantClarify         bool
	}{
		{"今天不知道吃什么，有点想吃面。", "", "面", -1, false, false},
		{"午餐吧，预算十五块封顶。", "lunch", "", 15, false, false},
		{"中午那顿，控制在十五元以内就好。", "lunch", "", 15, false, false},
		{"这顿想吃面，帮我推荐一下。", "", "面", -1, false, false},
		{"那改吃米饭吧，预算照旧。", "lunch", "饭", 15, true, false},
		{"中午来碗面，不要超过十五块。", "lunch", "面", 15, false, false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			d := dialogContext{current: tc.text, now: now}
			if tc.state {
				d.state = &conversation.MealSearch{At: now, Meal: "lunch", Keyword: "面", Budget: &cap, Seen: map[string]bool{"old": true}}
			}
			turn := mealTurn{now: now, in: Request{Text: tc.text}}
			args := menuArgs{}
			if strings.Contains(tc.text, "十五") {
				v := "15"
				args.Budget = &v
			}
			err := d.bindSearch(&turn, args)
			if (err != nil) != tc.wantClarify {
				t.Fatal(err, turn.criteria)
			}
			if tc.wantClarify {
				return
			}
			c := turn.criteria
			if c.meal != tc.meal || c.keyword != tc.keyword || (tc.budget < 0) != (c.budget == nil) || c.budget != nil && *c.budget != tc.budget {
				t.Fatal(c)
			}
		})
	}
}

func TestDialogDoesNotCommitPartialInterpretation(t *testing.T) {
	db := foodDB(t)
	ctx := t.Context()
	conv, err := conversation.Create(ctx, db, "a")
	if err != nil {
		t.Fatal(err)
	}
	text := "不想吃面，我不确定自己是否花生过敏"
	accepted, _, err := conversation.Accept(ctx, db, "a", conv.ID, "one", text)
	if err != nil {
		t.Fatal(err)
	}
	in := Request{UserID: "a", ConversationID: conv.ID, RequestID: accepted.RequestID, Text: text, MealSearchChange: &conversation.MealSearchChange{}}
	d, err := loadDialogContext(ctx, db, in, friday())
	if err != nil {
		t.Fatal(err)
	}
	d.finish(&mealTurn{in: in}, "clarification")
	if err := conversation.CompleteWithMealSearch(ctx, db, in.RequestID, json.RawMessage(`{"kind":"clarification","text":"确认本餐忌口？"}`), *in.MealSearchChange); err != nil {
		t.Fatal(err)
	}
	p, err := conversation.ReadPendingMeal(ctx, db, "a", conv.ID)
	if err != nil || p == nil || p.Conditions.Keyword != "" || !strings.Contains(p.Unresolved, "花生") {
		t.Fatal(p, err)
	}
}

func TestDialogNewMealOrRelatedQuestion(t *testing.T) {
	for _, tc := range []struct {
		text    string
		newMeal bool
	}{
		{"明早我想吃面", true}, {"早餐我想留到明天吃面", true}, {"明天早餐还是吃牛肉面吧", true},
		{"明早再说，我想知道刚才那家几点营业？", false}, {"明天早餐想吃牛肉面的那家多少钱？", false},
		{"明早吃什么先不管，那个面在哪？", false},
	} {
		d := dialogContext{now: friday(), current: tc.text, state: &conversation.MealSearch{Meal: "lunch", At: friday()}}
		if got := d.explicitNewMeal(); got != tc.newMeal {
			t.Errorf("%q new meal=%t", tc.text, got)
		}
	}
}

func TestDialogRetainsUnresolvedMealAndIndependentConditions(t *testing.T) {
	db := foodDB(t)
	ctx := t.Context()
	cv, err := conversation.Create(ctx, db, "a")
	if err != nil {
		t.Fatal(err)
	}
	start := func(text string) (dialogContext, *mealTurn) {
		t.Helper()
		accepted, _, err := conversation.Accept(ctx, db, "a", cv.ID, text, text)
		if err != nil {
			t.Fatal(err)
		}
		in := Request{UserID: "a", ConversationID: cv.ID, RequestID: accepted.RequestID, Text: text, MealSearchChange: &conversation.MealSearchChange{}}
		d, err := loadDialogContext(ctx, db, in, friday())
		if err != nil {
			t.Fatal(err)
		}
		return d, &mealTurn{in: in, now: friday()}
	}
	finish := func(d dialogContext, m *mealTurn) {
		t.Helper()
		d.finish(m, "clarification")
		if err := conversation.CompleteWithMealSearch(ctx, db, m.in.RequestID, json.RawMessage(`{"kind":"clarification","text":"请确认本餐条件？"}`), *m.in.MealSearchChange); err != nil {
			t.Fatal(err)
		}
	}
	d, m := start("想吃面，最多十五元，少油。")
	first := m.in.RequestID
	finish(d, m)
	d, m = start("就午饭。")
	if d.pending == nil || d.pending.Conditions.Budget == nil || *d.pending.Conditions.Budget != 15 || d.pending.Conditions.Keyword != "面" || d.pending.Conditions.Origins["budget"] != first {
		t.Fatalf("lost independently stated criteria: %+v", d.pending)
	}
	if e := d.bindSearch(m, menuArgs{}); e == nil || !strings.Contains(e.Error(), "少油") {
		t.Fatalf("unresolved oil: %v", e)
	}
	finish(d, m)
	d, m = start("我不确定自己是否花生过敏")
	finish(d, m)
	d, m = start("不吃虾")
	if e := d.bindSearch(m, menuArgs{Exclusions: []string{"不吃虾"}}); e == nil {
		t.Fatal("a different ingredient cleared pending oil and peanut")
	}
	finish(d, m)
	d, m = start("现在来点面")
	if d.pending == nil || !strings.Contains(d.pending.Unresolved, "少油") || !strings.Contains(d.pending.Unresolved, "花生") || d.pending.Conditions.Meal != "lunch" || d.pending.Conditions.Budget == nil || *d.pending.Conditions.Budget != 15 {
		t.Fatal(d.pending)
	}
}

func TestDialogCurrentTimeOnlyFixedByExplicitMealOrBatch(t *testing.T) {
	morning := time.Date(2026, 11, 20, 9, 0, 0, 0, campusTime)
	midday := morning.Add(3 * time.Hour)
	for _, tc := range []struct {
		text, meal string
		pending    bool
		want       time.Time
	}{
		{"现在来点面", "", true, midday}, {"现在来点面", "", false, midday}, {"换一批", "", false, morning}, {"现在来点面", "breakfast", true, morning},
	} {
		s := conversation.MealSearch{At: morning, Meal: tc.meal, Keyword: "面", Seen: map[string]bool{"f": true}}
		d := dialogContext{now: midday, current: tc.text}
		if tc.pending {
			d.pending = &conversation.PendingMeal{Conditions: s}
		} else {
			d.state = &s
		}
		m := mealTurn{now: midday, in: Request{Text: tc.text}}
		if err := d.bindSearch(&m, menuArgs{}); err != nil || !m.criteria.at.Equal(tc.want) {
			t.Fatalf("pending=%t meal=%q text=%q at=%s want %s err=%v", tc.pending, tc.meal, tc.text, m.criteria.at, tc.want, err)
		}
	}
}

func TestDialogOnlyExplicitlyWithdrawnClauseCanBeDropped(t *testing.T) {
	cap := 15.0
	pending := &conversation.PendingMeal{Unresolved: "少油。", Conditions: conversation.MealSearch{At: friday(), Meal: "lunch", Budget: &cap, Keyword: "面"}}
	for _, tc := range []struct {
		unknown, speech string
		allow           bool
	}{
		{"少油。", "这餐不用考虑少油。", true},
		{"少油。", "不用考虑少。", false},
		{"少油。", "不用考虑少油？", false},
		{"少油。\n花生好像过敏", "不用考虑少油。", false},
	} {
		pending.Unresolved = tc.unknown
		d := dialogContext{now: friday(), current: tc.speech, pending: pending}
		m := mealTurn{}
		err := d.bindSearch(&m, menuArgs{})
		if (err == nil) != tc.allow {
			t.Fatalf("%s %s: %v", tc.unknown, tc.speech, err)
		}
		if tc.allow && (m.criteria.keyword != "面" || m.criteria.budget == nil || *m.criteria.budget != 15) {
			t.Fatal(m.criteria)
		}
	}
}

func TestDialogUnknownWithinOneClauseCannotBeForgotten(t *testing.T) {
	db := foodDB(t)
	ctx := t.Context()
	for _, tc := range []struct {
		first string
		block bool
	}{{"想吃少油的面", true}, {"我想吃点东西", false}} {
		cv, err := conversation.Create(ctx, db, "a")
		if err != nil {
			t.Fatal(err)
		}
		accepted, _, err := conversation.Accept(ctx, db, "a", cv.ID, "one", tc.first)
		if err != nil {
			t.Fatal(err)
		}
		in := Request{UserID: "a", ConversationID: cv.ID, RequestID: accepted.RequestID, Text: tc.first, MealSearchChange: &conversation.MealSearchChange{}}
		d, err := loadDialogContext(ctx, db, in, friday())
		if err != nil {
			t.Fatal(err)
		}
		d.finish(&mealTurn{in: in}, "clarification")
		if err := conversation.CompleteWithMealSearch(ctx, db, in.RequestID, json.RawMessage(`{"kind":"clarification","text":"请问哪一餐？"}`), *in.MealSearchChange); err != nil {
			t.Fatal(err)
		}
		in.Text = "午饭"
		d, err = loadDialogContext(ctx, db, in, friday())
		if err != nil {
			t.Fatal(err)
		}
		if e := d.bindSearch(&mealTurn{in: in}, menuArgs{}); (e != nil) != tc.block {
			t.Fatalf("%s %v", tc.first, e)
		}
	}
}

func TestIndependentDinnerClauses(t *testing.T) {
	d := dialogContext{current: "我要吃晚餐了，给我推荐一顿晚餐", now: friday()}
	dinner := "dinner"
	tr := mealTurn{now: d.now}
	if err := d.bindSearch(&tr, menuArgs{Meal: &dinner}); err != nil || tr.criteria.meal != dinner {
		t.Fatalf("%+v: %v", tr.criteria, err)
	}
	d.current = "我要吃晚餐了，但是少油"
	f, unknown := partialSpeech(d.current)
	if f.meal != dinner || len(unknown) != 1 || !strings.Contains(unknown[0], "少油") {
		t.Fatal(f, unknown)
	}
	d.current = "早饭还是晚餐？"
	if d.bindSearch(&tr, menuArgs{Meal: &dinner}) == nil {
		t.Fatal("accepted conflicting meals")
	}
}

func TestPendingMealKeepsLimitsInsteadOfOrderFraming(t *testing.T) {
	d := dialogContext{current: "求晚饭灵感，预算十元，少油", now: friday()}
	f, extra, keep := d.pendingSpeech(d.current, "clarification", false)
	if !keep || f.budget == nil || *f.budget != 10 || len(extra) != 1 || extra[0] != "少油" {
		t.Fatalf("%+v %v", f, extra)
	}
}
