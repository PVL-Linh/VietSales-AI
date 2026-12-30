package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var ErrConsentRequired = errors.New("customer has not granted PDPL personal data consent")

type Customer struct {
	ID        uuid.UUID  `json:"id"`
	Name      *string    `json:"name"`
	Phone     *string    `json:"phone"`
	Email     *string    `json:"email"`
	ConsentAt *time.Time `json:"consent_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type CreateCustomerInput struct {
	Name      *string    `json:"name"`
	Phone     *string    `json:"phone"`
	Email     *string    `json:"email"`
	ConsentAt *time.Time `json:"consent_at"`
}

type UpdateCustomerInput struct {
	Name      *string    `json:"name"`
	Phone     *string    `json:"phone"`
	Email     *string    `json:"email"`
	ConsentAt *time.Time `json:"consent_at"`
}

type Lead struct {
	ID             uuid.UUID  `json:"id"`
	CustomerID     uuid.UUID  `json:"customer_id"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	Status         string     `json:"status"`
	Interest       *string    `json:"interest"`
	Budget         *int64     `json:"budget"`
	Timeline       *string    `json:"timeline"`
	Score          int        `json:"score"`
	ScoreReason    []string   `json:"score_reason"`
	AssigneeID     *uuid.UUID `json:"assignee_id"`
	IdempotencyKey *string    `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type LeadFilter struct {
	Status     string
	AssigneeID *uuid.UUID
	MinScore   *int
	Page       int
	PageSize   int
}

type CreateLeadInput struct {
	CustomerID     uuid.UUID  `json:"customer_id"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	Status         string     `json:"status"`
	Interest       *string    `json:"interest"`
	Budget         *int64     `json:"budget"`
	Timeline       *string    `json:"timeline"`
	Score          int        `json:"score"`
	ScoreReason    []string   `json:"score_reason"`
	AssigneeID     *uuid.UUID `json:"assignee_id"`
	IdempotencyKey *string    `json:"idempotency_key"`
}

type UpdateLeadInput struct {
	Status        *string
	Interest      *string
	Budget        *int64
	Timeline      *string
	Score         *int
	ScoreReason   *[]string
	AssigneeIDSet bool
	AssigneeID    *uuid.UUID
}

type SalesActivity struct {
	ID           uuid.UUID  `json:"id"`
	LeadID       uuid.UUID  `json:"lead_id"`
	ActorID      *uuid.UUID `json:"actor_id"`
	ActivityType string     `json:"activity_type"`
	Content      string     `json:"content"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type CreateSalesActivityInput struct {
	ActivityType string `json:"activity_type"`
	Content      string `json:"content"`
}

type CRMRepository struct {
	pool *pgxpool.Pool
}

func NewCRMRepository(pool *pgxpool.Pool) *CRMRepository {
	return &CRMRepository{pool: pool}
}

func (r *CRMRepository) ListCustomers(ctx context.Context, tenantID uuid.UUID, query string, page, pageSize int) ([]Customer, PageMeta, error) {
	items := make([]Customer, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		q := strings.TrimSpace(query)
		if q != "" {
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM public.customers
				WHERE deleted_at IS NULL
				  AND (
					public.immutable_unaccent(lower(COALESCE(name, ''))) LIKE '%' || public.immutable_unaccent(lower($1)) || '%'
					OR lower(COALESCE(phone, '')) LIKE '%' || lower($1) || '%'
					OR lower(COALESCE(email, '')) LIKE '%' || lower($1) || '%'
				  )
			`, q).Scan(&total); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `
				SELECT id, name, phone, email, consent_at, created_at, updated_at
				FROM public.customers
				WHERE deleted_at IS NULL
				  AND (
					public.immutable_unaccent(lower(COALESCE(name, ''))) LIKE '%' || public.immutable_unaccent(lower($1)) || '%'
					OR lower(COALESCE(phone, '')) LIKE '%' || lower($1) || '%'
					OR lower(COALESCE(email, '')) LIKE '%' || lower($1) || '%'
				  )
				ORDER BY updated_at DESC
				LIMIT $2 OFFSET $3
			`, q, pageSize, (page-1)*pageSize)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var c Customer
				if err := rows.Scan(&c.ID, &c.Name, &c.Phone, &c.Email, &c.ConsentAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
					return err
				}
				items = append(items, c)
			}
			return rows.Err()
		}

		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.customers WHERE deleted_at IS NULL`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT id, name, phone, email, consent_at, created_at, updated_at
			FROM public.customers
			WHERE deleted_at IS NULL
			ORDER BY updated_at DESC
			LIMIT $1 OFFSET $2
		`, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Customer
			if err := rows.Scan(&c.ID, &c.Name, &c.Phone, &c.Email, &c.ConsentAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
				return err
			}
			items = append(items, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list customers: %w", err)
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *CRMRepository) GetCustomer(ctx context.Context, tenantID, id uuid.UUID) (*Customer, error) {
	var c Customer
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, name, phone, email, consent_at, created_at, updated_at
			FROM public.customers
			WHERE id = $1 AND deleted_at IS NULL
		`, id).Scan(&c.ID, &c.Name, &c.Phone, &c.Email, &c.ConsentAt, &c.CreatedAt, &c.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get customer: %w", err)
	}
	return &c, nil
}

func (r *CRMRepository) CreateCustomer(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateCustomerInput) (*Customer, error) {
	var c Customer
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.customers (tenant_id, name, phone, email, consent_at)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, name, phone, email, consent_at, created_at, updated_at
		`, tenantID, in.Name, in.Phone, in.Email, in.ConsentAt).Scan(
			&c.ID, &c.Name, &c.Phone, &c.Email, &c.ConsentAt, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return err
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "customer.create",
			ResourceType: "customer",
			ResourceID:   &c.ID,
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *CRMRepository) UpdateCustomer(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID, in UpdateCustomerInput) (*Customer, error) {
	var c Customer
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var cur Customer
		if err := tx.QueryRow(ctx, `
			SELECT id, name, phone, email, consent_at, created_at, updated_at
			FROM public.customers
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		`, id).Scan(&cur.ID, &cur.Name, &cur.Phone, &cur.Email, &cur.ConsentAt, &cur.CreatedAt, &cur.UpdatedAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if in.Name != nil {
			cur.Name = in.Name
		}
		if in.Phone != nil {
			cur.Phone = in.Phone
		}
		if in.Email != nil {
			cur.Email = in.Email
		}
		if in.ConsentAt != nil {
			cur.ConsentAt = in.ConsentAt
		}

		if err := tx.QueryRow(ctx, `
			UPDATE public.customers
			SET name = $1, phone = $2, email = $3, consent_at = $4
			WHERE id = $5 AND deleted_at IS NULL
			RETURNING id, name, phone, email, consent_at, created_at, updated_at
		`, cur.Name, cur.Phone, cur.Email, cur.ConsentAt, id).Scan(
			&c.ID, &c.Name, &c.Phone, &c.Email, &c.ConsentAt, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return err
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "customer.update",
			ResourceType: "customer",
			ResourceID:   &c.ID,
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *CRMRepository) DeleteCustomer(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE public.customers
			SET deleted_at = now()
			WHERE id = $1 AND deleted_at IS NULL
		`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "customer.delete",
			ResourceType: "customer",
			ResourceID:   &id,
			RequestID:    reqID,
		})
	})
}

func (r *CRMRepository) ListLeads(ctx context.Context, tenantID uuid.UUID, filter LeadFilter) ([]Lead, PageMeta, error) {
	items := make([]Lead, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{"deleted_at IS NULL"}
		args := make([]any, 0, 5)
		argIdx := 1

		if st := strings.TrimSpace(filter.Status); st != "" {
			conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
			args = append(args, st)
			argIdx++
		}
		if filter.AssigneeID != nil {
			conditions = append(conditions, fmt.Sprintf("assignee_id = $%d", argIdx))
			args = append(args, *filter.AssigneeID)
			argIdx++
		}
		if filter.MinScore != nil {
			conditions = append(conditions, fmt.Sprintf("score >= $%d", argIdx))
			args = append(args, *filter.MinScore)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.leads WHERE "+whereClause, args...).Scan(&total); err != nil {
			return err
		}

		limitIdx := argIdx
		offsetIdx := argIdx + 1
		queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)

		rows, err := tx.Query(ctx, fmt.Sprintf(`
			SELECT id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			FROM public.leads
			WHERE %s
			ORDER BY score DESC, updated_at DESC
			LIMIT $%d OFFSET $%d
		`, whereClause, limitIdx, offsetIdx), queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			lead, err := scanLeadRow(rows)
			if err != nil {
				return err
			}
			items = append(items, lead)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list leads: %w", err)
	}
	return items, BuildPageMeta(filter.Page, filter.PageSize, total), nil
}

func (r *CRMRepository) GetLead(ctx context.Context, tenantID, id uuid.UUID) (*Lead, error) {
	var lead Lead
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var rawReason []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			FROM public.leads
			WHERE id = $1 AND deleted_at IS NULL
		`, id).Scan(
			&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
			&lead.Budget, &lead.Timeline, &lead.Score, &rawReason, &lead.AssigneeID,
			&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		lead.ScoreReason = decodeScoreReason(rawReason)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &lead, nil
}

func (r *CRMRepository) CreateLead(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateLeadInput) (*Lead, bool, error) {
	status := in.Status
	if status == "" {
		status = "new"
	}
	reasons := in.ScoreReason
	if reasons == nil {
		reasons = []string{}
	}
	reasonsBytes, err := json.Marshal(reasons)
	if err != nil {
		return nil, false, fmt.Errorf("marshal score_reason: %w", err)
	}

	var cleanIdemKey *string
	if in.IdempotencyKey != nil && strings.TrimSpace(*in.IdempotencyKey) != "" {
		k := strings.TrimSpace(*in.IdempotencyKey)
		cleanIdemKey = &k
	}

	var lead Lead
	created := true

	err = db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var consentAt *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT consent_at FROM public.customers
			WHERE id = $1 AND deleted_at IS NULL
		`, in.CustomerID).Scan(&consentAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if consentAt == nil {
			return ErrConsentRequired
		}

		if in.ConversationID != nil {
			var convExists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.conversations WHERE id = $1)`, *in.ConversationID).Scan(&convExists); err != nil {
				return err
			}
			if !convExists {
				return ErrInvalidReference
			}
		}

		var rawReason []byte
		if cleanIdemKey != nil {
			err := tx.QueryRow(ctx, `
				INSERT INTO public.leads (
					tenant_id, customer_id, conversation_id, status, interest, budget,
					timeline, score, score_reason, assignee_id, idempotency_key
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11)
				ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
				RETURNING id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			`, tenantID, in.CustomerID, in.ConversationID, status, in.Interest, in.Budget,
				in.Timeline, in.Score, string(reasonsBytes), in.AssigneeID, cleanIdemKey).Scan(
				&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
				&lead.Budget, &lead.Timeline, &lead.Score, &rawReason, &lead.AssigneeID,
				&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
			)
			if errors.Is(err, pgx.ErrNoRows) {
				created = false
				if err := tx.QueryRow(ctx, `
					SELECT id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
					FROM public.leads
					WHERE idempotency_key = $1
				`, *cleanIdemKey).Scan(
					&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
					&lead.Budget, &lead.Timeline, &lead.Score, &rawReason, &lead.AssigneeID,
					&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
				); err != nil {
					return err
				}
				lead.ScoreReason = decodeScoreReason(rawReason)
				return nil
			}
			if err != nil {
				return err
			}
		} else {
			if err := tx.QueryRow(ctx, `
				INSERT INTO public.leads (
					tenant_id, customer_id, conversation_id, status, interest, budget,
					timeline, score, score_reason, assignee_id, idempotency_key
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, NULL)
				RETURNING id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			`, tenantID, in.CustomerID, in.ConversationID, status, in.Interest, in.Budget,
				in.Timeline, in.Score, string(reasonsBytes), in.AssigneeID).Scan(
				&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
				&lead.Budget, &lead.Timeline, &lead.Score, &rawReason, &lead.AssigneeID,
				&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
			); err != nil {
				return err
			}
		}

		lead.ScoreReason = decodeScoreReason(rawReason)
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "lead.create",
			ResourceType: "lead",
			ResourceID:   &lead.ID,
			Metadata:     map[string]any{"customer_id": lead.CustomerID.String(), "status": lead.Status, "score": lead.Score},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, false, err
	}
	return &lead, created, nil
}

func (r *CRMRepository) UpdateLead(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID, in UpdateLeadInput) (*Lead, error) {
	var lead Lead
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var cur Lead
		var curRawReason []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			FROM public.leads
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		`, id).Scan(
			&cur.ID, &cur.CustomerID, &cur.ConversationID, &cur.Status, &cur.Interest,
			&cur.Budget, &cur.Timeline, &cur.Score, &curRawReason, &cur.AssigneeID,
			&cur.IdempotencyKey, &cur.CreatedAt, &cur.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		cur.ScoreReason = decodeScoreReason(curRawReason)
		if in.Status != nil {
			cur.Status = *in.Status
		}
		if in.Interest != nil {
			cur.Interest = in.Interest
		}
		if in.Budget != nil {
			cur.Budget = in.Budget
		}
		if in.Timeline != nil {
			cur.Timeline = in.Timeline
		}
		if in.Score != nil {
			cur.Score = *in.Score
		}
		if in.ScoreReason != nil {
			cur.ScoreReason = *in.ScoreReason
		}
		if in.AssigneeIDSet {
			cur.AssigneeID = in.AssigneeID
		}

		reasonBytes, err := json.Marshal(cur.ScoreReason)
		if err != nil {
			return fmt.Errorf("marshal updated score_reason: %w", err)
		}

		var updatedRawReason []byte
		if err := tx.QueryRow(ctx, `
			UPDATE public.leads
			SET status = $1, interest = $2, budget = $3, timeline = $4, score = $5, score_reason = $6::jsonb, assignee_id = $7
			WHERE id = $8 AND deleted_at IS NULL
			RETURNING id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
		`, cur.Status, cur.Interest, cur.Budget, cur.Timeline, cur.Score, string(reasonBytes), cur.AssigneeID, id).Scan(
			&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
			&lead.Budget, &lead.Timeline, &lead.Score, &updatedRawReason, &lead.AssigneeID,
			&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
		); err != nil {
			return err
		}
		lead.ScoreReason = decodeScoreReason(updatedRawReason)

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "lead.update",
			ResourceType: "lead",
			ResourceID:   &lead.ID,
			Metadata:     map[string]any{"status": lead.Status, "score": lead.Score},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &lead, nil
}

func (r *CRMRepository) DeleteLead(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE public.leads
			SET deleted_at = now()
			WHERE id = $1 AND deleted_at IS NULL
		`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "lead.delete",
			ResourceType: "lead",
			ResourceID:   &id,
			RequestID:    reqID,
		})
	})
}

func (r *CRMRepository) ListLeadActivities(ctx context.Context, tenantID, leadID uuid.UUID, page, pageSize int) ([]SalesActivity, PageMeta, error) {
	items := make([]SalesActivity, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.leads WHERE id = $1 AND deleted_at IS NULL)`, leadID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.sales_activities WHERE lead_id = $1`, leadID).Scan(&total); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT id, lead_id, actor_id, activity_type, content, created_at, updated_at
			FROM public.sales_activities
			WHERE lead_id = $1
			ORDER BY created_at DESC, id DESC
			LIMIT $2 OFFSET $3
		`, leadID, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var a SalesActivity
			if err := rows.Scan(&a.ID, &a.LeadID, &a.ActorID, &a.ActivityType, &a.Content, &a.CreatedAt, &a.UpdatedAt); err != nil {
				return err
			}
			items = append(items, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, err
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *CRMRepository) CreateLeadActivity(ctx context.Context, tenantID, leadID, actorID uuid.UUID, reqID string, in CreateSalesActivityInput) (*SalesActivity, error) {
	var act SalesActivity
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.leads WHERE id = $1 AND deleted_at IS NULL)`, leadID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.sales_activities (tenant_id, lead_id, actor_id, activity_type, content)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, lead_id, actor_id, activity_type, content, created_at, updated_at
		`, tenantID, leadID, actorID, in.ActivityType, strings.TrimSpace(in.Content)).Scan(
			&act.ID, &act.LeadID, &act.ActorID, &act.ActivityType, &act.Content, &act.CreatedAt, &act.UpdatedAt,
		); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "lead.activity.create",
			ResourceType: "sales_activity",
			ResourceID:   &act.ID,
			Metadata:     map[string]any{"lead_id": leadID.String(), "activity_type": act.ActivityType},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &act, nil
}

func scanLeadRow(rows pgx.Rows) (Lead, error) {
	var lead Lead
	var rawReason []byte
	if err := rows.Scan(
		&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
		&lead.Budget, &lead.Timeline, &lead.Score, &rawReason, &lead.AssigneeID,
		&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
	); err != nil {
		return Lead{}, err
	}
	lead.ScoreReason = decodeScoreReason(rawReason)
	return lead, nil
}

func decodeScoreReason(raw []byte) []string {
	reasons := make([]string, 0)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &reasons)
	}
	return reasons
}
