package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

type projectToolsCap struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
}

func (projectToolsCap) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId: "builtin.projects",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_project_status", RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY, ReadOnly: true, CrossAgent: true, ProjectSessionsOnly: true},
			{Name: "everyone_tool", RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY, ReadOnly: true},
		},
	}), nil
}

type projectConvs struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	fail bool
}

func (p *projectConvs) GetConversation(_ context.Context, req *connect.Request[convv1.GetConversationRequest]) (*connect.Response[convv1.GetConversationResponse], error) {
	if p.fail {
		return nil, connect.NewError(connect.CodeInternal, errors.New("store broke"))
	}
	switch req.Msg.GetConversationId() {
	case "in-project":
		return connect.NewResponse(&convv1.GetConversationResponse{Conversation: &convv1.ConversationItem{Id: "in-project", ProjectId: "proj-1"}}), nil
	case "loose":
		return connect.NewResponse(&convv1.GetConversationResponse{Conversation: &convv1.ConversationItem{Id: "loose"}}), nil
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("no such conversation"))
}

// L58: the shared-folder tools are listed only for a conversation in a project; a conversation the store does not
// know (model probe) or no conversation gets the rest; a store that cannot answer fails the listing.
func TestProjectOnlyToolsListedForProjectConversations(t *testing.T) {
	mux := http.NewServeMux()
	cPath, cH := harnessv1connect.NewHarnessCapabilityServiceHandler(projectToolsCap{})
	mux.Handle(cPath, cH)
	convs := &projectConvs{}
	vPath, vH := conversationsv1connect.NewConversationsServiceHandler(convs)
	mux.Handle(vPath, vH)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h, err := NewHandler(t.TempDir(), Options{
		ConversationsClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{
			"harness.capability.projects": harnessv1connect.NewHarnessCapabilityServiceClient(srv.Client(), srv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	names := func(conv string) ([]string, error) {
		res, err := h.ListCapabilityTools(context.Background(), connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{ConversationId: conv}))
		if err != nil {
			return nil, err
		}
		var out []string
		for _, td := range res.Msg.GetTools() {
			out = append(out, td.GetName())
			if td.GetName() == "vantaloom_project_status" && !td.GetProjectSessionsOnly() {
				t.Errorf("the listing drops the project-only mark")
			}
		}
		return out, nil
	}
	for conv, want := range map[string]bool{"in-project": true, "loose": false, "_probe_models_x": false, "": false} {
		got, err := names(conv)
		if err != nil {
			t.Fatalf("%q: %v", conv, err)
		}
		if slices.Contains(got, "vantaloom_project_status") != want || !slices.Contains(got, "everyone_tool") {
			t.Errorf("%q lists %v", conv, got)
		}
	}
	convs.fail = true
	if _, err := names("in-project"); err == nil {
		t.Fatal("a store that cannot answer must fail the listing, not guess")
	}
}
