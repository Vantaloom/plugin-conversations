package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// L87: each official model's thinking-effort levels and default level come from the agent itself
// (docs/research/v3-roadmap-2026-12/L87-official-model-efforts-should.md 「做法」). Bridges put every model's levels on
// its model choice (acp.MetaModelEfforts); an agent with a `thought_level` config option (Antigravity) gives the
// current model's only, so the model probe switches through its models (probeEffortsBySwitching).

// probeConvPrefix marks the conversation id of a model probe session (ProbeRuntimeModels).
const probeConvPrefix = "_probe_models_"

// probeSwitchTimeout bounds one config switch of the model probe.
const probeSwitchTimeout = 8 * time.Second

// probeReplyWait is how long a switch whose reply carries no config options waits for the agent's
// config_option_update.
const probeReplyWait = 1500 * time.Millisecond

// mergeModelEfforts keeps what was learned before about a model's levels when a newer report says less: a model
// reported without levels keeps its earlier ones; one reported with levels but no default keeps its earlier default
// while that is still one of its levels.
func mergeModelEfforts(prev, next []persistedModelEntry) []persistedModelEntry {
	if len(prev) == 0 {
		return next
	}
	byID := make(map[string]persistedModelEntry, len(prev))
	for _, e := range prev {
		byID[e.ID] = e
	}
	out := make([]persistedModelEntry, len(next))
	for i, e := range next {
		old, had := byID[e.ID]
		switch {
		case !had || !old.EffortsReported:
		case !e.EffortsReported:
			e.Efforts, e.DefaultEffort, e.EffortsReported = slices.Clone(old.Efforts), old.DefaultEffort, true
		case e.DefaultEffort == "" && slices.Contains(e.Efforts, old.DefaultEffort):
			e.DefaultEffort = old.DefaultEffort
		}
		out[i] = e
	}
	return out
}

func sameModelEntry(a, b persistedModelEntry) bool {
	return a.ID == b.ID && a.Label == b.Label && a.Description == b.Description && a.IsDefault == b.IsDefault &&
		slices.Equal(a.Efforts, b.Efforts) && a.DefaultEffort == b.DefaultEffort && a.EffortsReported == b.EffortsReported
}

// officialModelEntry is the persisted official model entry of a runtime (or its base runtime).
func (h *Handler) officialModelEntry(runtimeID, baseRuntimeID, modelID string) (persistedModelEntry, bool) {
	if h.modelsStore == nil {
		return persistedModelEntry{}, false
	}
	st, _ := h.modelsStore.Get()
	for _, rt := range []string{strings.TrimSpace(runtimeID), strings.TrimSpace(baseRuntimeID)} {
		if rt == "" {
			continue
		}
		for _, e := range st.ModelsByRuntime[rt] {
			if e.ID == modelID {
				return e, true
			}
		}
	}
	return persistedModelEntry{}, false
}

// noteConfigOptions keeps the agent's latest full config state for this session.
func (s *managedACPSession) noteConfigOptions(opts []acp.SessionConfigOption) {
	if len(opts) == 0 {
		return
	}
	s.mu.Lock()
	s.configOptions = slices.Clone(opts)
	s.configOptionIDs = extractConfigOptionIDs(opts)
	s.configOptionsSeq++
	s.mu.Unlock()
}

func (s *managedACPSession) latestConfigOptions() ([]acp.SessionConfigOption, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.configOptions), s.configOptionsSeq
}

// adoptConfigOptions takes a mid-session full config state (a session/set_config_option reply, config_option_update):
// it becomes the session's latest, and on the official track its models and the current model's levels are written
// back — the current level there is the session's choice, not a default (acp.ExtractDiscoveredModelsFromConfigOptions).
// A model probe session records once, at its end.
func (s *managedACPSession) adoptConfigOptions(opts []acp.SessionConfigOption) {
	if len(opts) == 0 {
		return
	}
	s.noteConfigOptions(opts)
	if s.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION || strings.HasPrefix(s.conversationID, probeConvPrefix) {
		return
	}
	if discovered := acp.ExtractDiscoveredModelsFromConfigOptions(opts); len(discovered) > 0 {
		s.host.recordDiscoveredModels(s.runtimeID, discovered)
	}
}

// configOptionsReply is the full config state a session/set_config_option reply carries (ACP: the agent MUST send
// it; nil when the reply is not an object with configOptions).
func configOptionsReply(raw json.RawMessage) []acp.SessionConfigOption {
	var res struct {
		ConfigOptions []acp.SessionConfigOption `json:"configOptions"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return nil
	}
	return res.ConfigOptions
}

// modelConfigID is the id of the agent's model option ("model" when it has none).
func (s *managedACPSession) modelConfigID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if opt := acp.ModelConfigOption(s.configOptions); opt != nil && strings.TrimSpace(opt.ID) != "" {
		return opt.ID
	}
	return "model"
}

// setConfigOption calls session/set_config_option and returns the agent's full config state after it: the reply's
// configOptions, or — when the reply carries none — the config_option_update the change caused (waited for briefly).
func (s *managedACPSession) setConfigOption(ctx context.Context, configID string, value any) ([]acp.SessionConfigOption, error) {
	_, seqBefore := s.latestConfigOptions()
	var raw json.RawMessage
	if err := s.peer.Call(ctx, acp.MethodSessionSetConfig, acp.SessionSetConfigOptionParams{
		SessionID: s.acpSessionID, ConfigID: configID, Value: value,
	}, &raw); err != nil {
		return nil, err
	}
	if opts := configOptionsReply(raw); len(opts) > 0 {
		s.adoptConfigOptions(opts)
		return opts, nil
	}
	deadline := time.Now().Add(probeReplyWait)
	for {
		if opts, seq := s.latestConfigOptions(); seq != seqBefore {
			return opts, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, errors.New("the agent reported no config options after the change")
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// effortConfigID is the config option a turn's thinking effort goes to; "" = the agent takes none: the agent's
// thinking-effort option (acp.EffortConfigOption: category `thought_level`, or a known id — Antigravity's is how it
// first gets a level at all); else, as before L87, "effort" when the agent advertised no config options, an option
// with id effort / reasoning_effort of another type, or nothing when it advertised options without one (the bridges:
// they get the level with session/new `_meta.effort`).
func effortConfigID(opts []acp.SessionConfigOption) string {
	if opt := acp.EffortConfigOption(opts); opt != nil {
		return opt.ID
	}
	if len(opts) == 0 {
		return "effort"
	}
	ids := extractConfigOptionIDs(opts)
	switch {
	case slices.Contains(ids, "effort"):
		return "effort"
	case slices.Contains(ids, "reasoning_effort"):
		return "reasoning_effort"
	}
	return ""
}

// officialModelEfforts: the levels the agent reported for modelID ("" / "default" = its current model); known = it
// reported them (empty = the model has none). Sources, newest first: the session's thinking-effort option while that
// model is current, the model choice's own levels, the runtime's persisted official models.
func (s *managedACPSession) officialModelEfforts(opts []acp.SessionConfigOption, modelID string) (levels []string, known bool) {
	mo := acp.ModelConfigOption(opts)
	if modelID == "" || modelID == "default" {
		if mo == nil {
			return nil, false
		}
		modelID = mo.CurrentString()
	}
	if cur, lv, _, ok := acp.CurrentModelEfforts(opts); ok && cur == modelID {
		return lv, true
	}
	if mo != nil {
		for _, ch := range mo.Choices() {
			if strings.TrimSpace(ch.Value) == modelID {
				if lv, _, ok := acp.ChoiceEfforts(ch); ok {
					return lv, true
				}
			}
		}
	}
	if e, ok := s.host.officialModelEntry(s.runtimeID, s.baseRuntimeID, modelID); ok && e.EffortsReported {
		return e.Efforts, true
	}
	return nil, false
}

// effortTarget decides where this turn's effort goes: configID "" = do not send. On the official track a level the
// agent did not offer for the turn's model is not sent (only stale data can pick one; the agent would refuse it and
// fail the turn) — the agent keeps its own level for that model.
func (s *managedACPSession) effortTarget(modelID, effort string) string {
	opts, _ := s.latestConfigOptions()
	configID := s.sessionEffortConfigID()
	if configID == "" || s.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		return configID
	}
	if levels, known := s.officialModelEfforts(opts, modelID); known && !slices.Contains(levels, effort) {
		log.Printf("acp-host: %s: model %q does not offer thinking level %q (offers %v); not sent", s.conversationID, modelID, effort, levels)
		return ""
	}
	return configID
}

// probeEffortsBySwitching reads every model's levels in a model probe session. models: the session's models with
// what session/new said (a fresh session: the current model's level is its default). An agent that gives levels only
// for its current model (a thinking-effort option) is switched to each model whose levels are still unknown; the
// full config state after the switch gives that model's levels, its current level is the model's default, and no
// thinking-effort option means the model has none. Config calls only — no prompt, no quota. Afterwards the session is
// switched back to the model and level it started on. failed: models whose switch failed (left unreported).
func probeEffortsBySwitching(ctx context.Context, sess *managedACPSession) (models []acp.DiscoveredModel, failed []string) {
	opts, _ := sess.latestConfigOptions()
	models = acp.ExtractDiscoveredModels(acp.SessionNewResult{ConfigOptions: opts})
	modelOpt := acp.ModelConfigOption(opts)
	effortOpt := acp.EffortConfigOption(opts)
	if modelOpt == nil || effortOpt == nil {
		return models, nil
	}
	modelCfgID, effortCfgID := modelOpt.ID, effortOpt.ID
	startModel, startEffort := modelOpt.CurrentString(), effortOpt.CurrentString()
	switched := false
	for i := range models {
		if models[i].EffortsReported {
			continue
		}
		id := models[i].ID
		cctx, cancel := context.WithTimeout(ctx, probeSwitchTimeout)
		after, err := sess.setConfigOption(cctx, modelCfgID, id)
		cancel()
		switched = switched || err == nil
		if err != nil {
			log.Printf("acp-host: model probe: switch to %q: %v", id, err)
			failed = append(failed, id)
			continue
		}
		cur, levels, current, ok := acp.CurrentModelEfforts(after)
		if cur != id {
			log.Printf("acp-host: model probe: asked for %q, the agent is on %q", id, cur)
			failed = append(failed, id)
			continue
		}
		models[i].EffortsReported = true
		if ok {
			models[i].Efforts = levels
			if slices.Contains(levels, current) {
				models[i].DefaultEffort = current
			}
		}
	}
	if switched && startModel != "" {
		cctx, cancel := context.WithTimeout(ctx, probeSwitchTimeout)
		if _, err := sess.setConfigOption(cctx, modelCfgID, startModel); err != nil {
			log.Printf("acp-host: model probe: switch back to %q: %v", startModel, err)
		} else if startEffort != "" {
			if _, err := sess.setConfigOption(cctx, effortCfgID, startEffort); err != nil {
				log.Printf("acp-host: model probe: set level back to %q: %v", startEffort, err)
			}
		}
		cancel()
	}
	return models, failed
}

// probeEffortsWarning is the probe reply's warning for models whose levels could not be read.
func probeEffortsWarning(failed []string) string {
	if len(failed) == 0 {
		return ""
	}
	return fmt.Sprintf("这些模型没拿到思考档位（切换模型失败）：%s", strings.Join(failed, "、"))
}
