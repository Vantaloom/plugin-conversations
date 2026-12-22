package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
	"vantaloom.dev/sdk/go/fsutil"
	"vantaloom.dev/sdk/go/node"
)

// Layout under <data>/projects/<project id>/ (spec 12: the project's own global things only — the index of its
// sessions by id, the central repository of the shared folder, the template; never a session's own folder):
//
//	project.json   the record below
//	shared.git/    the central repository (bare)
//
// A session's copy of the shared folder is in the session's scratchpad: <scratchpad>/shared.
const (
	projectFile = "project.json"
	centralDir  = "shared.git"
	copyDirName = "shared"

	maxTitleRunes = 120
)

var (
	errInvalidProjectID = errors.New("invalid project id")
	errNoSuchProject    = errors.New("no such project")
)

type machinePathRecord struct {
	NodeID   string `json:"nodeId"`
	Path     string `json:"path"`
	Label    string `json:"label,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// templateRecord is ProjectTemplate on disk.
type templateRecord struct {
	WorkspaceRoots          []string            `json:"workspaceRoots,omitempty"`
	ModelsSet               bool                `json:"modelsSet,omitempty"`
	AllowedModelIDs         []string            `json:"allowedModelIds,omitempty"`
	SubagentModelIDs        []string            `json:"subagentModelIds,omitempty"`
	SubagentInheritDisabled bool                `json:"subagentInheritDisabled,omitempty"`
	MachineID               string              `json:"machineId,omitempty"`
	AccessibleMachineIDs    []string            `json:"accessibleMachineIds,omitempty"`
	MachineWorkspaceRoots   []machinePathRecord `json:"machineWorkspaceRoots,omitempty"`
}

// projectRecord is a project on disk (project.json).
type projectRecord struct {
	ID              string         `json:"id"`
	Title           string         `json:"title"`
	Template        templateRecord `json:"template"`
	ConversationIDs []string       `json:"conversationIds"`
	Pinned          bool           `json:"pinned,omitempty"`
	CreatedAtUnixMs int64          `json:"createdAtUnixMs"`
	UpdatedAtUnixMs int64          `json:"updatedAtUnixMs"`
	Revision        uint64         `json:"revision"`
	OwnerNodeID     string         `json:"ownerNodeId,omitempty"`
	// Set while DeleteProject moves the sessions into a folder: a retry after a failure reuses that folder.
	DeletingFolderID string `json:"deletingFolderId,omitempty"`
}

func (p *projectRecord) clone() *projectRecord {
	cp := *p
	cp.ConversationIDs = slices.Clone(p.ConversationIDs)
	cp.Template = p.Template.clone()
	return &cp
}

func (t templateRecord) clone() templateRecord {
	t.WorkspaceRoots = slices.Clone(t.WorkspaceRoots)
	t.AllowedModelIDs = slices.Clone(t.AllowedModelIDs)
	t.SubagentModelIDs = slices.Clone(t.SubagentModelIDs)
	t.AccessibleMachineIDs = slices.Clone(t.AccessibleMachineIDs)
	t.MachineWorkspaceRoots = slices.Clone(t.MachineWorkspaceRoots)
	return t
}

func (p *projectRecord) toProto(defaultOwnerNodeID string) *projectsv1.Project {
	owner := strings.TrimSpace(p.OwnerNodeID)
	if owner == "" {
		owner = defaultOwnerNodeID
	}
	return &projectsv1.Project{
		Id:              p.ID,
		Title:           p.Title,
		Template:        p.Template.toProto(),
		ConversationIds: slices.Clone(p.ConversationIDs),
		Pinned:          p.Pinned,
		CreatedAtUnixMs: p.CreatedAtUnixMs,
		UpdatedAtUnixMs: p.UpdatedAtUnixMs,
		Revision:        p.Revision,
		OwnerNodeId:     owner,
	}
}

func (t templateRecord) toProto() *projectsv1.ProjectTemplate {
	var machineRoots []*commonv1.MachinePath
	for _, m := range t.MachineWorkspaceRoots {
		machineRoots = append(machineRoots, &commonv1.MachinePath{
			NodeId:   m.NodeID,
			Path:     m.Path,
			Label:    m.Label,
			ReadOnly: m.ReadOnly,
		})
	}
	return &projectsv1.ProjectTemplate{
		WorkspaceRoots:          slices.Clone(t.WorkspaceRoots),
		ModelsSet:               t.ModelsSet,
		AllowedModelIds:         slices.Clone(t.AllowedModelIDs),
		SubagentModelIds:        slices.Clone(t.SubagentModelIDs),
		SubagentInheritDisabled: t.SubagentInheritDisabled,
		MachineId:               t.MachineID,
		AccessibleMachineIds:    slices.Clone(t.AccessibleMachineIDs),
		MachineWorkspaceRoots:   machineRoots,
	}
}

func isValidWorkspacePathOrURI(p string) bool {
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, "machine://") {
		rest := p[len("machine://"):]
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return false
		}
		_, nativePath, _ := node.ParseWorkspaceURI(p, "")
		return node.IsAbsAnyOS(nativePath)
	}
	return node.IsAbsAnyOS(p)
}

// templateFromProto checks and normalises a template: folders absolute (across POSIX/Windows or machine://) and each once,
// sub-agent models among the allowed ones, no model lists when models are not set.
func templateFromProto(t *projectsv1.ProjectTemplate) (templateRecord, error) {
	var out templateRecord
	if t == nil {
		return out, nil
	}
	addMachineRoot := func(rec machinePathRecord) {
		cleanPath := node.CleanPathAnyOS(rec.Path)
		idx := slices.IndexFunc(out.MachineWorkspaceRoots, func(e machinePathRecord) bool {
			return e.NodeID == rec.NodeID && node.CleanPathAnyOS(e.Path) == cleanPath
		})
		if idx >= 0 {
			if rec.Label != "" && out.MachineWorkspaceRoots[idx].Label == "" {
				out.MachineWorkspaceRoots[idx].Label = rec.Label
			}
			if rec.ReadOnly {
				out.MachineWorkspaceRoots[idx].ReadOnly = true
			}
			return
		}
		out.MachineWorkspaceRoots = append(out.MachineWorkspaceRoots, rec)
	}
	for _, mr := range t.GetMachineWorkspaceRoots() {
		if mr == nil {
			continue
		}
		p := strings.TrimSpace(mr.GetPath())
		if p == "" {
			continue
		}
		if !node.IsAbsAnyOS(p) {
			return out, fmt.Errorf("machine folder %q is not an absolute path", mr.GetPath())
		}
		nID := strings.TrimSpace(mr.GetNodeId())
		if nID == "local" {
			nID = ""
		}
		addMachineRoot(machinePathRecord{
			NodeID:   nID,
			Path:     p,
			Label:    strings.TrimSpace(mr.GetLabel()),
			ReadOnly: mr.GetReadOnly(),
		})
	}
	for _, raw := range t.GetWorkspaceRoots() {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if !isValidWorkspacePathOrURI(p) {
			return out, fmt.Errorf("folder %q is not an absolute path", raw)
		}
		if strings.HasPrefix(strings.ToLower(p), "machine://") {
			nID, nativePath, _ := node.ParseWorkspaceURI(p, "")
			if nID == "local" {
				nID = ""
			}
			addMachineRoot(machinePathRecord{NodeID: nID, Path: nativePath})
			continue
		}
		if !slices.Contains(out.WorkspaceRoots, p) {
			out.WorkspaceRoots = append(out.WorkspaceRoots, p)
		}
	}
	var impliedMachines []string
	for _, rec := range out.MachineWorkspaceRoots {
		if !rec.ReadOnly && rec.NodeID != "" && !slices.Contains(impliedMachines, rec.NodeID) {
			impliedMachines = append(impliedMachines, rec.NodeID)
		}
	}
	out.ModelsSet = t.GetModelsSet()
	if out.ModelsSet {
		out.AllowedModelIDs = uniqueTrimmed(t.GetAllowedModelIds())
		for _, id := range uniqueTrimmed(t.GetSubagentModelIds()) {
			if !slices.Contains(out.AllowedModelIDs, id) {
				return out, fmt.Errorf("sub-agent model %q is not one of the allowed models", id)
			}
			out.SubagentModelIDs = append(out.SubagentModelIDs, id)
		}
		out.SubagentInheritDisabled = t.GetSubagentInheritDisabled()
	}
	out.MachineID = strings.TrimSpace(t.GetMachineId())
	if out.MachineID == "local" {
		out.MachineID = ""
	}
	out.AccessibleMachineIDs = uniqueTrimmed(append(slices.Clone(t.GetAccessibleMachineIds()), impliedMachines...))
	return out, nil
}

func uniqueTrimmed(in []string) []string {
	var out []string
	for _, raw := range in {
		if s := strings.TrimSpace(raw); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// cleanTitle: one line, not empty, at most maxTitleRunes.
func cleanTitle(raw string) (string, error) {
	t := strings.Join(strings.Fields(raw), " ")
	if t == "" {
		return "", errors.New("a project needs a name")
	}
	if utf8.RuneCountInString(t) > maxTitleRunes {
		return "", fmt.Errorf("a project name is at most %d characters", maxTitleRunes)
	}
	return t, nil
}

func newProjectID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "proj-" + hex.EncodeToString(b[:])
}

// validProjectID keeps ids to a safe file-name alphabet (they name folders).
func validProjectID(id string) error {
	if id == "" || len(id) > 64 {
		return errInvalidProjectID
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return fmt.Errorf("%w: %q", errInvalidProjectID, id)
		}
	}
	return nil
}

func (s *Service) projectDir(id string) string { return filepath.Join(s.root, id) }

// saveRecord writes project.json (atomically).
func (s *Service) saveRecord(p *projectRecord) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(filepath.Join(s.projectDir(p.ID), projectFile), b, true)
}

// loadRecords reads every project. A folder without project.json (a creation cut short, or a delete whose files could
// not all be removed) is not a project; the storage page lists it as an orphan to clean.
func (s *Service) loadRecords() (map[string]*projectRecord, error) {
	out := map[string]*projectRecord{}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || validProjectID(e.Name()) != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.root, e.Name(), projectFile))
		if errors.Is(err, fs.ErrNotExist) {
			log.Printf("[projects] %s has no %s: not a project (an orphan for the storage page)", e.Name(), projectFile)
			continue
		}
		if err != nil {
			return nil, err
		}
		var p projectRecord
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("project %s: %w", e.Name(), err)
		}
		if p.ID != e.Name() {
			return nil, fmt.Errorf("project %s: its record names %q", e.Name(), p.ID)
		}
		out[p.ID] = &p
	}
	return out, nil
}
