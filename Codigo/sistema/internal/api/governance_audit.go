package api

import (
	"context"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) bumpStateVersion(ctx context.Context, projectID string) error {
	if s.pg != nil {
		gp, ok := s.govStore()
		if !ok {
			return errors.New("governance persistence unavailable")
		}
		return gp.BumpProjectStateVersion(ctx, projectID)
	}
	s.store.mu.Lock()
	if p, ok := s.store.projects[projectID]; ok {
		p.StateVersion++
		s.store.projects[projectID] = p
	}
	s.store.mu.Unlock()
	return nil
}

func (s *Server) appendAuditEvent(ctx context.Context, in auditEventInput) (audit.LogEntry, error) {
	if s.pg != nil {
		return s.appendAuditEventPG(ctx, in)
	}
	return s.appendAuditEventMemory(in), nil
}

func (s *Server) appendAuditEventPG(ctx context.Context, in auditEventInput) (audit.LogEntry, error) {
	entry := audit.LogEntry{
		ProjectID: in.projectID, Timestamp: time.Now().UTC(),
		ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical,
	}
	if app, ok := s.pg.(auditAppender); ok {
		seq, hash, err := app.AppendAuditLog(ctx, entry)
		if err != nil {
			return audit.LogEntry{}, err
		}
		entry.Seq, entry.Hash = seq, hash
		return entry, nil
	}
	err := s.pg.InsertAuditLog(ctx, storage.AuditLogInput{
		ProjectID: in.projectID, ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical,
	})
	return entry, err
}

func (s *Server) appendAuditEventMemory(in auditEventInput) audit.LogEntry {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	logs := s.store.auditLogs[in.projectID]
	prevHash, seq := audit.GenesisHash, int64(1)
	if len(logs) > 0 {
		prevHash, seq = logs[len(logs)-1].Hash, logs[len(logs)-1].Seq+1
	}
	entry := audit.LogEntry{
		ProjectID: in.projectID, Seq: seq, Timestamp: time.Now().UTC(),
		ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical, PrevHash: prevHash,
	}
	entry.Hash = audit.ComputeEntryHash(entry)
	s.store.auditLogs[in.projectID] = append(logs, entry)
	return entry
}
