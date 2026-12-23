package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
)

// Sub-agent models (E6, docs/research/v3-roadmap-2026-12/E6-conversation-models-subagent-models-should.md): which
// models spawn_subagent may name in a conversation, how a request resolves (B1–B7), and the <vantaloom_subagent_models>
// notice the agent gets at the end of a user message whenever that changes (C1–C5; never in the cached prefix).

// subagentModelOption is a model a sub-agent may run on: its id as the conversation lists it (gateway models are
// "<channel>::<model>"), a label for the agent, and its effort levels.
type subagentModelOption struct {
	ID            string
	Label         string
	Efforts       []string
	DefaultEffort string
	ContextWindow uint64 // 0 = unknown (the direct track's own models)
	Vision        bool   // the gateway's catalog says it reads images
	MaxOutput     uint64 // 0 = unknown
}

// info is the option as an adapter gets it (PrepareLaunchRequest subagent_models / conversation_models).
func (o subagentModelOption) info() *acphostv1.SubagentModelInfo {
	return &acphostv1.SubagentModelInfo{
		Id: o.ID, Label: o.Label, Efforts: slices.Clone(o.Efforts), DefaultEffort: o.DefaultEffort,
		ContextWindow: o.ContextWindow, SupportsVision: o.Vision, MaxOutputTokens: o.MaxOutput,
	}
}

// subagentModelScope is what one conversation allows for its sub-agents right now.
type subagentModelScope struct {
	// Inherit: a sub-agent may run on the caller's own model (the conversation's switch, on by default).
	Inherit bool
	// Options: the conversation's sub-agent models that can run now, sorted by id.
	Options []subagentModelOption
	// Unavailable: sub-agent models of the conversation that cannot run now (channel off, model removed).
	Unavailable []string
	// levels: effort levels of every model the conversation can run (to check an effort given with inherit).
	levels map[string][]string
}

func (sc subagentModelScope) find(id string) (subagentModelOption, bool) {
	id = strings.TrimSpace(id)
	for _, o := range sc.Options {
		if strings.EqualFold(o.ID, id) {
			return o, true
		}
	}
	return subagentModelOption{}, false
}

func (sc subagentModelScope) optionIDs() string {
	ids := make([]string, 0, len(sc.Options))
	for _, o := range sc.Options {
		ids = append(ids, o.ID)
	}
	return strings.Join(ids, ", ")
}

// resolveSubagentModel picks the model and effort of a sub-agent (B1–B6). callerModel / callerEffort are what the
// caller's own turn runs on; reqModel / reqEffort what spawn_subagent asked for.
func resolveSubagentModel(sc subagentModelScope, callerModel, callerEffort, reqModel, reqEffort string) (string, string, error) {
	req := strings.TrimSpace(reqModel)
	reqEffort = strings.ToLower(strings.TrimSpace(reqEffort))
	_, callerListed := sc.find(callerModel)
	// Naming your own model counts as inheriting only where that is allowed; otherwise it is a named model like any
	// other and is refused when it is not a sub-agent model here (B5).
	inherit := req == "" || strings.EqualFold(req, "inherit") ||
		(strings.EqualFold(req, callerModel) && (sc.Inherit || callerListed))

	checkEffort := func(model string, levels []string, fallback string) (string, error) {
		if reqEffort == "" {
			return fallback, nil
		}
		if len(levels) > 0 && !slices.Contains(levels, reqEffort) {
			return "", fmt.Errorf("effort %q is not one of %s's levels: %s", reqEffort, model, strings.Join(levels, ", "))
		}
		return reqEffort, nil
	}

	if inherit && callerModel != "" && (sc.Inherit || callerListed) {
		effort, err := checkEffort(callerModel, sc.levels[strings.ToLower(callerModel)], callerEffort)
		return callerModel, effort, err
	}
	if inherit {
		if len(sc.Options) == 0 {
			return "", "", errors.New("inheriting your model is turned off in this conversation and no sub-agent model can run now, " +
				"so no sub-agent can be dispatched; ask your user to allow a sub-agent model or to turn inheriting back on " +
				"(model menu → 配置可用模型)")
		}
		o := sc.Options[0]
		effort, err := checkEffort(o.ID, o.Efforts, o.DefaultEffort)
		return o.ID, effort, err
	}
	if o, ok := sc.find(req); ok {
		effort, err := checkEffort(o.ID, o.Efforts, o.DefaultEffort)
		return o.ID, effort, err
	}
	why := "is not one of this conversation's sub-agent models"
	if strings.EqualFold(req, callerModel) {
		why = "is your own model, and inheriting it is turned off in this conversation"
	}
	for _, id := range sc.Unavailable {
		if strings.EqualFold(id, req) {
			why = "cannot run now (its channel is off or the model is gone)"
		}
	}
	switch {
	case len(sc.Options) > 0 && sc.Inherit:
		return "", "", fmt.Errorf("model %q %s. You may name: %s; or omit model to use your own", req, why, sc.optionIDs())
	case len(sc.Options) > 0:
		return "", "", fmt.Errorf("model %q %s. You may name: %s", req, why, sc.optionIDs())
	case sc.Inherit:
		return "", "", fmt.Errorf("model %q %s, and there is no other sub-agent model here: omit model to use your own", req, why)
	default:
		return "", "", fmt.Errorf("model %q %s; this conversation allows no sub-agent model now and inheriting is turned off, "+
			"so ask your user to allow one (model menu → 配置可用模型)", req, why)
	}
}

// subagentModelsNotice is the text the agent gets (C1). It never names the caller's current model, so switching models
// does not change it.
func subagentModelsNotice(sc subagentModelScope) string {
	var b strings.Builder
	b.WriteString("<vantaloom_subagent_models>\n")
	b.WriteString("Models spawn_subagent may use in this conversation, as set by your user. This notice is repeated only when it changes.\n")
	if sc.Inherit {
		b.WriteString("- Omit `model` (or pass \"inherit\") to run a sub-agent on your own current model and effort.\n")
	} else {
		b.WriteString("- Running a sub-agent on your own model is turned off: omitting `model` uses your model only if it is listed below, otherwise the first model listed.\n")
	}
	if len(sc.Options) == 0 {
		if sc.Inherit {
			b.WriteString("- No other model is allowed for sub-agents.\n")
		} else {
			b.WriteString("- No model is allowed for sub-agents now: spawn_subagent will be refused until your user allows one or turns inheriting back on.\n")
		}
	} else {
		b.WriteString("- Models you may name (`model` exactly as written; `effort` one of its levels):\n")
		for _, o := range sc.Options {
			fmt.Fprintf(&b, "  - %s", o.ID)
			if o.Label != "" && !strings.EqualFold(o.Label, o.ID) {
				fmt.Fprintf(&b, " (%s)", o.Label)
			}
			if len(o.Efforts) > 0 {
				fmt.Fprintf(&b, " — effort: %s", strings.Join(o.Efforts, ", "))
				if o.DefaultEffort != "" {
					fmt.Fprintf(&b, " (default %s)", o.DefaultEffort)
				}
			} else {
				b.WriteString(" — no effort levels")
			}
			b.WriteString("\n")
		}
	}
	if n := len(sc.Unavailable); n > 0 {
		fmt.Fprintf(&b, "- %d more allowed model(s) cannot run now and are left out; do not name them.\n", n)
	}
	b.WriteString("</vantaloom_subagent_models>")
	return b.String()
}

// errGatewayAbsent: the model gateway is not there (switched off). A dispatch that has to look a model up fails with
// it; the notice is simply not given (like a switched-off turn-context provider).
var errGatewayAbsent = errors.New("the model gateway is switched off")

func noticeFingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// subagentModelScopeFor reads the conversation's sub-agent settings and what its models can run on now: the gateway's
// enabled channels (gateway track) or the agent's own direct models (direct track).
func (h *Handler) subagentModelScopeFor(ctx context.Context, conv *conversationsv1.ConversationItem, runtimeID string) (subagentModelScope, error) {
	sc := subagentModelScope{Inherit: !conv.GetSubagentInheritDisabled(), levels: map[string][]string{}}
	available, err := h.availableModelOptions(ctx, conv.GetTrackMode(), runtimeID)
	if err != nil {
		return sc, err
	}
	for id, o := range available {
		sc.levels[id] = o.Efforts
	}
	for _, id := range conv.GetSubagentModelIds() {
		if o, ok := available[strings.ToLower(strings.TrimSpace(id))]; ok {
			sc.Options = append(sc.Options, o)
		} else {
			sc.Unavailable = append(sc.Unavailable, id)
		}
	}
	slices.SortFunc(sc.Options, func(a, b subagentModelOption) int {
		return strings.Compare(strings.ToLower(a.ID), strings.ToLower(b.ID))
	})
	return sc, nil
}

// availableModelOptions lists the models a conversation of this track can run now, keyed by lower-case id.
func (h *Handler) availableModelOptions(ctx context.Context, track, runtimeID string) (map[string]subagentModelOption, error) {
	out := map[string]subagentModelOption{}
	if strings.EqualFold(strings.TrimSpace(track), "direct") {
		cur, _ := h.overridesStore.Get()
		for _, m := range cur.Overrides[runtimeID].DirectModels {
			id := strings.TrimSpace(m.ID)
			if id == "" {
				continue
			}
			// The agent's own direct models carry no effort levels here (the probe does not report them).
			out[strings.ToLower(id)] = subagentModelOption{ID: id, Label: strings.TrimSpace(m.Label)}
		}
		return out, nil
	}
	if h.gatewayClient == nil {
		return nil, errGatewayAbsent
	}
	gCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.gatewayClient.ListModelChannels(gCtx, connect.NewRequest(&mgv1.ListModelChannelsRequest{Target: &commonv1.NodeTarget{NodeId: "local"}}))
	if err != nil {
		if providerAbsent(err) {
			return nil, errGatewayAbsent
		}
		return nil, fmt.Errorf("list the gateway's models: %w", err)
	}
	for _, ch := range res.Msg.GetChannels() {
		if !ch.GetEnabled() {
			continue
		}
		for _, um := range ch.GetUsableModels() {
			mid := strings.TrimSpace(um.GetModelId())
			if mid == "" {
				continue
			}
			id := ch.GetChannelId() + "::" + mid
			label := strings.TrimSpace(um.GetDisplayName())
			if label == "" {
				label = mid
			}
			if name := strings.TrimSpace(ch.GetName()); name != "" {
				label += " · " + name
			}
			var efforts []string
			if um.GetReasoningMode() == "levels" {
				efforts = slices.Clone(um.GetReasoningEffortLevels())
			}
			out[strings.ToLower(id)] = subagentModelOption{
				ID: id, Label: label, Efforts: efforts, DefaultEffort: um.GetDefaultReasoningEffort(),
				ContextWindow: uint64(um.GetContextWindow()), Vision: um.GetSupportsVision(), MaxOutput: uint64(um.GetMaxOutputTokens()),
			}
		}
	}
	return out, nil
}

const subagentModelsContextKey = "subagent_models"

// subagentModelsTurnContext is the notice for the top-level conversation of an agent that dispatches with Vantaloom's
// spawn_subagent (dispatchesHostSubagents); a sub-agent cannot dispatch, so it gets none. ok=false: nothing to tell this session.
func (s *managedACPSession) subagentModelsTurnContext(ctx context.Context) (string, bool, error) {
	if len(s.subagentAliases) > 0 {
		return s.subagentAliasNotice(ctx)
	}
	if !s.hostSubagents || s.host.convClient == nil || !inboxEligible(s.conversationID) {
		return "", false, nil
	}
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	res, err := s.host.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: s.conversationID,
	}))
	cancel()
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound || connect.CodeOf(err) == connect.CodeUnimplemented || providerAbsent(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read conversation %s: %w", s.conversationID, err)
	}
	conv := res.Msg.GetConversation()
	if strings.TrimSpace(conv.GetParentConversationId()) != "" {
		return "", false, nil
	}
	sc, err := s.host.subagentModelScopeFor(ctx, conv, s.runtimeID)
	if errors.Is(err, errGatewayAbsent) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return subagentModelsNotice(sc), true, nil
}

// conversationModelInfos details the conversation's models (or the turn's model when the conversation has none of its
// own) as the track lists them now; a model the track no longer offers keeps its bare id.
func (h *Handler) conversationModelInfos(ctx context.Context, models conversationModels, track acphostv1.AgentTrackMode, req *acphostv1.StartTurnRequest) ([]*acphostv1.SubagentModelInfo, error) {
	ids := models.ids
	if !models.restricted {
		if mid := strings.TrimSpace(req.GetModelId()); mid != "" {
			ids = []string{mid}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	trackName := "gateway"
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		trackName = "direct"
	}
	available, err := h.availableModelOptions(ctx, trackName, req.GetRuntimeId())
	if errors.Is(err, errGatewayAbsent) {
		available = nil
	} else if err != nil {
		return nil, err
	}
	out := make([]*acphostv1.SubagentModelInfo, 0, len(ids))
	for _, id := range ids {
		if o, ok := available[strings.ToLower(id)]; ok {
			out = append(out, o.info())
		} else {
			out = append(out, &acphostv1.SubagentModelInfo{Id: id, Label: id})
		}
	}
	return out, nil
}

// conversationLaunch is what an agent's launch takes from its conversation beyond the turn request (E6):
//   - ids / inheritOff / key: the conversation's sub-agent models that can run now (sorted) and whether inheriting is
//     off, for an external agent's own sub-agents (E6 D). key goes into sessionLaunchSettings, so a change restarts
//     the agent before its next turn (its environment is fixed at launch).
//   - models: the conversation's own available models, for adapters that write a model list into the agent's config.
type conversationLaunch struct {
	ids   []string
	infos []*acphostv1.SubagentModelInfo // ids in detail, same order (for adapters that write a model catalog)
	slots map[string]string              // the agent's named choices → one of ids (Antigravity Model tiers)
	// skills / skillsKey: official subscription — the conversation's skill folders the agent mounts natively (G6).
	skills     []*acphostv1.SkillFolder
	skillsKey  string
	inheritOff bool
	key        string
	models     conversationModels
}

// conversationModels is a conversation's own model list (E6: available models are per conversation). restricted =
// the conversation has its own list (every new one does; empty = none); an older one without is not limited.
type conversationModels struct {
	ids        []string
	restricted bool
	// key: compared before each turn when the adapter baked the list into the agent's config (a change restarts it).
	key string
	// infos: the details of ids (or of the turn's model when the conversation has no list of its own), for adapters
	// that write the models with their windows into the agent's config (L40 pi).
	infos []*acphostv1.SubagentModelInfo
}

func conversationModelsOf(conv *conversationsv1.ConversationItem) conversationModels {
	ids := conv.GetAllowedModelIds()
	if !conv.GetAllowedModelsInitialized() && len(ids) == 0 {
		return conversationModels{}
	}
	out := conversationModels{restricted: true}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out.ids = append(out.ids, id)
		}
	}
	slices.Sort(out.ids)
	out.key = "only|" + strings.Join(out.ids, ",")
	return out
}

// conversationLaunchFor reads the conversation for the launch: its own model list on the gateway and direct tracks
// (never official: Vantaloom does not touch an official agent's config), and the sub-agent models on the gateway track
// for top-level conversations of agents other than Vantaloom (which has spawn_subagent and gets the notice instead),
// only when the conversation names some — with none, the agent's own sub-agents inherit as always (switching
// inheriting off cannot be enforced there without changing its tools).
func (h *Handler) conversationLaunchFor(ctx context.Context, req *acphostv1.StartTurnRequest, ovState persistedOverridesState) (conversationLaunch, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ov, hasOv, baseRtID := resolveEffectiveOverrideForTurn(req, ovState)
	track := h.resolveEffectiveTrackForTurn(ctx, req.GetTrackMode(), ov, hasOv, baseRtID)
	gateway := track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		excl := h.officialExcludedSource(ctx, baseRtID, track, ovState)
		skills, key, err := h.officialSkillFolders(ctx, convID, excl)
		if err != nil {
			return conversationLaunch{}, err
		}
		return conversationLaunch{skills: skills, skillsKey: key}, nil
	}
	if (!gateway && track != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT) || h.convClient == nil || !inboxEligible(convID) {
		return conversationLaunch{}, nil
	}
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	cancel()
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound || connect.CodeOf(err) == connect.CodeUnimplemented || providerAbsent(err) {
			return conversationLaunch{}, nil
		}
		return conversationLaunch{}, fmt.Errorf("read conversation %s: %w", convID, err)
	}
	conv := res.Msg.GetConversation()
	out := conversationLaunch{models: conversationModelsOf(conv)}
	infos, err := h.conversationModelInfos(ctx, out.models, track, req)
	if err != nil {
		return conversationLaunch{}, err
	}
	out.models.infos = infos
	// What is gathered here goes to the adapter so that it can make the launch plan: whether this very launch has host
	// sub-agents is not known yet, only what the adapter declares for all of them. An adapter that declares it by the
	// plan takes the models from here (Codex offers them in the spawn tool it mounts then).
	if !gateway || h.alwaysDispatchesHostSubagents(ctx, baseRtID) ||
		strings.TrimSpace(conv.GetParentConversationId()) != "" || len(conv.GetSubagentModelIds()) == 0 {
		return out, nil
	}
	sc, err := h.subagentModelScopeFor(ctx, conv, req.GetRuntimeId())
	if errors.Is(err, errGatewayAbsent) {
		return out, nil
	}
	if err != nil {
		return conversationLaunch{}, err
	}
	for _, o := range sc.Options {
		out.ids = append(out.ids, o.ID)
		out.infos = append(out.infos, o.info())
	}
	if len(out.ids) == 0 {
		return out, nil
	}
	out.inheritOff = !sc.Inherit
	available := make(map[string]string, len(out.ids))
	for _, id := range out.ids {
		available[strings.ToLower(id)] = id
	}
	var slotKeys []string
	for slot, id := range conv.GetSubagentModelSlots() {
		if model, ok := available[strings.ToLower(strings.TrimSpace(id))]; ok && strings.TrimSpace(slot) != "" {
			if out.slots == nil {
				out.slots = map[string]string{}
			}
			out.slots[slot] = model
			slotKeys = append(slotKeys, slot+"="+model)
		}
	}
	slices.Sort(slotKeys)
	out.key = fmt.Sprintf("%t|%s|%s", out.inheritOff, strings.Join(out.ids, ","), strings.Join(slotKeys, ","))
	return out, nil
}

// subagentAliasNotice tells an external agent (Claude Code) what its own sub-agent model choices mean in this
// conversation — the mapping its adapter put into its environment at launch (E6 D). Gateway track only.
func (s *managedACPSession) subagentAliasNotice(ctx context.Context) (string, bool, error) {
	labels := map[string]string{}
	if available, err := s.host.availableModelOptions(ctx, "", s.runtimeID); err == nil {
		for _, o := range available {
			labels[strings.ToLower(o.ID)] = o.Label
		}
	} else if !errors.Is(err, errGatewayAbsent) {
		return "", false, err
	}
	name := func(id string) string {
		if l := labels[strings.ToLower(id)]; l != "" {
			return l + " (" + id + ")"
		}
		return id
	}
	choice := strings.TrimSpace(s.subagentChoice)
	if choice == "" {
		choice = "Your sub-agent model choices"
	}
	var b strings.Builder
	b.WriteString("<vantaloom_subagent_models>\n")
	fmt.Fprintf(&b, "In this conversation your user set which models your sub-agents may use. %s run on:\n", choice)
	for _, a := range s.subagentAliases {
		fmt.Fprintf(&b, "- %s = %s\n", a.GetAlias(), name(a.GetModelId()))
	}
	if d := s.subagentDefault; d != "" {
		fmt.Fprintf(&b, "- Without a choice, a sub-agent runs on %s (running it on your own model is turned off).\n", name(d))
	} else {
		b.WriteString("- Any other choice, or none, runs on your own model.\n")
	}
	b.WriteString("This notice is repeated only when it changes.\n</vantaloom_subagent_models>")
	return b.String(), true, nil
}
