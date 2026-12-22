package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"

	"vantaloom.dev/plugins/conversations/projects/sharedrepo"
)

// TurnContext is `agent.turn-context.project`: acp-host asks it at the start of every turn of a non-official agent,
// before the prompt goes out. For a session in a project it first brings the session's copy of the shared folder up
// to date (12-16: when the agent starts working), then tells the agent once (fingerprinted) that the folder exists and
// how it may be changed. Where the copy stands is not said here (only the tools say it). Nothing here fails a turn.
type TurnContext struct {
	acp_hostv1connect.UnimplementedAgentTurnContextServiceHandler
	s *Service
}

func (s *Service) TurnContext() *TurnContext { return &TurnContext{s: s} }

const leftProjectText = "<vantaloom_project>\nThis session is no longer in a Vantaloom project: its shared folder is no longer " +
	"kept up to date and the project tools are gone.\n</vantaloom_project>"

func (t *TurnContext) ProvideTurnContext(ctx context.Context, req *connect.Request[acphostv1.ProvideTurnContextRequest]) (*connect.Response[acphostv1.ProvideTurnContextResponse], error) {
	s := t.s
	convID := req.Msg.GetConversationId()
	// Asked on every turn of every session: once the directory has been read, a session the plugin does not know is
	// not in a project (no round trip to the store).
	m, known := s.knownMember(convID)
	if !known {
		var err error
		if m, err = s.memberFor(ctx, convID); err != nil {
			log.Printf("[projects] turn context for %s: %v", convID, err)
		}
	}
	var p *projectRecord
	if m != nil {
		p = s.projectOf(m.ProjectID)
	}
	if p == nil {
		// No fingerprint: acp-host appends this only to an agent that was told about a project before.
		return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{Text: leftProjectText}), nil
	}
	dir := s.syncOnActivity(ctx, convID)
	if dir == "" {
		if d, err := s.copyDirOf(ctx, convID); err == nil {
			dir = d
		}
	}
	text := fmt.Sprintf("<vantaloom_project>\nThis session is in the Vantaloom project %q. The project's shared folder — the same "+
		"for every session of the project — is %s: a git working copy brought to the project's latest commit whenever you start "+
		"working. %s there lists the project's sessions (kept by Vantaloom, read-only). Read anything there freely; change files "+
		"there only with the vantaloom_project_* tools (write / edit / delete commit to the project at once; "+
		"vantaloom_project_status and vantaloom_project_pull for the rest). Keep the project's conventions, rules and to-dos "+
		"there for the other sessions.\n</vantaloom_project>", p.Title, dir, sharedrepo.RosterFile)
	sum := sha256.Sum256([]byte(text))
	res := &acphostv1.ProvideTurnContextResponse{Fingerprint: hex.EncodeToString(sum[:8]), Text: text}
	if dir != "" {
		res.ReadableDirs = []string{dir}
	}
	return connect.NewResponse(res), nil
}
