package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"slices"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

func newAnswer() answer {
	return answer{Cards: []card{}, Alternatives: []card{}, Warnings: []string{}, Sources: []json.RawMessage{}}
}

// NewDialogue runs a model-backed meal conversation against the supplied clock.
func NewDialogue(db *sql.DB, clock func() time.Time, m model.Model) Runner {
	return newDialogue(db, clock, m, false)
}

// NewPhase1Dialogue exposes the new menu exchange for controlled integration
// while final menu verification and publication are developed separately.
func NewPhase1Dialogue(db *sql.DB, clock func() time.Time, m model.Model) Runner {
	return newDialogue(db, clock, m, true)
}

func newDialogue(db *sql.DB, clock func() time.Time, m model.Model, phase1 bool) Runner {
	return func(ctx context.Context, in Request) (json.RawMessage, error) {
		if in.Budget == nil {
			in.Budget = NewTurnBudget()
		}
		ctx = withTurnBudget(ctx, in.Budget)
		in.prices = newCardPriceExecutor(db, in)
		now := clock()
		memory, err := loadDialogContext(ctx, db, in, now)
		if err != nil {
			return nil, err
		}
		d := modelTurn{meal: mealTurn{db: db, in: in, now: now}, memory: memory, model: m}
		if phase1 {
			target := recommendationTarget
			if phaseOneDish.MatchString(in.Text) {
				target = 1
			}
			d.phaseMenu = &menuExchange{target: target}
		}
		offer, err := d.prepareResume(ctx)
		if err != nil {
			return nil, err
		}
		d.resumeReply = offer
		if !phase1 && offer == nil && !d.memory.resumed && in.CardRef == nil {
			d.legacy = d.memory.legacyIntent(in.RequestID)
			if d.legacy.date.requestID != "" {
				d.memory.legacyNewMeal = true
				d.memory.legacySearchText = d.legacy.rewriteToday
			}
		}
		var reply answer
		if phase1 {
			emit(in, Progress, "正在理解你的消息。")
			proposal, legacyReply, err := d.runMenuAttempt(ctx)
			if err != nil {
				return nil, err
			}
			switch {
			case legacyReply != nil:
				reply = *legacyReply
			case proposal.Action == "clarify":
				reply = factReply("clarification", *proposal.Text)
				reply.awaitCommit = true
			default:
				return nil, errMenuPublicationPending
			}
		} else {
			reply, err = d.run(ctx)
		}
		if err != nil {
			return nil, err
		}
		if (reply.Kind == "recommendation" || reply.Kind == "no_results") && len(d.meal.closed) > 0 {
			if err := reply.addClosed(d.meal.closed); err != nil {
				return nil, err
			}
		}
		if offer == nil {
			d.memory.finish(&d.meal, reply.Kind)
		}
		if reply.Kind == "answer" && memory.state != nil {
			focus := ""
			if in.CardRef != nil {
				focus = in.CardRef.RestaurantID
			} else if d.factFocus != "" {
				focus = d.factFocus
			}
			if focus != "" {
				state := *memory.state
				state.FocusRestaurant = focus
				state.FocusDish = d.factDish
				in.MealSearchChange.Set(&state)
			}
		}
		if !reply.streamed && !reply.awaitCommit {
			emit(in, TextDelta, reply.Text)
		}
		result, err := json.Marshal(reply)
		if err == nil && in.PriceObservation != nil {
			for _, id := range reply.priceObservations {
				in.PriceObservation(id, true)
			}
		}
		return result, err
	}
}

type modelTurn struct {
	resumeReply *answer
	legacy      legacyIntent
	phaseMenu   *menuExchange
	meal        mealTurn
	memory      dialogContext
	model       model.Model
	factDish    string
	factFocus   string
	searched    bool
}

func sameCriteria(a, b criteria) bool {
	if a.meal != b.meal || a.keyword != b.keyword || !a.at.Equal(b.at) {
		return false
	}
	if a.budget == nil || b.budget == nil {
		return a.budget == nil && b.budget == nil
	}
	return *a.budget == *b.budget
}

// Bind against the original user evidence on every call. Once candidates
// have been seen, even a later tool iteration must use the same hard limits.
func (d *modelTurn) search(ctx context.Context, args menuArgs) (map[string]candidate, []option, error) {
	t := mealTurn{resumed: d.memory.resumed, dialogue: true, db: d.meal.db, in: d.meal.in, now: d.meal.now}
	if err := d.memory.bindSearch(&t, args); err != nil {
		return nil, nil, err
	}
	if d.searched && (!sameCriteria(t.criteria, d.meal.criteria) || t.preference != d.meal.preference || !slices.Equal(t.exclusions, d.meal.exclusions) || t.nextBatch != d.meal.nextBatch) {
		return nil, nil, genericClarification
	}
	d.meal = t
	d.searched = true
	current, err := t.read(ctx)
	if err != nil {
		return nil, nil, err
	}
	if t.plan != nil {
		a, err := d.meal.planAnswer(current.Items)
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, &completedPlan{a}
	}
	options, offered := optionsFor(current.Items)
	if len(options) == 0 && t.criteria.budget != nil && !t.nextBatch && t.criteria.keyword != "" {
		a, err := d.meal.budgetAlternatives(ctx)
		if err != nil {
			return nil, nil, err
		}
		if len(a.Alternatives) > 0 {
			d.meal.saveSearch(nil)
			return nil, nil, &completedPlan{a}
		}
	}
	if len(options) == 0 {
		return nil, nil, &menuOutcome{"no_results", t.emptyMessage()}
	}
	return offered, options, nil
}

func (d *modelTurn) run(ctx context.Context) (answer, error) {
	reply := newAnswer()
	emit(d.meal.in, Progress, "正在理解你的消息。")
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if err := d.meal.in.Budget.reserve(ctx, budgetReselect); err != nil {
				return reply, err
			}
			emit(d.meal.in, Progress, "正在按最新候选重新选菜。")
		}
		final, offered, ids, err := d.attempt(ctx, attempt > 0, false)
		if ctx.Err() != nil {
			return reply, ctx.Err()
		}
		var selected []candidate
		var retry bool
		if err == nil {
			if final != nil {
				return *final, nil
			}
			selected, retry, err = d.meal.verifySelection(ctx, offered, ids)
		}
		var planned *completedPlan
		if errors.As(err, &planned) {
			return planned.answer, nil
		}
		var business *menuOutcome
		if errors.As(err, &business) {
			reply.Kind, reply.Text = business.kind, business.text
			if reply.Kind == "no_results" {
				reply.Warnings = append(reply.Warnings, reply.Text)
				d.meal.saveSearch(nil)
			}
			return reply, nil
		}
		if err != nil {
			return reply, err
		}
		if retry {
			continue
		}
		// renderSelection normally streams for the local runner. Publish one
		// complete, validated dialogue reply through the common exit instead.
		t := d.meal
		t.in.Emit = nil
		if err = reply.renderSelection(&t, selected); err != nil {
			return reply, err
		}
		if t.related {
			reply.Text += " 其他店暂时没有符合条件的同款，以上是符合本餐条件的其他菜品。"
		}
		if len(selected) > 0 && t.criteria.meal == "" {
			reply.Text += " 本次按校园当前时间 " + t.criteria.at.In(campusTime).Format("15:04") + " 查询。"
		}
		return reply, nil
	}
	return reply, errors.New("incomplete selection after recheck")
}

func (d *modelTurn) attempt(ctx context.Context, retry, requireSearch bool) (*answer, map[string]candidate, []string, error) {

	t := &d.meal
	final := d.resumeReply
	// No current tool can establish item-level allergen safety. Resolve that
	// evidence requirement from the request before handling a model decision.
	if d.memory.asksDietaryFit() {
		safe, err := d.dietaryReply(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		final = &safe
	}
	var evidence *answer
	var offered map[string]candidate
	var toolErr error
	var searchRefused bool
	resolveLegacy := func(selected string) {
		verified, err := d.resolveLegacyIntent(ctx, d.legacy, selected)
		final, toolErr = &verified, err
	}
	search := menuLookupTool(d.memory.isNextBatch(), func(args menuArgs) (json.RawMessage, error) {
		if final != nil {
			return nil, nil
		}
		if toolErr != nil {
			return nil, toolErr
		}
		if d.legacy.guarded() {
			resolveLegacy("search_menu")
			return nil, nil
		}
		emit(t.in, Progress, "正在按预算、忌口和营业记录核对菜单。")
		var opts []option
		if evidence != nil {
			return nil, errors.New("unexpected search during restaurant lookup")
		}
		offered, opts, toolErr = d.search(ctx, args)
		if toolErr != nil {
			if !d.searched && errors.Is(toolErr, genericClarification) && !requiresGrounding(t.in.Text) {
				_, _, mealEvidence := d.memory.pendingSpeech(t.in.Text, "clarification", false)
				if !mealEvidence {
					// No search took place. Keep the refusal separate from a
					// query with zero eligible candidates.
					toolErr = nil
					searchRefused = true
					return json.Marshal(legacySearchRefusal{"not_executed", "本次没有查询菜单。请只回应或询问用户想查什么。"})
				}
			}
			return nil, nil
		}
		return json.Marshal(opts)
	})
	if d.phaseMenu != nil {
		search = phaseMenuLookupTool(d.memory.isNextBatch(), func(ctx context.Context, args menuArgs) (toolResult, error) {
			if final != nil {
				return toolResult{}, nil
			}
			if evidence != nil {
				return toolResult{}, errors.New("unexpected search during restaurant lookup")
			}
			return d.searchMenu(ctx, args)
		})
	}
	facts := function.NewFunctionTool(func(toolCtx context.Context, args factArgs) (string, error) {
		if final != nil {
			return "", nil
		}
		if d.legacy.guarded() {
			resolveLegacy("lookup_fact")
			return "", nil
		}
		if d.searched || d.memory.resumed || retry || toolErr != nil {
			return "", errors.New("unexpected fact lookup after menu selection")
		}
		emit(t.in, Progress, "正在核对菜单或本次会话中的记录。")
		if evidence != nil {
			args.currentVenues = evidence.VenueQuery
		}
		if t.in.prices != nil {
			id, _ := tool.ToolCallIDFromContext(toolCtx)
			args.call = priceCall{model: true, id: id}
		}
		verified, err := d.lookupFollowup(ctx, args)
		if (args.Scope != "" || verified.VenueQuery != nil) && verified.Kind == "answer" && err == nil {
			evidence = &verified
			data, err := json.Marshal(verified)
			return string(data), err
		}
		final, toolErr = &verified, err
		return "", nil
	}, function.WithName("lookup_fact"), function.WithDescription("列已收录餐厅(restaurants)、查指定店的菜单(restaurant_menu)、查菜名及当前价格规格(dish)、营业时间(hours)、已展示卡片的位置(snapshot)和两张卡的价格差(compare)。positions 从1开始。只填用户指定或可从本会话确定的对象。"))
	available := []tool.Tool{search, facts}
	if chooseCommand.MatchString(strings.TrimSpace(t.in.Text)) {
		choose := function.NewFunctionTool(func(_ context.Context, _ struct{}) (string, error) {
			emit(t.in, Progress, "正在核对你选的卡片。")
			a, err := d.chooseCard(ctx)
			final, toolErr = &a, err
			return "", nil
		}, function.WithName("choose_card"), function.WithDescription("按用户明确选定的展示序号记录本次选择，无需参数。"))
		available = []tool.Tool{choose}
	}
	promptMemory := d.memory
	if d.phaseMenu != nil {
		// Historical group totals remain visible in old messages. They are
		// never sent as current single-person budget or preference fields.
		if promptMemory.state != nil && notSingleMeal(promptMemory.state.Plan) {
			promptMemory.state = nil
		}
		if promptMemory.pending != nil && notSingleMeal(promptMemory.pending.Conditions.Plan) {
			promptMemory.pending = nil
		}
	}
	prompt := promptMemory.prompt()
	if d.phaseMenu == nil && oneMealOrder.MatchString(routingText(t.in.Text)) {
		prompt += "\n本轮用户只要一份。收到候选后，variant_ids 只填一个规格。"
	}
	if d.legacy.fact.Name != "" && d.legacy.fact.RequestID != t.in.RequestID {
		b, _ := json.Marshal(d.legacy.fact)
		prompt += "\n本轮接续的菜单查询对象（数据）：" + string(b)
	}
	if d.legacy.rewriteToday != "" {
		b, _ := json.Marshal(d.legacy.rewriteToday)
		prompt += "\n用户已改查今天，沿用原餐次和用餐条件。用于本轮查找的条件原话（数据）：" + string(b)
	}
	var prequery *toolIssue
	var menuTurn bool
	if d.phaseMenu != nil && final == nil && !chooseCommand.MatchString(strings.TrimSpace(t.in.Text)) {
		speech, _, _ := d.memory.remainingSpeech()
		_, _, mealIntent := phaseEvidence(speech)
		menuTurn = mealIntent || d.memory.isNextBatch() || d.memory.explicitNewMeal()
		if menuTurn {
			probe := *t
			issue, err := d.memory.bindPhaseSearch(&probe, menuArgs{})
			if err != nil {
				return nil, nil, nil, err
			}
			if issue != nil && issue.Code != "meal_intent_unclear" {
				prequery = issue
				wording, _ := json.Marshal(issue.Message)
				prompt += "\n当前选餐证据不足时，可使用的安全澄清是：" + string(wording)
			}
		}
	}
	if t.in.CardRef != nil {
		b, _ := json.Marshal(t.in.CardRef)
		prompt += "\n用户点击的卡片：" + string(b)
	}
	if d.memory.resumed {
		prompt += "\n用户已确认接续上一餐。现在调用无参数 search_menu 查询符合条件且未展示的菜。"
	} else if requireSearch {
		prompt += "\n用户已表达想吃的菜。现在调用 search_menu，未给餐次或预算则省略对应参数。"
	}
	if retry {
		prompt += "\n上一组选菜已发生变化。这次只调用 search_menu 按原条件重选。"
	}
	raw, err := runDialogLoop(ctx, &dialogueHistory{d.model, d.memory.history}, prompt, available, d.memory.isNextBatch(), func() bool { return final != nil || toolErr != nil }, d.phaseMenu != nil)
	if ctx.Err() != nil {
		return nil, nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if toolErr != nil {
		return nil, nil, nil, toolErr
	}
	if final != nil {
		return final, nil, nil, nil
	}
	if d.legacy.guarded() {
		if d.legacy.fact.Name != "" {
			if err := t.in.Budget.reserve(ctx, budgetTool); err != nil {
				return nil, nil, nil, err
			}
		}
		a, err := d.resolveLegacyIntent(ctx, d.legacy, "")
		return &a, nil, nil, err
	}
	if evidence != nil {
		// A completed lookup has a verified public answer even if the model
		// paraphrases the receipt. Only publish the verified facts.
		return evidence, nil, nil, nil
	}
	if searchRefused {
		// An unexecuted query gives the model no facts to publish.
		a := factReply("clarification", "你想查哪道菜的菜单记录，还是让我帮你选一餐？")
		return &a, nil, nil, nil
	}
	// User intent and observed tool calls determine the output contract.
	if d.phaseMenu != nil && (menuTurn || d.searched) {
		if !d.searched && prequery != nil {
			result := blockedMenu(*prequery)
			d.phaseMenu.current = &result
		}
		proposal, err := decodeMenuProposal([]byte(raw))
		if err != nil {
			return nil, nil, nil, err
		}
		if err := d.phaseMenu.validateProposal(proposal); err != nil {
			return nil, nil, nil, err
		}
		d.phaseMenu.proposal = &proposal
		return nil, nil, nil, nil
	}
	if chooseCommand.MatchString(strings.TrimSpace(t.in.Text)) {
		if err := t.in.Budget.reserve(ctx, budgetTool); err != nil {
			return nil, nil, nil, err
		}
		a, err := d.chooseCard(ctx)
		return &a, nil, nil, err
	}
	// A reference to a displayed restaurant count is independently verifiable
	// even when the provider answers directly from the public history.
	if !d.searched && t.in.CardRef == nil && venueListCount.MatchString(routingText(t.in.Text)) {
		if err := t.in.Budget.reserve(ctx, budgetTool); err != nil {
			return nil, nil, nil, err
		}
		emit(t.in, Progress, "正在核对上次展示的餐厅名单。")
		reply, err := d.lookupFollowup(ctx, factArgs{Kind: "restaurants", Scope: "previous_matches"})
		return &reply, nil, nil, err
	}
	var msg struct {
		Kind string `json:"kind"`

		Text string   `json:"text"`
		IDs  []string `json:"variant_ids"`
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```json") {
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```json"), "```"))
	}
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") || d.searched {
		if err = json.Unmarshal([]byte(raw), &msg); err != nil {
			return nil, nil, nil, errors.New("invalid dialogue response")
		}
	} else {
		msg.Kind, msg.Text = "answer", raw
	}
	if offered != nil && msg.IDs != nil && msg.Kind == "" && msg.Text == "" {
		return nil, offered, msg.IDs, nil
	}
	if !d.searched && msg.IDs == nil && (msg.Kind == "answer" || msg.Kind == "clarification") {
		speech, unresolved, _ := d.memory.remainingSpeech()
		f, ok := verifiedSpeech(speech)
		if d.phaseMenu == nil && (d.memory.resumed || ok && (f.plan != nil || f.preference != "" || f.keyword != "" && strings.Contains(speech, "想吃")) && len(unresolved) == 0) {
			if requireSearch {
				return nil, nil, nil, errors.New("menu search required")
			}
			return d.attempt(ctx, retry, true)
		}
		if d.memory.isNextBatch() && d.memory.pendingChangesMeal() {
			reply := factReply("clarification", confirmBatchConditions)
			return &reply, nil, nil, nil
		}
		// For a card price, the server can resolve the user's reference even
		// when the model replies in prose instead of calling lookup_fact.
		q := routingText(t.in.Text)
		if cardPriceQuestion.MatchString(q) || t.in.CardRef != nil && t.in.CardRef.FoodID != "" &&
			(priceFact.MatchString(q) || allCardVariants.MatchString(q)) {
			if err := t.in.Budget.reserve(ctx, budgetTool); err != nil {
				return nil, nil, nil, err
			}
			emit(t.in, Progress, "正在核对这张卡片的价格。")
			reply, err := d.lookupFollowup(ctx, factArgs{Kind: "snapshot"})
			return &reply, nil, nil, err
		}
		needsEvidence, err := d.memory.needsDietaryEvidence(ctx, t.db, msg.Text)
		if err != nil {
			return nil, nil, nil, err
		}
		if needsEvidence {
			reply := factReply("clarification", missingDietaryEvidence)
			return &reply, nil, nil, nil
		}
	}
	if d.searched || msg.IDs != nil || !directReplyOK(msg.Kind, t.in.Text, msg.Text) {
		return nil, nil, nil, errors.New("ungrounded dialogue response")
	}
	reply := newAnswer()
	reply.Kind, reply.Text = msg.Kind, msg.Text
	return &reply, nil, nil, nil
}
