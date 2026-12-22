package service

import (
	"context"
	"path"
	"strings"
	"time"

	"connectrpc.com/connect"
	j "vantaloom.dev/proto/gen/vantaloom/plugins/jev/v1"
	jc "vantaloom.dev/proto/gen/vantaloom/plugins/jev/v1/jevv1connect"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	fh "vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
)

// Remote nodes perform disk checks themselves. Only coarse directory categories
// and extensions enter the owner's JEV queue. Never send contents or absolute paths.
func (h *Handler) scoreRemoteSuggestions(parent context.Context, p *conversationPlan) {
	if h.env.KernelURL == "" {
		return
	}
	groups := map[string][]*sf.FileRollbackItem{}
	var queue []*j.RollbackCandidate
	for _, it := range p.report.Items {
		if it.NodeId == node.LocalID || it.Blocked || it.Conflict || it.Source != "heuristic" || it.Preference != "" {
			continue
		}
		rel := strings.ReplaceAll(it.Path, "\\", "/")
		dir := path.Dir(rel)
		ext := strings.ToLower(path.Ext(rel))
		id := fh.Digest([]string{it.NodeId, dir, ext})
		if len(groups[id]) == 0 {
			category := "other"
			switch v := strings.ToLower(path.Base(dir)); v {
			case "src":
				category = "source"
			case "gen":
				category = "generated"
			case "docs", "data", "output", "assets", "temp":
				category = v
			}
			queue = append(queue, &j.RollbackCandidate{Id: id, Category: category, Extension: ext, Text: ext == ".txt" || ext == ".json" || ext == ".csv"})
		}
		groups[id] = append(groups[id], it)
	}
	if len(queue) == 0 {
		return
	}
	for _, item := range queue {
		item.Count = uint32(len(groups[item.Id]))
	}
	ctx, cancel := context.WithTimeout(node.WithTargetNode(parent, node.LocalID), 2500*time.Millisecond)
	defer cancel()
	client := jc.NewJevServiceClient(h.env.CapabilityClient("jev"), h.env.KernelURL)
	cfg, err := client.GetJevSettings(ctx, connect.NewRequest(&j.GetJevSettingsRequest{}))
	if err != nil || cfg.Msg.Settings == nil || cfg.Msg.Settings.Disabled || cfg.Msg.Settings.DisableRollbackScores || cfg.Msg.Settings.ChannelModel == "" {
		return
	}
	threshold := cfg.Msg.Settings.RollbackConfidencePercent
	if threshold == 0 {
		threshold = 70
	}
	for len(queue) > 0 && ctx.Err() == nil {
		n := min(64, len(queue))
		res, err := client.ScoreRollbackCandidates(ctx, connect.NewRequest(&j.ScoreRollbackCandidatesRequest{Candidates: queue[:n]}))
		if err != nil {
			return
		}
		for _, v := range res.Msg.Scores {
			for _, it := range groups[v.Id] {
				it.Score = v.Score
				it.Confidence = v.Confidence
				it.Source = "jev"
				if v.Confidence != nil && v.GetConfidence()*100 >= float64(threshold) {
					if v.Score < .3 {
						it.Reason = "suggest_ignore"
					} else if v.Score >= .7 {
						it.Reason = "suggest_keep"
					}
				}
			}
		}
		if res.Msg.UnavailableReason != "" {
			return
		}
		queue = queue[n:]
	}
}
