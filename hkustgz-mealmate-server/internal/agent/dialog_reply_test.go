package agent

import (
	"strings"
	"testing"
)

func TestDirectReplyGrounding(t *testing.T) {
	for _, tc := range []struct {
		kind, query, text string
		ok                bool
	}{
		{"answer", "你好", "你好！今天想吃点什么？", true},
		{"clarification", "今天不知道吃啥，有点想吃面", "你想哪一餐吃面？", true},
		{"answer", "学校哪家有牛肉面？", "北食堂的牛肉面只要十二元。", false},
		{"answer", "你好", "红烧牛肉面在北食堂，很适合你。", false},
		{"clarification", "你好", "北食堂的牛肉面不含花生，要试试吗？", false},
		{"answer", "第二个在哪？", "你好！", false},
		{"answer", "午饭15元以内吃什么", "好的。", false},
	} {
		if ok := directReplyOK(tc.kind, tc.query, tc.text); ok != tc.ok {
			t.Errorf("%s / %s: got %t", tc.query, tc.text, ok)
		}
	}
}

func TestCasualChatAndClarificationHaveNoPhraseWhitelist(t *testing.T) {
	for _, tc := range []struct{ kind, query, text string }{
		{"clarification", "有点想吃面", "想嗦面啦，打算啥时候去吃呀"},
		{"answer", "我明天要面试", "面试前紧张很正常。最担心哪一部分？"},
		{"answer", "你好", "🙂 " + strings.Repeat("欢迎来坐坐。", 80)},
	} {
		if !directReplyOK(tc.kind, tc.query, tc.text) {
			t.Fatal(tc)
		}
	}
	if directReplyOK("answer", "你好", "米饭没有价格。") {
		t.Fatal("unverified menu fact")
	}
}

func TestModelCannotDisguiseFactsAsSocialSpeech(t *testing.T) {
	for _, tc := range []struct{ q, text string }{
		{"你好", "你推荐的餐厅今天没有米饭。"},
		{"午饭15元以内吃面", "这不是我的服务范围。"},
		{"15元以内推荐吃什么", "你好！"},
	} {
		if directReplyOK("answer", tc.q, tc.text) {
			t.Fatal(tc)
		}
	}
}
