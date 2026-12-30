package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type HandoffTimeoutSweeper struct {
	pool   *pgxpool.Pool
	hub    *realtime.Hub
	logger *slog.Logger
}

type sweptConversation struct {
	ID      uuid.UUID
	Version int
}

func NewHandoffTimeoutSweeper(pool *pgxpool.Pool, hub *realtime.Hub, logger *slog.Logger) *HandoffTimeoutSweeper {
	return &HandoffTimeoutSweeper{
		pool:   pool,
		hub:    hub,
		logger: logger,
	}
}

func (s *HandoffTimeoutSweeper) RunOnce(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM public.tenants WHERE status = 'active'`)
	if err != nil {
		return 0, fmt.Errorf("list active tenants for handoff sweep: %w", err)
	}
	tenantIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var tid uuid.UUID
		if err := rows.Scan(&tid); err != nil {
			rows.Close()
			return 0, err
		}
		tenantIDs = append(tenantIDs, tid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	totalSwept := 0
	for _, tenantID := range tenantIDs {
		swept, err := s.sweepTenant(ctx, tenantID)
		if err != nil {
			if s.logger != nil {
				s.logger.Error("handoff_sweep_tenant_failed", "tenant_id", tenantID.String(), "error", err.Error())
			}
			continue
		}
		for _, conv := range swept {
			totalSwept++
			if s.hub != nil {
				_ = s.hub.Publish(ctx, tenantID, conv.ID, map[string]any{
					"type":            "handoff.triggered",
					"conversation_id": conv.ID,
					"from_status":     "waiting_human",
					"to_status":       "follow_up",
					"version":         conv.Version,
					"reason":          "handoff_timeout",
					"triggered_at":    time.Now().UTC().Format(time.RFC3339),
				})
			}
		}
	}
	return totalSwept, nil
}

func (s *HandoffTimeoutSweeper) sweepTenant(ctx context.Context, tenantID uuid.UUID) ([]sweptConversation, error) {
	swept := make([]sweptConversation, 0)

	err := db.WithTenantTx(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		timeoutSec := 300
		_ = tx.QueryRow(ctx, `SELECT handoff_timeout_sec FROM public.tenant_settings LIMIT 1`).Scan(&timeoutSec)
		if timeoutSec <= 0 {
			timeoutSec = 300
		}

		rows, err := tx.Query(ctx, `
			UPDATE public.conversations
			SET status = 'follow_up',
				version = version + 1
			WHERE status = 'waiting_human'
			  AND updated_at <= now() - make_interval(secs => $1)
			RETURNING id, version
		`, timeoutSec)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sc sweptConversation
			if err := rows.Scan(&sc.ID, &sc.Version); err != nil {
				rows.Close()
				return err
			}
			swept = append(swept, sc)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, sc := range swept {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by)
				VALUES ($1, $2, 'waiting_human', 'follow_up', 'handoff_timeout', 'system')
			`, tenantID, sc.ID); err != nil {
				return err
			}
			if err := repository.InsertAuditLog(ctx, tx, repository.AuditLogEntry{
				TenantID:     tenantID,
				ActorID:      nil,
				Action:       "conversation.handoff_timeout",
				ResourceType: "conversation",
				ResourceID:   &sc.ID,
				Metadata:     map[string]any{"timeout_sec": timeoutSec, "version": sc.Version},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return swept, nil
}

func (s *HandoffTimeoutSweeper) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			count, err := s.RunOnce(ctx)
			if err != nil && s.logger != nil {
				s.logger.Error("handoff_sweep_tick_failed", "error", err.Error())
			} else if count > 0 && s.logger != nil {
				s.logger.Info("handoff_sweep_completed", "transitioned", count)
			}
		}
	}
}
