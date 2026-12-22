package service

import (
	"context"
	"encoding/json"
	"log"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	jev "vantaloom.dev/proto/gen/vantaloom/plugins/jev/v1"
	"vantaloom.dev/sdk/go/config"
	fh "vantaloom.dev/sdk/go/filehistory"
)

type scoreQueue struct {
	mu      sync.Mutex
	pending map[string]*jev.RollbackCandidate
	keys    map[string]string
	rounds  int
	timer   *time.Timer
	busy    bool
}
type scoreEntry struct {
	Channel string
	Feature string
	Value   fh.Decision
}

func (h *FileHistory) scorePath() string { return filepath.Join(h.sessions.root, "scope-scores.json") }
func (h *FileHistory) cachedScores() map[string]scoreEntry {
	m := map[string]scoreEntry{}
	if b, err := os.ReadFile(h.scorePath()); err == nil {
		if json.Unmarshal(b, &m) != nil || m == nil {
			return map[string]scoreEntry{}
		}
	}
	return m
}

func candidate(c fh.MutationChange) *jev.RollbackCandidate {
	d := fh.Classify(c.Path, c.Before.IsDir || c.After.IsDir, false, false, nil)
	if d.Source != "heuristic" {
		return nil
	}
	cat := "other"
	switch dir := strings.ToLower(filepath.Base(filepath.Dir(c.Path))); dir {
	case "output", "exports", "out":
		cat = "output"
	case "gen", "generated":
		cat = "generated"
	case "src", "source":
		cat = "source"
	case "data", "docs", "assets", "temp":
		cat = dir
	}
	size := max(c.Before.Size, c.After.Size)
	item := &jev.RollbackCandidate{Extension: strings.ToLower(filepath.Ext(c.Path)), Category: cat, SizeBucket: uint64(bits.Len64(uint64(size))), Count: 1}
	switch item.Extension {
	case ".txt", ".json", ".csv", ".yaml", ".sql", ".md":
		item.Text = true
	}
	item.Id = fh.Digest([]any{cat, item.Extension, item.SizeBucket, filepath.Dir(c.Path)})
	return item
}

type scoreBudget struct {
	Channel    string
	Rounds     int
	Idle       time.Duration
	Confidence float64
}

func (h *FileHistory) scoreConfig() scoreBudget {
	var cfg scoreBudget
	if h.rollback.scorer == nil {
		return cfg
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	r, e := h.rollback.scorer.GetJevSettings(ctx, connect.NewRequest(&jev.GetJevSettingsRequest{}))
	if e != nil || r.Msg.Settings == nil {
		return cfg
	}
	s := r.Msg.Settings
	if s.Disabled || s.DisableRollbackScores || s.ChannelModel == "" {
		return cfg
	}
	cfg.Channel = fh.Digest([]string{s.ChannelModel, "v1"})
	cfg.Rounds = int(s.RollbackRounds)
	if cfg.Rounds == 0 {
		cfg.Rounds = 3
	}
	cfg.Idle = time.Duration(s.RollbackIdleSec) * time.Second
	if cfg.Idle == 0 {
		cfg.Idle = 30 * time.Second
	}
	cfg.Confidence = float64(s.RollbackConfidencePercent) / 100
	if cfg.Confidence == 0 {
		cfg.Confidence = .7
	}
	return cfg
}
func (h *FileHistory) queueScores(changes []fh.MutationChange) {
	cfg := h.scoreConfig()
	if cfg.Channel == "" {
		return
	}
	if h.rollback.scorer == nil {
		return
	}
	g := &h.rollback.scores
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending == nil {
		g.pending = map[string]*jev.RollbackCandidate{}
		g.keys = map[string]string{}
	}
	existing := h.cachedScores()
	for _, c := range changes {
		v := candidate(c)
		if v == nil {
			continue
		}
		key := fh.RollbackKey(c.Path)
		if old, ok := existing[key]; ok && old.Channel == cfg.Channel && old.Feature == v.Id {
			continue
		}
		if prev := g.pending[v.Id]; prev != nil {
			prev.Count++
		} else {
			g.pending[v.Id] = v
		}
		g.keys[key] = v.Id
	}
	if len(g.pending) == 0 {
		return
	}
	g.rounds++
	if g.timer != nil {
		g.timer.Stop()
	}
	delay := cfg.Idle
	if g.rounds >= cfg.Rounds {
		delay = 0
	}
	g.timer = time.AfterFunc(delay, func() { h.scorePending(25 * time.Second) })
}
func (h *FileHistory) scorePending(timeout time.Duration) {
	g := &h.rollback.scores
	g.mu.Lock()
	if g.busy || len(g.pending) == 0 {
		g.mu.Unlock()
		return
	}
	g.busy = true
	list, keys := g.pending, g.keys
	g.pending, g.keys, g.rounds = nil, nil, 0
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.busy = false
		if len(g.pending) > 0 {
			g.timer = time.AfterFunc(30*time.Second, func() { h.scorePending(25 * time.Second) })
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cfg := h.scoreConfig()
	if cfg.Channel == "" {
		return
	}
	scores := h.cachedScores()
	var input []*jev.RollbackCandidate
	for _, c := range list {
		input = append(input, c)
	}
	byID := map[string]fh.Decision{}
	for len(input) > 0 {
		n := min(64, len(input))
		out, e := h.rollback.scorer.ScoreRollbackCandidates(ctx, connect.NewRequest(&jev.ScoreRollbackCandidatesRequest{Candidates: input[:n]}))
		if e != nil {
			log.Printf("[rollback] optional scoring unavailable: %v", e)
			break
		}
		for _, v := range out.Msg.Scores {
			byID[v.Id] = fh.Decision{Source: "jev", Reason: "scored", Score: v.Score, Confidence: v.Confidence, Excluded: v.Confidence != nil && *v.Confidence >= cfg.Confidence && v.Score < .3}
		}
		if out.Msg.UnavailableReason != "" {
			break
		}
		input = input[n:]
	}
	if len(byID) == 0 {
		return
	}
	for key, id := range keys {
		if v, ok := byID[id]; ok {
			scores[key] = scoreEntry{cfg.Channel, id, v}
		}
	}
	b, err := json.Marshal(scores)
	if err == nil {
		err = config.WriteFileAtomic(h.scorePath(), b, 0600)
	}
	if err != nil {
		log.Printf("[rollback] persist advisory scores: %v", err)
	}
}
