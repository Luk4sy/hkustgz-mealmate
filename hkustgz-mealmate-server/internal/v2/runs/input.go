package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

// State is the original adapter/queue status. Delivery describes the strongest
// evidence for this input, including whether any request containing it returned
// a complete provider response. Neither state measures model comprehension.
type InputState struct {
	Seq      int    `json:"seq"`
	State    string `json:"state"`
	Delivery string `json:"delivery_state"`
}

func inputState(seq int, stored string) InputState {
	state := InputState{Seq: seq, State: "applied", Delivery: stored}
	switch stored {
	case "queued":
		state.State, state.Delivery = "queued", "accepted"
	case "undelivered":
		state.State = "undelivered"
	case "applied":
		// A pre-review Run recorded only local dispatch, with no response witness.
		state.Delivery = "uncertain"
	}
	return state
}

func inputPayload(seq int, stored string) object {
	s := inputState(seq, stored)
	return object{"input_seq": seq, "state": s.State, "delivery_state": s.Delivery}
}

// Old a30e4a2 events remain immutable on disk. Project the same conservative
// delivery_state when replaying their public stream as in snapshots and history.
func projectLegacyInputEvent(e *Event) error {
	if e.Kind != "input_state" && e.Kind != "accepted" {
		return nil
	}
	var payload object
	if err := json.Unmarshal([]byte(e.Data), &payload); err != nil {
		return err
	}
	if _, ok := payload["delivery_state"]; ok {
		return nil
	}
	state, _ := payload["state"].(string)
	if e.Kind == "accepted" {
		state = "queued"
		payload["input_seq"] = 1
		payload["state"] = state
	}
	payload["delivery_state"] = inputState(0, state).Delivery
	raw, err := json.Marshal(payload)
	e.Data = string(raw)
	return err
}

// Move only inputs for which new evidence exists. A zero revision includes all
// inputs on terminal cleanup. A confirmed response is never downgraded when a
// later model request fails.
func transitionInputs(ctx context.Context, tx *sql.Tx, runID string, rev int, from, to string) error {
	rows, err := tx.QueryContext(ctx, `UPDATE v2_input SET state=? WHERE run_id=? AND state=? AND (?=0 OR seq<=?) RETURNING seq`, to, runID, from, rev, rev)
	if err != nil {
		return err
	}
	var seqs []int
	for rows.Next() {
		var seq int
		if err := rows.Scan(&seq); err != nil {
			rows.Close()
			return err
		}
		seqs = append(seqs, seq)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.Sort(seqs)
	for _, seq := range seqs {
		if err := emit(ctx, tx, runID, "input_state", inputPayload(seq, to)); err != nil {
			return err
		}
	}
	return nil
}

func (l *live) ResponseReceived(ctx context.Context, s rt.Step) error {
	return transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		return transitionInputs(ctx, tx, l.id, s.Rev, "dispatched", "response_received")
	})
}
