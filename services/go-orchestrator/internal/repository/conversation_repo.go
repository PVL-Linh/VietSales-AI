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

var (
	ErrVersionConflict            = errors.New("conversation version conflict or invalid state transition")
	ErrConversationNotHumanActive = errors.New("conversation is not in human_active status")
	ErrConversationNotAssigned    = errors.New("conversation is assigned to another agent")
)

type Conversation struct {
	ID              uuid.UUID  `json:"id"`
	CustomerID      *uuid.UUID `json:"customer_id"`
	WidgetSessionID string     `json:"widget_session_id"`
	Status          string     `json:"status"`
	AssigneeID      *uuid.UUID `json:"assignee_id"`
	Version         int        `json:"version"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type Message struct {
	ID             uuid.UUID      `json:"id"`
	ConversationID uuid.UUID      `json:"conversation_id"`
	SenderType     string         `json:"sender_type"`
	SenderID       *uuid.UUID     `json:"sender_id"`
	Content        string         `json:"content"`
	Metadata       map[string]any `json:"metadata"`
	ClientMsgID    *string        `json:"client_msg_id"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type ConversationFilter struct {
	Status     string
	AssigneeID *uuid.UUID
	Unassigned *bool
	Query      string
	Page       int
	PageSize   int
}

type WidgetConsentInput struct {
	Name  *string
	Phone *string
	Email *string
}

type ConversationRepository struct {
	pool *pgxpool.Pool
}

func NewConversationRepository(pool *pgxpool.Pool) *ConversationRepository {
	return &ConversationRepository{pool: pool}
}

func (r *ConversationRepository) ResolveActiveTenantBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	var tenantID uuid.UUID
	err := r.pool.QueryRow(ctx, `
		SELECT id FROM public.tenants
		WHERE slug = $1 AND status = 'active'
	`, strings.TrimSpace(slug)).Scan(&tenantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, ErrNotFound
		}
		return uuid.Nil, fmt.Errorf("resolve tenant by slug: %w", err)
	}
	return tenantID, nil
}

func (r *ConversationRepository) CreateOrResumeWidgetSession(ctx context.Context, tenantID uuid.UUID, widgetSessionID string) (*Conversation, error) {
	var conv Conversation
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			FROM public.conversations
			WHERE widget_session_id = $1 AND status <> 'closed'
			ORDER BY created_at DESC
			LIMIT 1
		`, widgetSessionID).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt,
		)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		return tx.QueryRow(ctx, `
			INSERT INTO public.conversations (tenant_id, widget_session_id, status, version)
			VALUES ($1, $2, 'ai_active', 1)
			RETURNING id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
		`, tenantID, widgetSessionID).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt,
		)
	})
	if err != nil {
		return nil, fmt.Errorf("create or resume widget session: %w", err)
	}
	return &conv, nil
}

func (r *ConversationRepository) RecordWidgetConsent(ctx context.Context, tenantID, conversationID uuid.UUID, reqID string, in WidgetConsentInput) (uuid.UUID, time.Time, error) {
	var customerID uuid.UUID
	var consentAt time.Time

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var existingCustomerID *uuid.UUID
		if err := tx.QueryRow(ctx, `
			SELECT customer_id FROM public.conversations
			WHERE id = $1
			FOR UPDATE
		`, conversationID).Scan(&existingCustomerID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if existingCustomerID != nil {
			if err := tx.QueryRow(ctx, `
				UPDATE public.customers
				SET name = COALESCE($1, name),
					phone = COALESCE($2, phone),
					email = COALESCE($3, email),
					consent_at = now()
				WHERE id = $4 AND deleted_at IS NULL
				RETURNING id, consent_at
			`, in.Name, in.Phone, in.Email, *existingCustomerID).Scan(&customerID, &consentAt); err != nil {
				return err
			}
		} else {
			if err := tx.QueryRow(ctx, `
				INSERT INTO public.customers (tenant_id, name, phone, email, consent_at)
				VALUES ($1, $2, $3, $4, now())
				RETURNING id, consent_at
			`, tenantID, in.Name, in.Phone, in.Email).Scan(&customerID, &consentAt); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE public.conversations
				SET customer_id = $1
				WHERE id = $2
			`, customerID, conversationID); err != nil {
				return err
			}
		}

		var leadID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id FROM public.leads
			WHERE deleted_at IS NULL AND (conversation_id = $1 OR customer_id = $2)
			ORDER BY created_at DESC
			LIMIT 1
		`, conversationID, customerID).Scan(&leadID)
		if err == nil {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.sales_activities (tenant_id, lead_id, actor_id, activity_type, content)
				VALUES ($1, $2, NULL, 'consent', 'Customer granted PDPL 91/2025/QH15 personal data consent via widget')
			`, tenantID, leadID); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      nil,
			Action:       "widget.consent.accepted",
			ResourceType: "customer",
			ResourceID:   &customerID,
			Metadata:     map[string]any{"conversation_id": conversationID.String()},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	return customerID, consentAt, nil
}

func (r *ConversationRepository) ListConversations(ctx context.Context, tenantID uuid.UUID, filter ConversationFilter) ([]Conversation, PageMeta, error) {
	items := make([]Conversation, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{"1=1"}
		args := make([]any, 0, 6)
		argIdx := 1

		if st := strings.TrimSpace(filter.Status); st != "" {
			conditions = append(conditions, fmt.Sprintf("c.status = $%d", argIdx))
			args = append(args, st)
			argIdx++
		}
		if filter.AssigneeID != nil {
			conditions = append(conditions, fmt.Sprintf("c.assignee_id = $%d", argIdx))
			args = append(args, *filter.AssigneeID)
			argIdx++
		}
		if filter.Unassigned != nil && *filter.Unassigned {
			conditions = append(conditions, "c.assignee_id IS NULL")
		}
		if q := strings.TrimSpace(filter.Query); q != "" {
			conditions = append(conditions, fmt.Sprintf(`(
				public.immutable_unaccent(lower(COALESCE(cust.name, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'
				OR lower(COALESCE(cust.phone, '')) LIKE '%%' || lower($%d) || '%%'
				OR lower(COALESCE(cust.email, '')) LIKE '%%' || lower($%d) || '%%'
				OR lower(c.widget_session_id) LIKE '%%' || lower($%d) || '%%'
			)`, argIdx, argIdx, argIdx, argIdx))
			args = append(args, q)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		countSQL := `
			SELECT count(*)
			FROM public.conversations c
			LEFT JOIN public.customers cust ON cust.id = c.customer_id AND cust.deleted_at IS NULL
			WHERE ` + whereClause
		if err := tx.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
			return err
		}

		limitIdx := argIdx
		offsetIdx := argIdx + 1
		queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)

		listSQL := fmt.Sprintf(`
			SELECT c.id, c.customer_id, c.widget_session_id, c.status, c.assignee_id, c.version, c.created_at, c.updated_at
			FROM public.conversations c
			LEFT JOIN public.customers cust ON cust.id = c.customer_id AND cust.deleted_at IS NULL
			WHERE %s
			ORDER BY
				CASE c.status
					WHEN 'waiting_human' THEN 0
					WHEN 'human_active' THEN 1
					WHEN 'ai_active' THEN 2
					WHEN 'follow_up' THEN 3
					ELSE 4
				END ASC,
				c.updated_at DESC
			LIMIT $%d OFFSET $%d
		`, whereClause, limitIdx, offsetIdx)

		rows, err := tx.Query(ctx, listSQL, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var c Conversation
			if err := rows.Scan(
				&c.ID, &c.CustomerID, &c.WidgetSessionID, &c.Status,
				&c.AssigneeID, &c.Version, &c.CreatedAt, &c.UpdatedAt,
			); err != nil {
				return err
			}
			items = append(items, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list conversations: %w", err)
	}
	return items, BuildPageMeta(filter.Page, filter.PageSize, total), nil
}

func (r *ConversationRepository) GetConversation(ctx context.Context, tenantID, conversationID uuid.UUID) (*Conversation, error) {
	var c Conversation
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			FROM public.conversations
			WHERE id = $1
		`, conversationID).Scan(
			&c.ID, &c.CustomerID, &c.WidgetSessionID, &c.Status,
			&c.AssigneeID, &c.Version, &c.CreatedAt, &c.UpdatedAt,
		)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	return &c, nil
}

func (r *ConversationRepository) ListMessages(ctx context.Context, tenantID, conversationID uuid.UUID, page, pageSize int) ([]Message, PageMeta, error) {
	items := make([]Message, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.conversations WHERE id = $1)`, conversationID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.messages WHERE conversation_id = $1`, conversationID).Scan(&total); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
			FROM public.messages
			WHERE conversation_id = $1
			ORDER BY created_at ASC, id ASC
			LIMIT $2 OFFSET $3
		`, conversationID, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			msg, err := scanMessageRow(rows)
			if err != nil {
				return err
			}
			items = append(items, msg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, err
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *ConversationRepository) CreateCustomerMessageIdempotent(
	ctx context.Context,
	tenantID, conversationID uuid.UUID,
	content string,
	metadata map[string]any,
	clientMsgID string,
) (*Message, bool, string, error) {
	var msg Message
	var deduplicated bool
	var convStatus string

	if metadata == nil {
		metadata = map[string]any{}
	}
	metaBytes, err := json.Marshal(metadata)
	if err != nil {
		return nil, false, "", fmt.Errorf("marshal message metadata: %w", err)
	}

	err = db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var customerID *uuid.UUID
		if err := tx.QueryRow(ctx, `
			SELECT status, customer_id FROM public.conversations WHERE id = $1
		`, conversationID).Scan(&convStatus, &customerID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		var rawMeta []byte
		err := tx.QueryRow(ctx, `
			INSERT INTO public.messages (tenant_id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id)
			VALUES ($1, $2, 'customer', $3, $4, $5::jsonb, $6)
			ON CONFLICT (conversation_id, client_msg_id) DO NOTHING
			RETURNING id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
		`, tenantID, conversationID, customerID, content, string(metaBytes), clientMsgID).Scan(
			&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
			&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			deduplicated = true
			if err := tx.QueryRow(ctx, `
				SELECT id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
				FROM public.messages
				WHERE conversation_id = $1 AND client_msg_id = $2
			`, conversationID, clientMsgID).Scan(
				&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
				&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
			); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if _, err := tx.Exec(ctx, `UPDATE public.conversations SET updated_at = now() WHERE id = $1`, conversationID); err != nil {
				return err
			}
		}

		msg.Metadata = map[string]any{}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &msg.Metadata)
		}
		return nil
	})
	if err != nil {
		return nil, false, "", err
	}
	return &msg, deduplicated, convStatus, nil
}

func (r *ConversationRepository) SendAgentMessage(
	ctx context.Context,
	tenantID, conversationID, actorID uuid.UUID,
	actorRole, content string,
	clientMsgID *string,
) (*Message, bool, error) {
	var msg Message
	var deduplicated bool

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var status string
		var assigneeID *uuid.UUID
		if err := tx.QueryRow(ctx, `
			SELECT status, assignee_id FROM public.conversations WHERE id = $1
		`, conversationID).Scan(&status, &assigneeID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if status != "human_active" {
			return ErrConversationNotHumanActive
		}
		if assigneeID == nil || (*assigneeID != actorID && actorRole == "sales") {
			return ErrConversationNotAssigned
		}

		var rawMeta []byte
		if clientMsgID != nil && strings.TrimSpace(*clientMsgID) != "" {
			cleanID := strings.TrimSpace(*clientMsgID)
			err := tx.QueryRow(ctx, `
				INSERT INTO public.messages (tenant_id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id)
				VALUES ($1, $2, 'agent', $3, $4, '{}'::jsonb, $5)
				ON CONFLICT (conversation_id, client_msg_id) DO NOTHING
				RETURNING id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
			`, tenantID, conversationID, actorID, content, cleanID).Scan(
				&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
				&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
			)
			if errors.Is(err, pgx.ErrNoRows) {
				deduplicated = true
				if err := tx.QueryRow(ctx, `
					SELECT id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
					FROM public.messages
					WHERE conversation_id = $1 AND client_msg_id = $2
				`, conversationID, cleanID).Scan(
					&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
					&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
				); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		} else {
			if err := tx.QueryRow(ctx, `
				INSERT INTO public.messages (tenant_id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id)
				VALUES ($1, $2, 'agent', $3, $4, '{}'::jsonb, NULL)
				RETURNING id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
			`, tenantID, conversationID, actorID, content).Scan(
				&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
				&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
			); err != nil {
				return err
			}
		}

		if !deduplicated {
			if _, err := tx.Exec(ctx, `UPDATE public.conversations SET updated_at = now() WHERE id = $1`, conversationID); err != nil {
				return err
			}
		}
		msg.Metadata = map[string]any{}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &msg.Metadata)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &msg, deduplicated, nil
}

func (r *ConversationRepository) AssignConversation(
	ctx context.Context,
	tenantID, conversationID, assigneeID, actorID uuid.UUID,
	version int,
	reqID string,
) (*Conversation, string, error) {
	var conv Conversation
	var fromStatus string

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var memberExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.tenant_members WHERE user_id = $1)`, assigneeID).Scan(&memberExists); err != nil {
			return err
		}
		if !memberExists {
			return ErrInvalidReference
		}

		err := tx.QueryRow(ctx, `
			WITH prev AS (
				SELECT status FROM public.conversations WHERE id = $1
			),
			updated AS (
				UPDATE public.conversations
				SET assignee_id = $2,
					version = version + 1
				WHERE id = $1 AND version = $3 AND status <> 'closed'
				RETURNING id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			)
			SELECT u.id, u.customer_id, u.widget_session_id, u.status, u.assignee_id, u.version, u.created_at, u.updated_at, prev.status
			FROM updated u
			CROSS JOIN prev
		`, conversationID, assigneeID, version).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt, &fromStatus,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return classifyConflictOrNotFound(ctx, tx, conversationID)
		}
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by, assignee_id)
			VALUES ($1, $2, $3, $4, 'Conversation assigned by manager', 'agent', $5)
		`, tenantID, conversationID, fromStatus, conv.Status, assigneeID); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "conversation.assign",
			ResourceType: "conversation",
			ResourceID:   &conversationID,
			Metadata:     map[string]any{"assignee_id": assigneeID.String(), "version": conv.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, "", err
	}
	return &conv, fromStatus, nil
}

func (r *ConversationRepository) TakeoverConversation(
	ctx context.Context,
	tenantID, conversationID, actorID uuid.UUID,
	version int,
	reason *string,
	reqID string,
) (*Conversation, string, error) {
	var conv Conversation
	var fromStatus string

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			WITH prev AS (
				SELECT status FROM public.conversations WHERE id = $1
			),
			updated AS (
				UPDATE public.conversations
				SET status = 'human_active',
					assignee_id = $2,
					version = version + 1
				WHERE id = $1
				  AND version = $3
				  AND status IN ('ai_active', 'waiting_human', 'follow_up')
				RETURNING id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			)
			SELECT u.id, u.customer_id, u.widget_session_id, u.status, u.assignee_id, u.version, u.created_at, u.updated_at, prev.status
			FROM updated u
			CROSS JOIN prev
		`, conversationID, actorID, version).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt, &fromStatus,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return classifyConflictOrNotFound(ctx, tx, conversationID)
		}
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by, assignee_id)
			VALUES ($1, $2, $3, 'human_active', $4, 'agent', $5)
		`, tenantID, conversationID, fromStatus, reason, actorID); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "conversation.takeover",
			ResourceType: "conversation",
			ResourceID:   &conversationID,
			Metadata:     map[string]any{"from_status": fromStatus, "version": conv.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, "", err
	}
	return &conv, fromStatus, nil
}

func (r *ConversationRepository) ReleaseConversation(
	ctx context.Context,
	tenantID, conversationID, actorID uuid.UUID,
	version int,
	reason *string,
	reqID string,
) (*Conversation, string, error) {
	var conv Conversation
	var fromStatus string

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			WITH prev AS (
				SELECT status FROM public.conversations WHERE id = $1
			),
			updated AS (
				UPDATE public.conversations
				SET status = 'ai_active',
					assignee_id = NULL,
					version = version + 1
				WHERE id = $1
				  AND version = $2
				  AND status IN ('human_active', 'waiting_human', 'follow_up')
				RETURNING id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			)
			SELECT u.id, u.customer_id, u.widget_session_id, u.status, u.assignee_id, u.version, u.created_at, u.updated_at, prev.status
			FROM updated u
			CROSS JOIN prev
		`, conversationID, version).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt, &fromStatus,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return classifyConflictOrNotFound(ctx, tx, conversationID)
		}
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by, assignee_id)
			VALUES ($1, $2, $3, 'ai_active', $4, 'agent', NULL)
		`, tenantID, conversationID, fromStatus, reason); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "conversation.release",
			ResourceType: "conversation",
			ResourceID:   &conversationID,
			Metadata:     map[string]any{"from_status": fromStatus, "version": conv.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, "", err
	}
	return &conv, fromStatus, nil
}

func (r *ConversationRepository) CloseConversation(
	ctx context.Context,
	tenantID, conversationID, actorID uuid.UUID,
	version int,
	reason *string,
	reqID string,
) (*Conversation, string, error) {
	var conv Conversation
	var fromStatus string

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			WITH prev AS (
				SELECT status FROM public.conversations WHERE id = $1
			),
			updated AS (
				UPDATE public.conversations
				SET status = 'closed',
					version = version + 1
				WHERE id = $1
				  AND version = $2
				  AND status <> 'closed'
				RETURNING id, customer_id, widget_session_id, status, assignee_id, version, created_at, updated_at
			)
			SELECT u.id, u.customer_id, u.widget_session_id, u.status, u.assignee_id, u.version, u.created_at, u.updated_at, prev.status
			FROM updated u
			CROSS JOIN prev
		`, conversationID, version).Scan(
			&conv.ID, &conv.CustomerID, &conv.WidgetSessionID, &conv.Status,
			&conv.AssigneeID, &conv.Version, &conv.CreatedAt, &conv.UpdatedAt, &fromStatus,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return classifyConflictOrNotFound(ctx, tx, conversationID)
		}
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by, assignee_id)
			VALUES ($1, $2, $3, 'closed', $4, 'agent', $5)
		`, tenantID, conversationID, fromStatus, reason, conv.AssigneeID); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "conversation.close",
			ResourceType: "conversation",
			ResourceID:   &conversationID,
			Metadata:     map[string]any{"from_status": fromStatus, "version": conv.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, "", err
	}
	return &conv, fromStatus, nil
}

func classifyConflictOrNotFound(ctx context.Context, tx pgx.Tx, conversationID uuid.UUID) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.conversations WHERE id = $1)`, conversationID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrVersionConflict
}

func scanMessageRow(rows pgx.Rows) (Message, error) {
	var msg Message
	var rawMeta []byte
	if err := rows.Scan(
		&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
		&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
	); err != nil {
		return Message{}, err
	}
	msg.Metadata = map[string]any{}
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &msg.Metadata)
	}
	return msg, nil
}
