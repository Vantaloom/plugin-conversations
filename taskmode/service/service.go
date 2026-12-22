package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"connectrpc.com/connect"

	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
)

func (s *Service) GetTaskMode(_ context.Context, req *connect.Request[tmv1.GetTaskModeRequest]) (*connect.Response[tmv1.GetTaskModeResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	s.mu.Lock()
	if req.Header().Get("X-Vantaloom-Reload-Task") == "1" {
		p, err := s.recordPath(convID)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		raw, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			delete(s.records, convID)
		} else {
			var rec taskRecord
			if err != nil || json.Unmarshal(raw, &rec) != nil || rec.ConversationID != convID {
				s.mu.Unlock()
				return nil, errors.New("could not reload restored plan")
			}
			s.records[convID] = &rec
		}
		defer s.notifyUpdated(convID)
	}
	var state *tmv1.TaskModeState
	if rec := s.getRecordLocked(convID); rec != nil {
		state = s.stateProto(rec)
	} else {
		state = s.stateProto(newTaskRecord(convID))
	}
	s.mu.Unlock()
	return connect.NewResponse(&tmv1.GetTaskModeResponse{State: state}), nil
}

func (s *Service) SetTaskMode(ctx context.Context, req *connect.Request[tmv1.SetTaskModeRequest]) (*connect.Response[tmv1.SetTaskModeResponse], error) {
	msg := req.Msg
	convID := strings.TrimSpace(msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	var obj, fw, dn string
	var err error
	if msg.Objective != nil {
		if obj, err = clampTextRunes(msg.GetObjective(), MaxObjectiveRunes); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("objective: %w", err))
		}
	}
	if msg.Framework != nil {
		if fw, err = clampTextRunes(msg.GetFramework(), MaxPlanSectionRunes); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("framework: %w", err))
		}
	}
	if msg.DecisionsAndNotes != nil {
		if dn, err = clampTextRunes(msg.GetDecisionsAndNotes(), MaxPlanSectionRunes); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("decisions_and_notes: %w", err))
		}
	}

	s.mu.Lock()
	rec := s.getOrCreateLocked(convID)
	if msg.Active != nil {
		if msg.GetActive() {
			s.activateRecordLocked(rec, "")
		} else {
			rec.Status = StatusInactive
		}
	}
	if msg.AutoContinue != nil {
		rec.AutoContinue = msg.GetAutoContinue()
	}
	if msg.Objective != nil {
		rec.Objective = obj
	}
	planEdited := false
	if msg.Framework != nil {
		rec.Plan.Framework = fw
		planEdited = true
	}
	if msg.DecisionsAndNotes != nil {
		rec.Plan.DecisionsAndNotes = dn
		planEdited = true
	}
	if planEdited {
		rec.Plan.UpdatedAtUnixMs = s.now().UnixMilli()
	}
	if err := s.saveRecordLocked(rec); err != nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	snap := rec.clone()
	s.mu.Unlock()

	if roundID := strings.TrimSpace(msg.GetRoundId()); roundID != "" {
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
	}
	s.notifyUpdated(convID)
	return connect.NewResponse(&tmv1.SetTaskModeResponse{State: s.stateProto(snap)}), nil
}

func (s *Service) ArchiveShould(_ context.Context, req *connect.Request[tmv1.ArchiveShouldRequest]) (*connect.Response[tmv1.ArchiveShouldResponse], error) {
	msg := req.Msg
	convID := strings.TrimSpace(msg.GetConversationId())
	shouldID := strings.TrimSpace(msg.GetShouldId())
	if convID == "" || shouldID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and should_id are required"))
	}

	s.mu.Lock()
	rec := s.getRecordLocked(convID)
	if rec == nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no task-mode state for %q", convID))
	}
	idx := rec.findShouldIndex(shouldID)
	if idx < 0 {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("should %q not found", shouldID))
	}
	nowMs := s.now().UnixMilli()
	if msg.GetArchived() {
		rec.ShouldItems[idx].Archived = true
		rec.ShouldItems[idx].UpdatedAtUnixMs = nowMs
	} else {
		// L82 §7: unarchiving restores the item to active pending state so the agent sees it again!
		rec.ShouldItems[idx].Archived = false
		if rec.ShouldItems[idx].Status == ShouldFinished {
			rec.ShouldItems[idx].Status = ShouldPending
		}
		// Also ensure any archived ancestor chain is unarchived so its parent link stays intact in the UI tree.
		curParent := rec.ShouldItems[idx].ParentID
		for curParent != "" {
			pIdx := rec.findShouldIndex(curParent)
			if pIdx < 0 {
				break
			}
			if rec.ShouldItems[pIdx].Archived {
				rec.ShouldItems[pIdx].Archived = false
				if rec.ShouldItems[pIdx].Status == ShouldFinished {
					rec.ShouldItems[pIdx].Status = ShouldPending
				}
				rec.ShouldItems[pIdx].UpdatedAtUnixMs = nowMs
			}
			curParent = rec.ShouldItems[pIdx].ParentID
		}
		if rec.Status == StatusComplete {
			rec.Status = StatusActive
		}
		rec.ShouldItems[idx].UpdatedAtUnixMs = nowMs
	}
	if err := s.saveRecordLocked(rec); err != nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	snap := rec.clone()
	s.mu.Unlock()

	s.notifyUpdated(convID)
	return connect.NewResponse(&tmv1.ArchiveShouldResponse{State: s.stateProto(snap)}), nil
}
