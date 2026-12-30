package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var (
	ErrUserAlreadyMember = errors.New("user is already a member of this tenant")
	ErrLastAdminProtected = errors.New("cannot disable, demote, or remove the last active admin")
	ErrCannotDeleteSelf  = errors.New("cannot remove your own membership")
)

type TenantUser struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	FullName  string    `json:"full_name"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateUserInput struct {
	Email        string
	PasswordHash string
	FullName     string
	Role         string
}

type UpdateUserInput struct {
	FullName *string
	Role     *string
	Status   *string
}

type DailySeriesPoint struct {
	Date         string `json:"date"`
	AIResolved   int    `json:"ai_resolved"`
	HumanHandoff int    `json:"human_handoff"`
}

type IntentCount struct {
	Intent string `json:"intent"`
	Count  int    `json:"count"`
}

type WaitingConversationItem struct {
	ConversationID  uuid.UUID  `json:"conversation_id"`
	CustomerID      *uuid.UUID `json:"customer_id"`
	CustomerName    *string    `json:"customer_name"`
	WidgetSessionID string     `json:"widget_session_id"`
	WaitingSince    time.Time  `json:"waiting_since"`
	WaitSeconds     int        `json:"wait_seconds"`
}

type AnalyticsSummary struct {
	Range                    string                    `json:"range"`
	TotalConversations       int                       `json:"total_conversations"`
	TotalConversationsDelta  int                       `json:"total_conversations_delta"`
	AIResolvedConversations  int                       `json:"ai_resolved_conversations"`
	HandoffConversations     int                       `json:"handoff_conversations"`
	AIResolutionRate         float64                   `json:"ai_resolution_rate"`
	AIResolutionRateDelta    float64                   `json:"ai_resolution_rate_delta"`
	TotalLeads               int                       `json:"total_leads"`
	QualifiedLeads           int                       `json:"qualified_leads"`
	QualifiedLeadsDelta      int                       `json:"qualified_leads_delta"`
	VerifiedConsentRate      float64                   `json:"verified_consent_rate"`
	AvgLeadScore             int                       `json:"avg_lead_score"`
	AvgAILatencyMS           int                       `json:"avg_ai_latency_ms"`
	P95ResponseTimeMS        int                       `json:"p95_response_time_ms"`
	P95ResponseTimeMSDelta   int                       `json:"p95_response_time_ms_delta"`
	LeadsByStatus            map[string]int            `json:"leads_by_status"`
	DailySeries              []DailySeriesPoint        `json:"daily_series"`
	TopIntents               []IntentCount             `json:"top_intents"`
	LongestWaiting           []WaitingConversationItem `json:"longest_waiting"`
}

type AuditLogItem struct {
	ID           uuid.UUID      `json:"id"`
	ActorID      *uuid.UUID     `json:"actor_id"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   *uuid.UUID     `json:"resource_id"`
	Metadata     map[string]any `json:"metadata"`
	RequestID    *string        `json:"request_id"`
	CreatedAt    time.Time      `json:"created_at"`
}

type AuditLogFilter struct {
	Action       string
	ResourceType string
	ActorID      *uuid.UUID
	RequestID    string
	From         *time.Time
	To           *time.Time
	Page         int
	PageSize     int
}

type AdminRepository struct {
	pool *pgxpool.Pool
}

func NewAdminRepository(pool *pgxpool.Pool) *AdminRepository {
	return &AdminRepository{pool: pool}
}

func (r *AdminRepository) ListUsers(ctx context.Context, tenantID uuid.UUID, role string, page, pageSize int) ([]TenantUser, PageMeta, error) {
	items := make([]TenantUser, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		cleanRole := strings.TrimSpace(role)
		if cleanRole != "" {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.tenant_members WHERE role = $1`, cleanRole).Scan(&total); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `
				SELECT u.id, u.email, u.full_name, tm.role, u.status, tm.created_at, tm.updated_at
				FROM public.tenant_members tm
				INNER JOIN public.users u ON u.id = tm.user_id
				WHERE tm.role = $1
				ORDER BY tm.created_at ASC
				LIMIT $2 OFFSET $3
			`, cleanRole, pageSize, (page-1)*pageSize)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var u TenantUser
				if err := rows.Scan(&u.ID, &u.Email, &u.FullName, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt); err != nil {
					return err
				}
				items = append(items, u)
			}
			return rows.Err()
		}

		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.tenant_members`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT u.id, u.email, u.full_name, tm.role, u.status, tm.created_at, tm.updated_at
			FROM public.tenant_members tm
			INNER JOIN public.users u ON u.id = tm.user_id
			ORDER BY tm.created_at ASC
			LIMIT $1 OFFSET $2
		`, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u TenantUser
			if err := rows.Scan(&u.ID, &u.Email, &u.FullName, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt); err != nil {
				return err
			}
			items = append(items, u)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list users: %w", err)
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *AdminRepository) GetUser(ctx context.Context, tenantID, userID uuid.UUID) (*TenantUser, error) {
	var u TenantUser
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT u.id, u.email, u.full_name, tm.role, u.status, tm.created_at, tm.updated_at
			FROM public.tenant_members tm
			INNER JOIN public.users u ON u.id = tm.user_id
			WHERE tm.user_id = $1
		`, userID).Scan(&u.ID, &u.Email, &u.FullName, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user: %w", err)
	}
	return &u, nil
}

func (r *AdminRepository) CreateUser(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateUserInput) (*TenantUser, error) {
	cleanEmail := strings.ToLower(strings.TrimSpace(in.Email))
	cleanName := strings.TrimSpace(in.FullName)
	var u TenantUser

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id, email, full_name, status
			FROM public.users
			WHERE lower(email) = $1
		`, cleanEmail).Scan(&userID, &u.Email, &u.FullName, &u.Status)

		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `
				INSERT INTO public.users (email, password_hash, full_name, status)
				VALUES ($1, $2, $3, 'active')
				RETURNING id, email, full_name, status
			`, cleanEmail, in.PasswordHash, cleanName).Scan(&userID, &u.Email, &u.FullName, &u.Status); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}

		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.tenant_members WHERE user_id = $1)`, userID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrUserAlreadyMember
		}

		u.ID = userID
		u.Role = in.Role
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.tenant_members (tenant_id, user_id, role)
			VALUES ($1, $2, $3)
			RETURNING created_at, updated_at
		`, tenantID, userID, in.Role).Scan(&u.CreatedAt, &u.UpdatedAt); err != nil {
			if isUniqueViolation(err) {
				return ErrUserAlreadyMember
			}
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "user.create",
			ResourceType: "user",
			ResourceID:   &userID,
			Metadata:     map[string]any{"email": u.Email, "role": u.Role},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *AdminRepository) UpdateUser(ctx context.Context, tenantID, targetUserID, actorID uuid.UUID, reqID string, in UpdateUserInput) (*TenantUser, error) {
	var u TenantUser
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var curRole, curName, curEmail, curStatus string
		if err := tx.QueryRow(ctx, `
			SELECT tm.role, u.full_name, u.email, u.status
			FROM public.tenant_members tm
			INNER JOIN public.users u ON u.id = tm.user_id
			WHERE tm.user_id = $1
			FOR UPDATE OF tm, u
		`, targetUserID).Scan(&curRole, &curName, &curEmail, &curStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		nextRole := curRole
		if in.Role != nil {
			nextRole = *in.Role
		}
		nextName := curName
		if in.FullName != nil {
			nextName = strings.TrimSpace(*in.FullName)
		}
		nextStatus := curStatus
		if in.Status != nil {
			nextStatus = *in.Status
		}

		if curRole == "admin" && curStatus == "active" && (nextRole != "admin" || nextStatus != "active") {
			var otherAdmins int
			if err := tx.QueryRow(ctx, `
				SELECT count(*)
				FROM public.tenant_members tm
				INNER JOIN public.users u ON u.id = tm.user_id
				WHERE tm.role = 'admin' AND u.status = 'active' AND tm.user_id <> $1
			`, targetUserID).Scan(&otherAdmins); err != nil {
				return err
			}
			if otherAdmins == 0 {
				return ErrLastAdminProtected
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE public.users SET full_name = $1, status = $2 WHERE id = $3
		`, nextName, nextStatus, targetUserID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			UPDATE public.tenant_members
			SET role = $1
			WHERE user_id = $2
			RETURNING created_at, updated_at
		`, nextRole, targetUserID).Scan(&u.CreatedAt, &u.UpdatedAt); err != nil {
			return err
		}

		u.ID = targetUserID
		u.Email = curEmail
		u.FullName = nextName
		u.Role = nextRole
		u.Status = nextStatus

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "user.update",
			ResourceType: "user",
			ResourceID:   &targetUserID,
			Metadata:     map[string]any{"role": nextRole, "status": nextStatus},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *AdminRepository) DeleteUser(ctx context.Context, tenantID, targetUserID, actorID uuid.UUID, reqID string) error {
	if targetUserID == actorID {
		return ErrCannotDeleteSelf
	}

	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var curRole, curStatus string
		if err := tx.QueryRow(ctx, `
			SELECT tm.role, u.status
			FROM public.tenant_members tm
			INNER JOIN public.users u ON u.id = tm.user_id
			WHERE tm.user_id = $1
			FOR UPDATE OF tm
		`, targetUserID).Scan(&curRole, &curStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if curRole == "admin" && curStatus == "active" {
			var otherAdmins int
			if err := tx.QueryRow(ctx, `
				SELECT count(*)
				FROM public.tenant_members tm
				INNER JOIN public.users u ON u.id = tm.user_id
				WHERE tm.role = 'admin' AND u.status = 'active' AND tm.user_id <> $1
			`, targetUserID).Scan(&otherAdmins); err != nil {
				return err
			}
			if otherAdmins == 0 {
				return ErrLastAdminProtected
			}
		}

		tag, err := tx.Exec(ctx, `DELETE FROM public.tenant_members WHERE user_id = $1`, targetUserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "user.delete",
			ResourceType: "user",
			ResourceID:   &targetUserID,
			Metadata:     map[string]any{"removed_role": curRole},
			RequestID:    reqID,
		})
	})
}

func (r *AdminRepository) GetAnalyticsSummary(ctx context.Context, tenantID uuid.UUID, rangeKey string) (*AnalyticsSummary, error) {
	days := 7
	if rangeKey == "30d" {
		days = 30
	} else {
		rangeKey = "7d"
	}

	now := time.Now().UTC()
	curStart := now.AddDate(0, 0, -days)
	prevStart := curStart.AddDate(0, 0, -days)

	summary := &AnalyticsSummary{
		Range:          rangeKey,
		LeadsByStatus:  map[string]int{},
		DailySeries:    make([]DailySeriesPoint, 0, days),
		TopIntents:     make([]IntentCount, 0),
		LongestWaiting: make([]WaitingConversationItem, 0),
	}

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var prevTotalConvs, prevAIResolved int
		if err := tx.QueryRow(ctx, `
			SELECT
				count(*) FILTER (WHERE c.created_at >= $1)::INT,
				count(*) FILTER (WHERE c.created_at >= $1 AND NOT EXISTS (
					SELECT 1 FROM public.handoff_events he
					WHERE he.conversation_id = c.id AND he.to_status IN ('waiting_human', 'human_active')
				))::INT,
				count(*) FILTER (WHERE c.created_at >= $1 AND EXISTS (
					SELECT 1 FROM public.handoff_events he
					WHERE he.conversation_id = c.id AND he.to_status IN ('waiting_human', 'human_active')
				))::INT,
				count(*) FILTER (WHERE c.created_at >= $2 AND c.created_at < $1)::INT,
				count(*) FILTER (WHERE c.created_at >= $2 AND c.created_at < $1 AND NOT EXISTS (
					SELECT 1 FROM public.handoff_events he
					WHERE he.conversation_id = c.id AND he.to_status IN ('waiting_human', 'human_active')
				))::INT
			FROM public.conversations c
			WHERE c.created_at >= $2
		`, curStart, prevStart).Scan(
			&summary.TotalConversations,
			&summary.AIResolvedConversations,
			&summary.HandoffConversations,
			&prevTotalConvs,
			&prevAIResolved,
		); err != nil {
			return err
		}

		summary.TotalConversationsDelta = summary.TotalConversations - prevTotalConvs
		if summary.TotalConversations > 0 {
			summary.AIResolutionRate = round2(float64(summary.AIResolvedConversations) * 100.0 / float64(summary.TotalConversations))
		}
		prevRate := 0.0
		if prevTotalConvs > 0 {
			prevRate = round2(float64(prevAIResolved) * 100.0 / float64(prevTotalConvs))
		}
		summary.AIResolutionRateDelta = round2(summary.AIResolutionRate - prevRate)

		var prevQualifiedLeads int
		var totalCustomersInPeriod, consentedCustomersInPeriod int
		if err := tx.QueryRow(ctx, `
			SELECT
				count(*) FILTER (WHERE created_at >= $1)::INT,
				count(*) FILTER (WHERE created_at >= $1 AND score >= 60)::INT,
				count(*) FILTER (WHERE created_at >= $2 AND created_at < $1 AND score >= 60)::INT,
				COALESCE(round(avg(score) FILTER (WHERE created_at >= $1))::INT, 0)
			FROM public.leads
			WHERE deleted_at IS NULL AND created_at >= $2
		`, curStart, prevStart).Scan(
			&summary.TotalLeads,
			&summary.QualifiedLeads,
			&prevQualifiedLeads,
			&summary.AvgLeadScore,
		); err != nil {
			return err
		}
		summary.QualifiedLeadsDelta = summary.QualifiedLeads - prevQualifiedLeads

		if err := tx.QueryRow(ctx, `
			SELECT
				count(*)::INT,
				count(*) FILTER (WHERE consent_at IS NOT NULL)::INT
			FROM public.customers
			WHERE deleted_at IS NULL AND created_at >= $1
		`, curStart).Scan(&totalCustomersInPeriod, &consentedCustomersInPeriod); err != nil {
			return err
		}
		if totalCustomersInPeriod > 0 {
			summary.VerifiedConsentRate = round2(float64(consentedCustomersInPeriod) * 100.0 / float64(totalCustomersInPeriod))
		}

		statusRows, err := tx.Query(ctx, `
			SELECT status, count(*)::INT
			FROM public.leads
			WHERE deleted_at IS NULL AND created_at >= $1
			GROUP BY status
		`, curStart)
		if err != nil {
			return err
		}
		for statusRows.Next() {
			var st string
			var cnt int
			if err := statusRows.Scan(&st, &cnt); err != nil {
				statusRows.Close()
				return err
			}
			summary.LeadsByStatus[st] = cnt
		}
		statusRows.Close()
		if err := statusRows.Err(); err != nil {
			return err
		}

		var prevP95 int
		if err := tx.QueryRow(ctx, `
			SELECT
				COALESCE(round(avg(latency_ms) FILTER (WHERE created_at >= $1))::INT, 0),
				COALESCE(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE created_at >= $1))::INT, 0),
				COALESCE(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE created_at >= $2 AND created_at < $1))::INT, 0)
			FROM public.agent_runs
			WHERE created_at >= $2 AND latency_ms > 0
		`, curStart, prevStart).Scan(&summary.AvgAILatencyMS, &summary.P95ResponseTimeMS, &prevP95); err != nil {
			return err
		}
		summary.P95ResponseTimeMSDelta = summary.P95ResponseTimeMS - prevP95

		dailyRows, err := tx.Query(ctx, `
			WITH days AS (
				SELECT generate_series(date_trunc('day', $1::timestamptz), date_trunc('day', now()), interval '1 day') AS day_bucket
			),
			conv_flags AS (
				SELECT
					date_trunc('day', c.created_at) AS day_bucket,
					EXISTS (
						SELECT 1 FROM public.handoff_events he
						WHERE he.conversation_id = c.id AND he.to_status IN ('waiting_human', 'human_active')
					) AS had_handoff
				FROM public.conversations c
				WHERE c.created_at >= date_trunc('day', $1::timestamptz)
			)
			SELECT
				to_char(d.day_bucket AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day_label,
				count(cf.day_bucket) FILTER (WHERE cf.had_handoff = false)::INT,
				count(cf.day_bucket) FILTER (WHERE cf.had_handoff = true)::INT
			FROM days d
			LEFT JOIN conv_flags cf ON cf.day_bucket = d.day_bucket
			GROUP BY d.day_bucket
			ORDER BY d.day_bucket ASC
		`, curStart)
		if err != nil {
			return err
		}
		for dailyRows.Next() {
			var pt DailySeriesPoint
			if err := dailyRows.Scan(&pt.Date, &pt.AIResolved, &pt.HumanHandoff); err != nil {
				dailyRows.Close()
				return err
			}
			summary.DailySeries = append(summary.DailySeries, pt)
		}
		dailyRows.Close()
		if err := dailyRows.Err(); err != nil {
			return err
		}

		intentRows, err := tx.Query(ctx, `
			SELECT metadata->>'intent' AS intent_name, count(*)::INT AS cnt
			FROM public.messages
			WHERE sender_type = 'ai'
			  AND created_at >= $1
			  AND metadata ? 'intent'
			  AND COALESCE(metadata->>'intent', '') <> ''
			GROUP BY intent_name
			ORDER BY cnt DESC, intent_name ASC
			LIMIT 10
		`, curStart)
		if err != nil {
			return err
		}
		for intentRows.Next() {
			var ic IntentCount
			if err := intentRows.Scan(&ic.Intent, &ic.Count); err != nil {
				intentRows.Close()
				return err
			}
			summary.TopIntents = append(summary.TopIntents, ic)
		}
		intentRows.Close()
		if err := intentRows.Err(); err != nil {
			return err
		}

		waitRows, err := tx.Query(ctx, `
			SELECT
				c.id, c.customer_id, cust.name, c.widget_session_id,
				c.updated_at, GREATEST(0, floor(extract(epoch FROM (now() - c.updated_at)))::INT)
			FROM public.conversations c
			LEFT JOIN public.customers cust ON cust.id = c.customer_id AND cust.deleted_at IS NULL
			WHERE c.status = 'waiting_human'
			ORDER BY c.updated_at ASC
			LIMIT 10
		`)
		if err != nil {
			return err
		}
		for waitRows.Next() {
			var w WaitingConversationItem
			if err := waitRows.Scan(&w.ConversationID, &w.CustomerID, &w.CustomerName, &w.WidgetSessionID, &w.WaitingSince, &w.WaitSeconds); err != nil {
				waitRows.Close()
				return err
			}
			summary.LongestWaiting = append(summary.LongestWaiting, w)
		}
		waitRows.Close()
		return waitRows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("get analytics summary: %w", err)
	}
	return summary, nil
}

func (r *AdminRepository) ListAuditLogs(ctx context.Context, tenantID uuid.UUID, filter AuditLogFilter) ([]AuditLogItem, PageMeta, error) {
	items := make([]AuditLogItem, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{"1=1"}
		args := make([]any, 0, 8)
		argIdx := 1

		if act := strings.TrimSpace(filter.Action); act != "" {
			conditions = append(conditions, fmt.Sprintf("action = $%d", argIdx))
			args = append(args, act)
			argIdx++
		}
		if rt := strings.TrimSpace(filter.ResourceType); rt != "" {
			conditions = append(conditions, fmt.Sprintf("resource_type = $%d", argIdx))
			args = append(args, rt)
			argIdx++
		}
		if filter.ActorID != nil {
			conditions = append(conditions, fmt.Sprintf("actor_id = $%d", argIdx))
			args = append(args, *filter.ActorID)
			argIdx++
		}
		if reqID := strings.TrimSpace(filter.RequestID); reqID != "" {
			conditions = append(conditions, fmt.Sprintf("request_id = $%d", argIdx))
			args = append(args, reqID)
			argIdx++
		}
		if filter.From != nil {
			conditions = append(conditions, fmt.Sprintf("created_at >= $%d", argIdx))
			args = append(args, *filter.From)
			argIdx++
		}
		if filter.To != nil {
			conditions = append(conditions, fmt.Sprintf("created_at <= $%d", argIdx))
			args = append(args, *filter.To)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.audit_logs WHERE "+whereClause, args...).Scan(&total); err != nil {
			return err
		}

		limitIdx := argIdx
		offsetIdx := argIdx + 1
		queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)

		rows, err := tx.Query(ctx, fmt.Sprintf(`
			SELECT id, actor_id, action, resource_type, resource_id, metadata, request_id, created_at
			FROM public.audit_logs
			WHERE %s
			ORDER BY created_at DESC, id DESC
			LIMIT $%d OFFSET $%d
		`, whereClause, limitIdx, offsetIdx), queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var item AuditLogItem
			var rawMeta []byte
			if err := rows.Scan(
				&item.ID, &item.ActorID, &item.Action, &item.ResourceType,
				&item.ResourceID, &rawMeta, &item.RequestID, &item.CreatedAt,
			); err != nil {
				return err
			}
			item.Metadata = map[string]any{}
			if len(rawMeta) > 0 {
				_ = json.Unmarshal(rawMeta, &item.Metadata)
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list audit logs: %w", err)
	}
	return items, BuildPageMeta(filter.Page, filter.PageSize, total), nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
