package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// AF-AT15/17. Keep the exact old reference across failure, pages and replay.
func TestHistoryKeepsFailedCardReference(t *testing.T) {
	d := followupMenu(t)
	path := "conversations/" + d.conv
	var first conversation.Turn
	if w := d.request("GET", path+"/requests/first", d.token, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil {
		t.Fatal(w.Body)
	}
	d.send("price", "第二个多少钱？", "answer", askTool("lookup_fact", `{"kind":"snapshot","positions":[2]}`))
	d.send("switch", "换一家", "recommendation", askTool("search_menu", "{}"), say(`{"variant_ids":["unknown-v"]}`))
	d.sql("UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',20) WHERE id='r4'")
	ref := conversation.CardRef{MessageID: first.AssistantMessage, RestaurantID: "r", FoodID: "r4", VariantID: "r4-v"}
	const question = "这个当时多少钱？"
	payload := func(id string, ref conversation.CardRef) string {
		raw, err := json.Marshal(map[string]any{"client_message_id": id, "text": question, "card_ref": ref})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	d.model.scripts <- func(context.Context, *model.Request) (model.Message, error) {
		return model.Message{}, errors.New("controlled provider failure")
	}
	body := payload("ask-old", ref)
	stream := d.request("POST", path+"/messages", d.token, body)
	if stream.Code != 200 || !strings.Contains(stream.Body.String(), `"status":"failed"`) || len(d.model.prompts) != 1 {
		t.Fatal(stream.Body)
	}
	<-d.model.prompts
	read := d.request("GET", path+"/requests/ask-old", d.token, "")
	replay := d.request("POST", path+"/messages", d.token, body)
	var turn conversation.Turn
	if read.Code != 200 || replay.Code != 200 || read.Body.String() != replay.Body.String() ||
		json.Unmarshal(read.Body.Bytes(), &turn) != nil || turn.Status != "failed" || len(d.model.prompts) != 0 {
		t.Fatalf("read=%s replay=%s", read.Body, replay.Body)
	}
	other := conversation.CardRef{MessageID: first.AssistantMessage, RestaurantID: "n", FoodID: "n2", VariantID: "n2-v"}
	if w := d.request("POST", path+"/messages", d.token, payload("ask-old", other)); w.Code != 409 || !strings.Contains(w.Body.String(), "idempotency_conflict") {
		t.Fatal(w.Code, w.Body)
	}

	// Use single-message pages to put the failed reply and original question
	// on different pages. An omitted field is distinct from card_ref:null.
	checked := map[string]bool{}
	list := path + "/messages?limit=1"
	for range 8 {
		w := d.request("GET", list, d.token, "")
		var page struct {
			Items []struct {
				ID   string          `json:"message_id"`
				Text string          `json:"text"`
				Ref  json.RawMessage `json:"card_ref"`
			} `json:"items"`
			Next *string `json:"next_cursor"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 {
			t.Fatalf("page %s: %d %s", list, w.Code, w.Body)
		}
		m := page.Items[0]
		checked[m.ID] = true
		if m.ID == turn.UserMessage {
			var got conversation.CardRef
			if json.Unmarshal(m.Ref, &got) != nil || got != ref || m.Text != question {
				t.Errorf("original failed question lost its reference: %s", w.Body)
			}
		} else if m.Ref != nil {
			t.Errorf("unexpected reference on %s: %s", m.ID, w.Body)
		}
		if page.Next == nil {
			break
		}
		list = path + "/messages?limit=1&cursor=" + url.QueryEscape(*page.Next)
	}
	for _, id := range []string{first.UserMessage, first.AssistantMessage, turn.UserMessage, turn.AssistantMessage} {
		if !checked[id] {
			t.Errorf("missing message %s", id)
		}
	}

	bob := d.login("b")
	for _, endpoint := range []string{"/messages", "/requests/ask-old"} {
		if w := d.request("GET", path+endpoint, bob, ""); w.Code != 404 || strings.Contains(w.Body.String(), ref.MessageID) {
			t.Fatal(w.Code, w.Body)
		}
	}
	d.newConversation()
	wrong := fmt.Sprintf("conversations/%s/messages", d.conv)
	if w := d.request("POST", wrong, d.token, payload("wrong-chat", ref)); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body)
	}
	d.model.replies <- askTool("lookup_fact", `{"kind":"snapshot"}`)
	retry := d.request("POST", path+"/messages", d.token, payload("ask-new", ref))
	if retry.Code != 200 || !strings.Contains(retry.Body.String(), `"status":"completed"`) ||
		!strings.Contains(retry.Body.String(), "14.00") || strings.Contains(retry.Body.String(), "20.00") ||
		strings.Contains(retry.Body.String(), turn.RequestID) || len(d.model.prompts) != 1 {
		t.Fatal(retry.Body)
	}
}
