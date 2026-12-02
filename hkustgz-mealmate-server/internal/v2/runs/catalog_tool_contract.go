package runs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

type catalogToolCall struct {
	Step          rt.Step
	ID            string
	Name          string
	Args          json.RawMessage
	RequireIntent bool
}

type catalogRejection string

func (e catalogRejection) Error() string { return string(e) }
func rejectCatalog(code string) error    { return catalogRejection(code) }

// A correction guides the model to reuse evidence already bound to its Run.
type catalogObservationCorrection struct {
	Field           string   `json:"field"`
	RejectedObsID   string   `json:"rejected_obs_id"`
	ObservedTool    string   `json:"observed_tool"`
	ObservedPurpose string   `json:"observed_purpose,omitempty"`
	RequiredTools   []string `json:"required_tools"`
	RequiredPurpose string   `json:"required_purpose,omitempty"`
	Hint            string   `json:"hint"`
}

func (*catalogObservationCorrection) Error() string { return "invalid_observation" }
func (*catalogObservationCorrection) Unwrap() error { return rejectCatalog("invalid_observation") }

type catalogReceipt struct {
	Status     string                        `json:"status"`
	ID         string                        `json:"obs_id,omitempty"`
	InputRev   int                           `json:"input_rev"`
	Data       json.RawMessage               `json:"data"`
	Code       string                        `json:"code,omitempty"`
	Warnings   []string                      `json:"warnings"`
	NextCursor *string                       `json:"next_cursor"`
	Correction *catalogObservationCorrection `json:"correction,omitempty"`
}

func decodeCatalogObject(raw json.RawMessage, dst any) error {
	if !json.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return rejectCatalog("invalid_arguments")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return rejectCatalog("invalid_arguments")
	}
	return nil
}

func catalogArgumentDigest(raw json.RawMessage) (string, error) {
	var fields map[string]any
	if err := decodeCatalogObject(raw, &fields); err != nil {
		return "", err
	}
	return catalogJSONDigest(fields)
}

func catalogJSONDigest(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func (l *live) executeCatalogTool(ctx context.Context, db *sql.DB, digest string, call catalogToolCall) (json.RawMessage, error) {
	var body json.RawMessage
	var err error
	if call.Name == "finish" {
		body, err = l.executeCatalogFinish(ctx, db, digest, call)
	} else {
		body, err = l.executeCatalogRead(ctx, db, digest, call)
	}
	var rejected catalogRejection
	if errors.As(err, &rejected) {
		var correction *catalogObservationCorrection
		errors.As(err, &correction)
		return json.Marshal(catalogReceipt{
			Status: "not_executed", InputRev: call.Step.Rev, Code: string(rejected),
			Data: json.RawMessage("{}"), Warnings: []string{}, Correction: correction,
		})
	}
	return body, err
}

func (l *live) executeCatalogRead(ctx context.Context, db *sql.DB, digest string, call catalogToolCall) (_ json.RawMessage, err error) {
	if call.RequireIntent && (call.Name == "search_dishes" || call.Name == "search_restaurants") {
		fields := []string{"purpose", "filter", "changes", "cursor", "limit", "intent"}
		if call.Name == "search_restaurants" {
			fields = append(fields, "restaurant_ids")
		}
		if err := catalogExactObject(call.Args, fields...); err != nil {
			return nil, err
		}
	}
	argsSHA, err := catalogArgumentDigest(call.Args)
	if err != nil {
		return nil, err
	}

	// A Run is single-tool, but Append and Cancel enter from HTTP.
	// Hold the existing gate only around local reads and writes.
	l.gate.Lock()
	defer l.gate.Unlock()
	run, err := l.catalogRun(ctx)
	if err != nil {
		return nil, err
	}
	prior, err := l.catalogObservationForCall(ctx, call.ID)
	if err != nil {
		return nil, err
	}
	if prior != nil {
		if prior.Tool != call.Name || prior.ArgsSHA != argsSHA || prior.Receipt.InputRev != call.Step.Rev {
			return nil, rejectCatalog("call_id_conflict")
		}
		if err := l.checkCatalogCall(ctx, call); err != nil {
			return nil, err
		}
		return json.Marshal(prior.Receipt)
	}
	if err := l.checkCatalogCall(ctx, call); err != nil {
		return nil, err
	}
	if run.Status != "running" {
		return nil, rejectCatalog("run_closed")
	}
	if run.Accepted != call.Step.Rev || run.Applied != call.Step.Rev {
		return nil, rejectCatalog("input_changed")
	}

	state, err := l.catalogConstraints(ctx, digest)
	if err != nil {
		return nil, err
	}
	// A declaration can inform this read before it commits. Only a durable
	// Observation establishes an immutable binding for the input revision.
	var intent *catalogBoundIntent
	if call.RequireIntent && (call.Name == "search_dishes" || call.Name == "search_restaurants") {
		var assessment struct {
			Intent *catalogIntentRequest `json:"intent"`
		}
		if json.Unmarshal(call.Args, &assessment) != nil {
			return nil, rejectCatalog("invalid_arguments")
		}
		var nextTaskScope string
		defer func() {
			if err != nil && ctx.Err() == nil {
				if persistErr := l.noteRejectedCatalogIntent(ctx, digest, intent, nextTaskScope, err); persistErr != nil {
					err = persistErr
				}
			}
		}()
		intent, err = l.prepareCatalogIntent(ctx, db, call, state, assessment.Intent)
		if err == nil {
			nextTaskScope = intent.changedTaskScope(state.Conditions)
		}
		if basisErr := l.noteCatalogReplacement(ctx, intent, nextTaskScope); basisErr != nil {
			return nil, basisErr
		}
		if err != nil {
			return nil, err
		}
	}
	var cursorInput struct {
		Cursor *string `json:"cursor"`
	}
	if json.Unmarshal(call.Args, &cursorInput) != nil {
		return nil, rejectCatalog("invalid_arguments")
	}
	var cursor catalogCursor
	if cursorInput.Cursor != nil {
		cursor, err = l.readCatalogCursor(ctx, *cursorInput.Cursor, call, digest, state.Version)
		if err != nil {
			return nil, err
		}
	}
	query, err := l.parseCatalogQuery(ctx, db, call, digest, state, intent)
	if err != nil {
		return nil, err
	}
	if query.Cursor != nil {
		if err := cursor.apply(&query); err != nil {
			return nil, err
		}
	}
	if query.Purpose == "alternatives" {
		matches, err := l.hasCatalogEmptyQuery(ctx, call, digest, query.Scope)
		if err != nil {
			return nil, err
		}
		if !matches {
			return nil, rejectCatalog("invalid_observation")
		}
	}
	if db == nil && query.Scope.DetailAsOf != "shown" {
		return nil, rt.Fault("catalog_unavailable")
	}
	result, err := readCatalogQuery(ctx, db, query)
	if err != nil {
		if _, rejected := err.(catalogRejection); rejected {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, rt.Fault("catalog_unavailable")
	}

	if query.PreferenceUnknown {
		result.Warnings = addCatalogWarnings(result.Warnings, "preference_evidence_unknown")
	}
	payload, err := json.Marshal(result.Data)
	if err != nil {
		return nil, err
	}
	receipt := catalogReceipt{
		Status: result.Status, ID: id(), InputRev: call.Step.Rev,
		Data: payload, Warnings: result.Warnings,
	}
	if len(result.NextKey) != 0 {
		cursor := id()
		receipt.NextCursor = &cursor
	}
	if err := l.persistCatalogObservation(ctx, call, digest, argsSHA, query, receipt, result.NextKey); err != nil {
		return nil, err
	}
	if intent != nil {
		if query.ApplyBudget {
			intent.applied = true
			intent.pendingBefore = withoutCatalogBudgetBlocker(intent.pendingBefore)
		}
		l.catalogIntent = intent
		if query.Purpose == "recommend" {
			l.catalogReplaceRev = 0
		}
		l.catalogUnresolved = nil
		l.catalogQuestion = nil
	}
	return json.Marshal(receipt)
}

type catalogRunState struct {
	Status            string
	Accepted, Applied int
}

func (l *live) catalogRun(ctx context.Context) (catalogRunState, error) {
	var run catalogRunState
	err := l.m.db.QueryRowContext(ctx, `
SELECT r.status,r.accepted_rev,r.applied_rev
 FROM v2_run r JOIN v2_conversation c ON c.id=r.conversation
 WHERE r.id=? AND c.owner=?`, l.id, l.owner).Scan(&run.Status, &run.Accepted, &run.Applied)
	if errors.Is(err, sql.ErrNoRows) {
		return run, rejectCatalog("not_authorized")
	}
	return run, err
}

func (l *live) checkCatalogCall(ctx context.Context, call catalogToolCall) error {
	var exists bool
	err := l.m.db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM v2_call
 WHERE run_id=? AND model_no=? AND input_rev=? AND invocation_id=? AND call_id=? AND tool=?)`,
		l.id, call.Step.ModelNo, call.Step.Rev, call.Step.Invocation, call.ID, call.Name).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return rejectCatalog("invalid_observation")
	}
	return nil
}
