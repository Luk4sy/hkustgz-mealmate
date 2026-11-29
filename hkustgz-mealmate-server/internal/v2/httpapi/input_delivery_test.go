package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestInputDeliveryState(t *testing.T) {
	t.Run("response_witness_and_queued_cancellation", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		first := receive(t, m.requests)
		assertInputViews(t, f, "dispatched")
		accepted := f.input(t, "two", 202)
		if accepted["delivery_state"] != "accepted" {
			t.Fatalf("append returned %v", accepted)
		}
		assertInputViews(t, f, "dispatched", "accepted")
		first.send(call("one", "calculator", add))
		receive(t, m.requests)
		assertInputViews(t, f, "response_received", "dispatched")
		f.input(t, "three", 202)
		f.json(t, "POST", "/runs/"+f.id+"/cancel", "{}", 200)
		f.end(t, "cancelled")
		assertInputViews(t, f, "response_received", "uncertain", "undelivered")
		replay := f.input(t, "two", 202)
		if replay["state"] != "applied" || replay["delivery_state"] != "uncertain" {
			t.Fatal(replay)
		}
		transitions := inputTransitions(t, f)
		for i, want := range [][]string{{"accepted", "dispatched", "response_received"}, {"accepted", "dispatched", "uncertain"}, {"accepted", "undelivered"}} {
			if !slices.Equal(transitions[i+1], want) {
				t.Fatal(i+1, transitions[i+1], want)
			}
		}
	})
	t.Run("provider_error_after_dispatch", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		req := receive(t, m.requests)
		req.reply <- &model.Response{Error: &model.ResponseError{Message: "fixture failure"}}
		f.end(t, "failed")
		assertInputViews(t, f, "uncertain")
		if got := inputTransitions(t, f)[1]; !slices.Equal(got, []string{"accepted", "dispatched", "uncertain"}) {
			t.Fatal(got)
		}
	})
	t.Run("malformed_provider_frame_has_no_response_witness", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		req := receive(t, m.requests)
		req.reply <- &model.Response{Done: true, Choices: []model.Choice{{}}}
		f.end(t, "failed")
		assertInputViews(t, f, "uncertain")
	})
	t.Run("incomplete_envelope_cannot_dispatch_a_tool", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{ModelLimit: 1})
		f.start(t)
		req := receive(t, m.requests)
		msg := model.NewAssistantMessage("")
		msg.ToolCalls = []model.ToolCall{call("unconfirmed", "calculator", add)}
		reason := "tool_calls"
		req.reply <- &model.Response{Object: model.ObjectTypeChatCompletion, Done: false, Choices: []model.Choice{{Message: msg, FinishReason: &reason}}}
		s := f.end(t, "failed")
		if s["error_code"] != "invalid_model_response" || s["tool_proposals"] != 1.0 {
			t.Fatal(s)
		}
		assertInputViews(t, f, "uncertain")
		var n int
		if err := f.db.QueryRow("SELECT COUNT(*) FROM v2_observation").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	})
	t.Run("complete_model_answer_before_business_rejection", func(t *testing.T) {
		m := newModel()
		f := setup(t, m, rt.Config{})
		f.start(t)
		receive(t, m.requests).send()
		f.end(t, "failed")
		assertInputViews(t, f, "response_received")
		if got := inputTransitions(t, f)[1]; !slices.Equal(got, []string{"accepted", "dispatched", "response_received"}) {
			t.Fatal(got)
		}
	})
}

func assertInputViews(t *testing.T, f *fixture, want ...string) {
	t.Helper()
	snapshot := f.json(t, "GET", "/runs/"+f.id, "", 200)
	hist := f.json(t, "GET", "/conversations/"+f.conversation+"/messages", "", 200)
	for name, items := range map[string]any{"snapshot": snapshot["inputs"], "history": hist["messages"]} {
		array, ok := items.([]any)
		if !ok {
			t.Fatalf("%s has no input status list: %v", name, items)
		}
		var got []string
		for _, entry := range array {
			item := entry.(map[string]any)
			if name == "history" && item["role"] != "user" {
				continue
			}
			seq, _ := item["seq"].(float64)
			if name == "history" {
				seq, _ = item["input_seq"].(float64)
			}
			state, _ := item["delivery_state"].(string)
			if int(seq) != len(got)+1 || state == "" {
				t.Fatalf("%s input lacks identified delivery state: %v", name, item)
			}
			got = append(got, state)
		}
		if !slices.Equal(want, got) {
			t.Fatalf("%s: want %v, got %v", name, want, got)
		}
	}
}

func inputTransitions(t *testing.T, f *fixture) map[int][]string {
	t.Helper()
	resp := f.req(t, "GET", "/runs/"+f.id+"/events", "")
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	states := map[int][]string{}
	for _, frame := range strings.Split(string(raw), "\n\n") {
		if !strings.Contains(frame, "event: accepted\n") && !strings.Contains(frame, "event: input_state\n") {
			continue
		}
		_, data, _ := strings.Cut(frame, "data: ")
		var input struct {
			Seq      int    `json:"input_seq"`
			Delivery string `json:"delivery_state"`
		}
		if err := json.Unmarshal([]byte(data), &input); err != nil {
			t.Fatal(err)
		}
		if input.Delivery == "" {
			t.Fatalf("SSE event omitted input outcome: %s", frame)
		}
		states[input.Seq] = append(states[input.Seq], input.Delivery)
	}
	return states
}

func TestInputDeliveryHTTPFailure(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, `{"error":{"message":"upstream unavailable"}}`)
	}))
	defer stub.Close()
	f := setup(t, rt.NewProvider("local", "local", stub.URL, stub.Client(), 0), rt.Config{})
	f.start(t)
	s := f.end(t, "failed")
	if s["http_attempts"] != 1.0 || s["error_code"] != "provider_error" {
		t.Fatal(s)
	}
	assertInputViews(t, f, "uncertain")
	if got := inputTransitions(t, f)[1]; !slices.Equal(got, []string{"accepted", "dispatched", "uncertain"}) {
		t.Fatal(got)
	}
}

func TestInputDeliveryLegacyProjection(t *testing.T) {
	f := setup(t, newModel(), rt.Config{})
	f.id = "old-run"
	// Reproduce the ABI of a30e4a2: an applied row and a persisted event without a delivery witness.
	_, err := f.db.Exec(`INSERT INTO v2_run(id,conversation,client_id,status,accepted_rev,applied_rev,error_code) VALUES(?,?,'req','failed',1,1,'provider_error')`, f.id, f.conversation)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.db.Exec(`INSERT INTO v2_input VALUES(?,1,'req','ticket','fixture','applied')`, f.id)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range []struct{ kind, data string }{{"accepted", `{}`}, {"input_state", `{"state":"applied","input_seq":1}`}, {"done", `{"status":"failed"}`}} {
		_, err = f.db.Exec("INSERT INTO v2_event VALUES(?,?,?,?)", f.id, i+1, e.kind, e.data)
		if err != nil {
			t.Fatal(err)
		}
	}
	assertInputViews(t, f, "uncertain")
	if got := inputTransitions(t, f)[1]; !slices.Equal(got, []string{"accepted", "uncertain"}) {
		t.Fatal(got)
	}
}
