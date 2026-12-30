package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

const (
	OutboxStreamName   = "vietsales:outbox:events"
	OutboxStreamMaxLen = 10000
	OutboxBatchSize    = 50
)

type OutboxWorker struct {
	pool   *pgxpool.Pool
	valkey *redis.Client
	logger *slog.Logger
}

type claimedOutboxEvent struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	AggregateType string
	AggregateID   uuid.UUID
	EventType     string
	Payload       []byte
	CreatedAt     time.Time
}

func NewOutboxWorker(pool *pgxpool.Pool, valkey *redis.Client, logger *slog.Logger) *OutboxWorker {
	return &OutboxWorker{
		pool:   pool,
		valkey: valkey,
		logger: logger,
	}
}

func (w *OutboxWorker) RunOnce(ctx context.Context) (int, int, error) {
	var publishedCount int
	var failedCount int

	err := db.WithTx(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, aggregate_type, aggregate_id, event_type, payload, created_at
			FROM public.outbox_claim_pending_events($1)
		`, OutboxBatchSize)
		if err != nil {
			return fmt.Errorf("claim pending outbox events: %w", err)
		}

		claimed := make([]claimedOutboxEvent, 0)
		for rows.Next() {
			var evt claimedOutboxEvent
			if err := rows.Scan(
				&evt.ID, &evt.TenantID, &evt.AggregateType,
				&evt.AggregateID, &evt.EventType, &evt.Payload, &evt.CreatedAt,
			); err != nil {
				rows.Close()
				return err
			}
			claimed = append(claimed, evt)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(claimed) == 0 {
			return nil
		}

		publishedIDs := make([]string, 0, len(claimed))
		failedIDs := make([]string, 0)

		for _, evt := range claimed {
			envelope, mErr := json.Marshal(map[string]any{
				"id":             evt.ID.String(),
				"tenant_id":      evt.TenantID.String(),
				"aggregate_type": evt.AggregateType,
				"aggregate_id":   evt.AggregateID.String(),
				"event_type":     evt.EventType,
				"payload":        json.RawMessage(evt.Payload),
				"created_at":     evt.CreatedAt.UTC().Format(time.RFC3339),
			})
			if mErr != nil || w.valkey == nil {
				failedIDs = append(failedIDs, evt.ID.String())
				continue
			}

			if err := w.valkey.XAdd(ctx, &redis.XAddArgs{
				Stream: OutboxStreamName,
				MaxLen: OutboxStreamMaxLen,
				Approx: true,
				Values: map[string]any{
					"id":             evt.ID.String(),
					"tenant_id":      evt.TenantID.String(),
					"aggregate_type": evt.AggregateType,
					"event_type":     evt.EventType,
					"payload":        string(envelope),
				},
			}).Err(); err != nil {
				failedIDs = append(failedIDs, evt.ID.String())
				continue
			}
			publishedIDs = append(publishedIDs, evt.ID.String())
		}

		if len(publishedIDs) > 0 {
			if err := tx.QueryRow(ctx, `SELECT public.outbox_mark_events_published($1::uuid[])`, publishedIDs).Scan(&publishedCount); err != nil {
				return fmt.Errorf("mark outbox published: %w", err)
			}
		}
		if len(failedIDs) > 0 {
			if err := tx.QueryRow(ctx, `SELECT public.outbox_mark_events_failed($1::uuid[])`, failedIDs).Scan(&failedCount); err != nil {
				return fmt.Errorf("mark outbox failed: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return publishedCount, failedCount, nil
}

func (w *OutboxWorker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pub, fail, err := w.RunOnce(ctx)
			if err != nil && w.logger != nil {
				w.logger.Error("outbox_worker_tick_failed", "error", err.Error())
			} else if (pub > 0 || fail > 0) && w.logger != nil {
				w.logger.Info("outbox_worker_batch", "published", pub, "failed", fail)
			}
		}
	}
}
