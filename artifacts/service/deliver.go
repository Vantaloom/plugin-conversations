package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/sdk/go/node"
)

const (
	pluginID         = "builtin.artifacts"
	deliverTool      = "vantaloom_deliver_artifact"
	MaxArtifactBytes = 8 << 20
)

type Ledger interface {
	PutArtifact(context.Context, *connect.Request[conversationsv1.PutArtifactRequest]) (*connect.Response[conversationsv1.PutArtifactResponse], error)
}
type ConversationsReader interface {
	GetConversation(context.Context, *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error)
}
type RemoteWorkspaceReader interface {
	ReadWorkspaceBinaryStream(context.Context, *connect.Request[wfv1.ReadWorkspaceBinaryStreamRequest]) (*connect.ServerStreamForClient[wfv1.ReadWorkspaceBinaryStreamResponse], error)
}
type ActionGrantChecker interface {
	CheckActionGrant(context.Context, *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error)
}

type Capability struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	SelfNodeID     string
	Ledger         Ledger
	Conversations  ConversationsReader
	WorkspaceFiles RemoteWorkspaceReader
	Harness        ActionGrantChecker
	LoomNet        loomnetv1connect.LoomNetServiceClient
}

const deliverSchema = `{"type":"object","properties":{` +
	`"path":{"type":"string","description":"The file to deliver: an absolute path, a path relative to the workspace folder, or machine://<nodeId>/<path>"},` +
	`"machine":{"type":"string","description":"Optional authorized remote machine ID where the file resides (omit for this session's machine)"},` +
	`"title":{"type":"string","description":"Optional display name/title override for the delivered artifact"},` +
	`"mime_type":{"type":"string","description":"Optional MIME type override for the delivered artifact"},` +
	`"summary":{"type":"string","description":"Optional brief summary of the delivered artifact"}` +
	`},"required":["path"]}`

const deliverDescription = "Deliver a finished file to the user as an artifact. Vantaloom keeps a snapshot of the file as it is " +
	"now (editing the file afterwards does not change what was delivered; delivering a file with the same name again in this " +
	"conversation makes a new version, and the user sees the latest) and shows it as a card under your reply that opens a " +
	"preview (HTML, Markdown, images, SVG, code and text are rendered). Deliver what the user asked you to produce or should " +
	"look at — a report, a page, a chart, a document — not every file you touched. Files up to 8 MiB, one per call. " +
	"Pass optional `machine` (or `machine://<id>/<path>`) to deliver a file produced on an authorized remote machine into this conversation. " +
	"The result is a marker of the form [[artifact:<type> artifact://<id>|<name>]], for example " +
	"[[artifact:file artifact://art_123|report.html]]: copy it verbatim into your reply where you mention the artifact; " +
	"it is shown as a link that opens the artifact. Do not invent such markers yourself."

func (c Capability) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      pluginID,
		PluginVersion: "3.0.0",
		Tools: []*harnessv1.CapabilityToolDescriptor{{
			Name:            deliverTool,
			Title:           "Deliver Artifact",
			Description:     deliverDescription,
			InputSchemaJson: deliverSchema,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
			OwnerPluginId:   pluginID,
			CrossAgent:      true,
			AlwaysLoad:      true,
		}},
	}), nil
}

func (c Capability) InvokeCapabilityTool(ctx context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	msg := req.Msg
	if msg.GetToolName() != deliverTool {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("unknown tool %q", msg.GetToolName()))
	}
	marker, err := c.deliver(ctx, msg)
	if err != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: err.Error(), IsError: true}), nil
	}
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: marker}), nil
}

func (c Capability) deliver(ctx context.Context, msg *harnessv1.InvokeCapabilityToolRequest) (string, error) {
	if c.Ledger == nil {
		return "", errors.New("the conversations service is unavailable")
	}
	var args struct {
		Path     string `json:"path"`
		Machine  string `json:"machine"`
		Title    string `json:"title"`
		Name     string `json:"name"`
		MimeType string `json:"mime_type"`
		Summary  string `json:"summary"`
	}
	raw := strings.TrimSpace(msg.GetArgumentsJson())
	if raw == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	convID := strings.TrimSpace(msg.GetConversationId())
	if convID == "" {
		return "", errors.New("artifacts belong to a conversation, and this call has none")
	}
	roundID := strings.TrimSpace(msg.GetRoundId())
	if roundID == "" {
		return "", errors.New("artifacts can only be delivered during a turn (no active round)")
	}

	selfNode := c.SelfNodeID
	if strings.TrimSpace(selfNode) == "" {
		selfNode = node.LocalID
	}
	targetNode := strings.TrimSpace(args.Machine)
	rawPath := strings.TrimSpace(args.Path)
	if uriNode, uriPath, isRemoteURI := node.ParseWorkspaceURI(rawPath, selfNode); isRemoteURI {
		resURI, rErr := node.ResolveFleetMachine(ctx, c.LoomNet, selfNode, uriNode)
		if rErr != nil {
			return "", rErr
		}
		if targetNode != "" {
			resExplicit, eErr := node.ResolveFleetMachine(ctx, c.LoomNet, selfNode, targetNode)
			if eErr != nil {
				return "", eErr
			}
			if !node.IsLocal(resExplicit, selfNode) && !node.IsLocal(resURI, selfNode) && resExplicit != resURI {
				return "", fmt.Errorf("conflicting machine %q and URI %q", targetNode, rawPath)
			}
		}
		targetNode = resURI
		rawPath = uriPath
	} else {
		if strings.HasPrefix(strings.ToLower(rawPath), "machine://") && uriPath != "" {
			rawPath = uriPath
		}
		if targetNode != "" {
			resExplicit, eErr := node.ResolveFleetMachine(ctx, c.LoomNet, selfNode, targetNode)
			if eErr != nil {
				return "", eErr
			}
			targetNode = resExplicit
		}
	}
	if targetNode == "" && !node.IsLocal(msg.GetTargetNodeId(), selfNode) {
		targetNode = msg.GetTargetNodeId()
	}

	var (
		data       []byte
		name       string
		sourcePath string
		err        error
	)
	if !node.IsLocal(targetNode, selfNode) {
		targetNode = node.NormalizeID(targetNode)
		data, name, sourcePath, err = c.readRemoteSnapshot(ctx, convID, strings.TrimSpace(msg.GetModeId()), targetNode, rawPath, selfNode)
		if err != nil {
			return "", err
		}
	} else {
		path, pErr := resolveDeliverablePath(rawPath, msg.GetWorkspaceRoot(), msg.GetWorkspaceRoots(), msg.GetReadableDirs())
		if pErr != nil {
			return "", pErr
		}
		data, err = readSnapshot(path)
		if err != nil {
			return "", err
		}
		name = filepath.Base(path)
		sourcePath = path
	}

	sourceName := name
	if customTitle := strings.TrimSpace(args.Title); customTitle != "" {
		name = customTitle
	} else if customName := strings.TrimSpace(args.Name); customName != "" {
		name = customName
	}
	classifyName := name
	if !hasKnownArtifactExt(classifyName) {
		classifyName = sourceName
	}
	class := classify(classifyName, data)
	mimeType := class.mime
	if customMime := strings.TrimSpace(args.MimeType); customMime != "" {
		mimeType = customMime
	}
	put := &conversationsv1.PutArtifactRequest{
		Meta:           &commonv1.CommandMeta{CommandId: msg.GetToolCallId()},
		ConversationId: convID,
		Name:           name,
		Summary:        strings.TrimSpace(args.Summary),
		Kind:           class.kind,
		MimeType:       mimeType,
		Data:           data,
		RoundId:        roundID,
		SourcePath:     sourcePath,
	}
	if mimeType == "image/svg+xml" {
		if w, h, ok := svgSize(data); ok {
			put.ImageDimensions = &commonv1.ImageDimensions{Width: w, Height: h, Format: "svg"}
		}
	}
	res, err := c.Ledger.PutArtifact(ctx, connect.NewRequest(put))
	if err != nil {
		return "", fmt.Errorf("could not record the artifact: %v", err)
	}
	return Marker(class.marker, res.Msg.GetArtifact().GetId(), name), nil
}

func (c Capability) readRemoteSnapshot(ctx context.Context, convID, modeID, targetNode, rawPath, selfNode string) ([]byte, string, string, error) {
	if c.Conversations == nil {
		if r, ok := c.Ledger.(ConversationsReader); ok {
			c.Conversations = r
		}
	}
	if c.Conversations == nil {
		return nil, "", "", errors.New("cannot verify remote machine authorization: conversations reader unavailable")
	}
	if c.WorkspaceFiles == nil {
		return nil, "", "", errors.New("workspace-files service is unavailable for remote artifact delivery")
	}
	convRes, err := c.Conversations.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		ConversationId: convID,
	}))
	if err != nil {
		return nil, "", "", fmt.Errorf("verify conversation authorization: %v", err)
	}
	conv := convRes.Msg.GetConversation()
	_, remoteMounts, mountNodes := node.PartitionWorkspaces(conv.GetWorkspaceRoots(), conv.GetRemoteWorkspaces(), selfNode)
	authorized := false
	for _, id := range conv.GetAccessibleMachineIds() {
		if node.NormalizeID(id) == targetNode {
			authorized = true
			break
		}
	}
	var mountRoots []string
	for _, m := range remoteMounts {
		if m != nil && node.NormalizeID(m.GetNodeId()) == targetNode {
			authorized = true
			if p := strings.TrimSpace(m.GetPath()); p != "" {
				cleanRoot := node.CleanPathAnyOS(p)
				if cleanRoot != "" && !slices.Contains(mountRoots, cleanRoot) {
					mountRoots = append(mountRoots, cleanRoot)
				}
			}
		}
	}
	for _, mn := range mountNodes {
		if node.NormalizeID(mn) == targetNode {
			authorized = true
		}
	}
	if !authorized {
		return nil, "", "", fmt.Errorf("access denied: machine %q is not in conversation %s accessible_machine_ids", targetNode, convID)
	}

	remoteOS := "linux"
	for _, r := range append([]string{rawPath}, mountRoots...) {
		if winDriveRe.MatchString(r) || strings.Contains(r, `\`) {
			remoteOS = "windows"
			break
		}
	}
	candidates, _, err := deliverableCandidatesForOS(rawPath, mountRoots, nil, remoteOS, "", "/tmp")
	if err != nil {
		return nil, "", "", err
	}
	primaryRoot := ""
	if len(mountRoots) > 0 {
		primaryRoot = mountRoots[0]
	}

	rCtx := node.WithTargetNode(ctx, targetNode)
	var lastErr error
	for _, cand := range candidates {
		cleanCand := node.CleanPathAnyOS(cand)
		var readableDirs []string
		if !isInsideRemoteMounts(cleanCand, mountRoots, remoteOS) {
			if c.Harness == nil {
				return nil, "", "", fmt.Errorf("access denied: path %q is outside mounted workspaces on machine %q (approval gate unavailable)", cleanCand, targetNode)
			}
			parentDir := remoteParentDir(cleanCand)
			scopeKey := fmt.Sprintf("deliver_outside@%s:%s", targetNode, parentDir)
			gRes, gErr := c.Harness.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
				Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
				ConversationId: convID,
				ScopeKey:       scopeKey,
				Title:          fmt.Sprintf("交付工作区外远程文件 %s", cleanCand),
				Detail:         node.FormatWorkspaceURI(targetNode, cleanCand),
				RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
				ModeId:         modeID,
				TargetNodeId:   targetNode,
			}))
			if gErr != nil {
				return nil, "", "", fmt.Errorf("outside-workspace artifact approval check failed: %v", gErr)
			}
			if !gRes.Msg.GetAllowed() {
				reason := strings.TrimSpace(gRes.Msg.GetReason())
				if reason == "" {
					reason = fmt.Sprintf("access denied: path %q is outside mounted workspaces on machine %q", cleanCand, targetNode)
				}
				return nil, "", "", errors.New(reason)
			}
			readableDirs = []string{parentDir}
		}

		if c.Harness != nil {
			detailBytes, _ := json.Marshal(map[string]string{"path": cleanCand})
			s2Req := connect.NewRequest(&harnessv1.CheckActionGrantRequest{
				Meta:           &commonv1.CommandMeta{TargetNodeId: targetNode},
				ConversationId: convID,
				ScopeKey:       deliverTool,
				Title:          "Deliver remote artifact " + cleanCand,
				Detail:         string(detailBytes),
				RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
				ModeId:         modeID,
				TargetNodeId:   targetNode,
			})
			s2Req.Header().Set(node.HeaderHarnessStage2, "1")
			s2Res, s2Err := c.Harness.CheckActionGrant(rCtx, s2Req)
			if s2Err != nil {
				return nil, "", "", fmt.Errorf("remote target policy check failed: %v", s2Err)
			}
			if !s2Res.Msg.GetAllowed() {
				reason := strings.TrimSpace(s2Res.Msg.GetReason())
				if reason == "" {
					reason = fmt.Sprintf("access denied by remote machine %q harness policy for %q", targetNode, cleanCand)
				}
				return nil, "", "", errors.New(reason)
			}
		}

		data, readErr := c.streamRemoteFileBytes(rCtx, convID, targetNode, cleanCand, primaryRoot, mountRoots, readableDirs)
		if readErr != nil {
			if connect.CodeOf(readErr) == connect.CodeNotFound {
				lastErr = fmt.Errorf("file not found on %s: %s", targetNode, cleanCand)
				continue
			}
			return nil, "", "", readErr
		}
		return data, baseLeafOf(cleanCand), node.FormatWorkspaceURI(targetNode, cleanCand), nil
	}
	if lastErr != nil {
		return nil, "", "", lastErr
	}
	return nil, "", "", fmt.Errorf("file not found on %s: %s", targetNode, rawPath)
}

func (c Capability) streamRemoteFileBytes(
	rCtx context.Context,
	convID, targetNode, cleanCand, primaryRoot string,
	mountRoots, readableDirs []string,
) ([]byte, error) {
	readReq := connect.NewRequest(&wfv1.ReadWorkspaceBinaryStreamRequest{
		Target:         &commonv1.NodeTarget{NodeId: targetNode},
		ConversationId: convID,
		Path:           cleanCand,
		WorkspaceRoot:  primaryRoot,
		WorkspaceRoots: mountRoots,
		ReadableDirs:   readableDirs,
		MaxBytes:       MaxArtifactBytes,
		FailIfLarger:   true,
	})
	readReq.Header().Set(node.HeaderHarnessStage2, "1")
	stream, err := c.WorkspaceFiles.ReadWorkspaceBinaryStream(rCtx, readReq)
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	var buf bytes.Buffer
	gotFrame := false
	for stream.Receive() {
		gotFrame = true
		frame := stream.Msg()
		if frame.GetTotalBytes() > MaxArtifactBytes {
			return nil, fmt.Errorf("%s is %d bytes; an artifact can be at most %d bytes (8 MiB)", cleanCand, frame.GetTotalBytes(), MaxArtifactBytes)
		}
		if chunk := frame.GetData(); len(chunk) > 0 {
			if buf.Len()+len(chunk) > MaxArtifactBytes {
				return nil, fmt.Errorf("%s exceeds %d bytes (8 MiB)", cleanCand, MaxArtifactBytes)
			}
			_, _ = buf.Write(chunk)
		}
		if frame.GetEof() {
			break
		}
	}
	if sErr := stream.Err(); sErr != nil {
		return nil, sErr
	}
	if !gotFrame || buf.Len() == 0 {
		return nil, fmt.Errorf("%s is empty", cleanCand)
	}
	return buf.Bytes(), nil
}

func isInsideRemoteMounts(absCand string, mountRoots []string, remoteOS string) bool {
	cleanCand := strings.ReplaceAll(node.CleanPathAnyOS(absCand), `\`, "/")
	if remoteOS == "windows" {
		cleanCand = strings.ToLower(cleanCand)
	}
	for _, mr := range mountRoots {
		cleanRoot := strings.TrimRight(strings.ReplaceAll(node.CleanPathAnyOS(mr), `\`, "/"), "/")
		if cleanRoot == "" {
			continue
		}
		if remoteOS == "windows" {
			cleanRoot = strings.ToLower(cleanRoot)
		}
		if strings.HasPrefix(cleanCand, cleanRoot+"/") {
			return true
		}
	}
	return false
}

func remoteParentDir(absCand string) string {
	clean := node.CleanPathAnyOS(absCand)
	idx := max(strings.LastIndexByte(clean, '/'), strings.LastIndexByte(clean, '\\'))
	if idx < 0 {
		return clean
	}
	if idx == 0 {
		return "/"
	}
	parent := clean[:idx]
	if len(parent) == 2 && parent[1] == ':' {
		return parent + `\`
	}
	return parent
}

func Marker(markerType, id, name string) string {
	label := strings.Map(func(r rune) rune {
		switch r {
		case '|', '[', ']', '\r', '\n':
			return -1
		}
		return r
	}, name)
	return fmt.Sprintf("[[artifact:%s artifact://%s|%s]]", markerType, id, strings.TrimSpace(label))
}

func readSnapshot(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("file not found: %s", path)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %v", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder: deliver files, one per call", path)
	}
	if info.Size() > MaxArtifactBytes {
		return nil, fmt.Errorf("%s is %d bytes; an artifact can be at most %d bytes (8 MiB)", path, info.Size(), MaxArtifactBytes)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %v", path, err)
	}
	if len(data) > MaxArtifactBytes {
		return nil, fmt.Errorf("%s grew past %d bytes (8 MiB) while it was read", path, MaxArtifactBytes)
	}
	return data, nil
}
