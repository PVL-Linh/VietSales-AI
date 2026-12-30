package repository

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AuditLogEntry struct {
	TenantID     uuid.UUID
	ActorID      *uuid.UUID
	Action       string
	ResourceType string
	ResourceID   *uuid.UUID
	Metadata     map[string]any
	RequestID    string
}

func InsertAuditLog(ctx context.Context, tx pgx.Tx, entry AuditLogEntry) error {
	meta := entry.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal audit metadata: %w", err)
	}

	var reqID *string
	if entry.RequestID != "" {
		reqID = &entry.RequestID
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO public.audit_logs (tenant_id, actor_id, action, resource_type, resource_id, metadata, request_id)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
	`, entry.TenantID, entry.ActorID, entry.Action, entry.ResourceType, entry.ResourceID, string(raw), reqID)
	if err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}
