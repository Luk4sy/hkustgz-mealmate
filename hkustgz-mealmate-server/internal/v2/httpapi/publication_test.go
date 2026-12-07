package httpapi_test

import (
	"encoding/json"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"io"
	"strings"
	"testing"
)

func TestRuntimeE1PublishedResultMatchesHistory(t *testing.T) {
	m := newModel()
	f := setup(t, m, rt.Config{})
	f.start(t)
	receive(t, m.requests).send(call("c", "calculator", add))
	q := receive(t, m.requests)
	q.send(finish("f", q.obs(t, "c")))
	snap := f.end(t, "completed")
	resp := f.req(t, "GET", "/runs/"+f.id+"/events", "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var result object
	for _, frame := range strings.Split(string(raw), "\n\n") {
		if !strings.Contains(frame, "event: result\n") {
			continue
		}
		_, data, _ := strings.Cut(frame, "data: ")
		if err := json.Unmarshal([]byte(data), &result); err != nil {
			t.Fatal(err)
		}
	}
	h := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	msgs := h["messages"].([]any)
	saved := msgs[len(msgs)-1].(map[string]any)
	if result["text"] != "12" || result["text"] != saved["text"] || result["text"] != snap["text"] || result["message_id"] == nil || result["message_id"] != saved["id"] || result["message_id"] != snap["message_id"] {
		t.Fatal(result, saved, snap)
	}
}
