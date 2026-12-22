package service

import (
	"connectrpc.com/connect"
	"context"
	"errors"
	"slices"
	"testing"
	common "vantaloom.dev/proto/gen/vantaloom/common/v1"
	ac "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	cv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	sc "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/sdk/go/node"
)

type scopedTimeline struct{ *fakeConvClientForRollback }

func (s scopedTimeline) ManageTimeline(_ context.Context, r *connect.Request[cv.ManageTimelineRequest]) (*connect.Response[cv.ManageTimelineResponse], error) {
	return connect.NewResponse(&cv.ManageTimelineResponse{Result: &cv.TruncateAfterRoundResponse{Conversation: &cv.ConversationItem{
		Id: r.Msg.Request.ConversationId, WorkspaceRoots: []string{"/local"}, RemoteWorkspaces: []*common.MachinePath{{NodeId: "live", Path: "/project"}, {NodeId: "gone", Path: "/proj"}, {NodeId: "ro", Path: "/readonly", ReadOnly: true}},
	}, TimelineDigest: "test"}}), nil
}

type scopedFiles struct{ sc.FileHistoryServiceClient }

func (scopedFiles) PlanFileRollback(ctx context.Context, r *connect.Request[sf.PlanFileRollbackRequest]) (*connect.Response[sf.PlanFileRollbackResponse], error) {
	n := node.TargetNodeFrom(ctx)
	if n == "gone" {
		return nil, errors.New("offline")
	}
	if n == "ro" {
		panic("read-only node was targeted")
	}
	return connect.NewResponse(&sf.PlanFileRollbackResponse{Report: &sf.FileRollbackReport{PlanDigest: n, Items: []*sf.FileRollbackItem{{Path: r.Msg.Operation.Roots[0] + "/test.go", Selected: true}}, Affected: 1}}), nil
}
func TestRollbackMixedFleetSkipsOfflineAndReadOnly(t *testing.T) {
	h := &Handler{dataDir: t.TempDir(), convClient: scopedTimeline{&fakeConvClientForRollback{rounds: []*cv.RoundSummary{{RoundId: "r1"}, {RoundId: "r2", RoundIndex: 1}}}}, historyClient: scopedFiles{}}
	p, e := h.planSmart(context.Background(), &ac.RollbackContextRequest{ConversationId: "conv", RoundId: "r2"})
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(p.nodes, []string{"live", "local"}) || p.report.Affected != 2 || len(p.report.Warnings) < 3 || len(p.dropped) != 1 {
		t.Fatalf("scope=%v warnings=%v", p.nodes, p.report.Warnings)
	}
	if p.operations["live"].Roots[0] != "/project" || !p.operations["live"].Remote {
		t.Fatal("remote root")
	}
}
