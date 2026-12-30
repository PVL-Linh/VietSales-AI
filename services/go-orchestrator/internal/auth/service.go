package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrAccountInactive    = errors.New("account or tenant is inactive")
	ErrInvalidToken       = errors.New("invalid or revoked token")
)

type UserSummary struct {
	ID       uuid.UUID `json:"id"`
	Email    string    `json:"email"`
	FullName string    `json:"full_name"`
	Status   string    `json:"status"`
}

type TenantMembershipSummary struct {
	TenantID     uuid.UUID `json:"tenant_id"`
	TenantName   string    `json:"tenant_name"`
	TenantSlug   string    `json:"tenant_slug"`
	TenantStatus string    `json:"tenant_status"`
	Role         string    `json:"role"`
}

type AuthTokenResponse struct {
	AccessToken  string                    `json:"access_token"`
	RefreshToken string                    `json:"refresh_token"`
	TokenType    string                    `json:"token_type"`
	ExpiresIn    int                       `json:"expires_in"`
	User         UserSummary               `json:"user"`
	ActiveTenant TenantMembershipSummary   `json:"active_tenant"`
	Memberships  []TenantMembershipSummary `json:"memberships"`
}

type MeResponse struct {
	User   UserSummary             `json:"user"`
	Tenant TenantMembershipSummary `json:"tenant"`
}

type loginMembershipRow struct {
	UserID       uuid.UUID
	Email        string
	PasswordHash string
	FullName     string
	UserStatus   string
	TenantID     uuid.UUID
	TenantName   string
	TenantSlug   string
	TenantStatus string
	Role         string
}

type storedRefreshSession struct {
	UserID   string `json:"user_id"`
	Email    string `json:"email"`
	TenantID string `json:"tenant_id"`
	Role     string `json:"role"`
}

type Service struct {
	pool   *pgxpool.Pool
	valkey *redis.Client
	tokens *TokenManager
}

func NewService(pool *pgxpool.Pool, valkey *redis.Client, tokens *TokenManager) *Service {
	return &Service{
		pool:   pool,
		valkey: valkey,
		tokens: tokens,
	}
}

func (s *Service) Login(ctx context.Context, email, password string) (*AuthTokenResponse, error) {
	rows, err := s.fetchMembershipsByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrInvalidCredentials
	}

	first := rows[0]
	ok, err := VerifyPassword(password, first.PasswordHash)
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}
	if first.UserStatus != "active" {
		return nil, ErrAccountInactive
	}

	return s.issueTokenBundle(ctx, rows, uuid.Nil)
}

func (s *Service) Refresh(ctx context.Context, refreshToken string) (*AuthTokenResponse, error) {
	claims, err := s.tokens.ParseToken(refreshToken)
	if err != nil || claims.TokenType != TokenTypeRefresh || claims.ID == "" {
		return nil, ErrInvalidToken
	}

	key := refreshRedisKey(claims.ID)
	raw, err := s.valkey.GetDel(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrInvalidToken
		}
		return nil, fmt.Errorf("consume refresh session: %w", err)
	}

	var sess storedRefreshSession
	if err := json.Unmarshal([]byte(raw), &sess); err != nil {
		return nil, ErrInvalidToken
	}
	if sess.UserID != claims.Subject || sess.TenantID != claims.TenantID {
		return nil, ErrInvalidToken
	}

	preferredTenantID, err := uuid.Parse(sess.TenantID)
	if err != nil {
		return nil, ErrInvalidToken
	}

	rows, err := s.fetchMembershipsByEmail(ctx, sess.Email)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].UserStatus != "active" {
		return nil, ErrAccountInactive
	}

	return s.issueTokenBundle(ctx, rows, preferredTenantID)
}

func (s *Service) Logout(ctx context.Context, refreshToken string, expectedUserID uuid.UUID) error {
	claims, err := s.tokens.ParseToken(refreshToken)
	if err != nil || claims.TokenType != TokenTypeRefresh || claims.ID == "" {
		return ErrInvalidToken
	}
	if claims.Subject != expectedUserID.String() {
		return ErrInvalidToken
	}
	if err := s.valkey.Del(ctx, refreshRedisKey(claims.ID)).Err(); err != nil {
		return fmt.Errorf("revoke refresh session: %w", err)
	}
	_ = s.valkey.SRem(ctx, userRefreshSetKey(expectedUserID), claims.ID).Err()
	return nil
}

func (s *Service) RevokeAllUserSessions(ctx context.Context, userID uuid.UUID) error {
	if s.valkey == nil {
		return nil
	}
	setKey := userRefreshSetKey(userID)
	jtis, err := s.valkey.SMembers(ctx, setKey).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("list user refresh sessions: %w", err)
	}
	keys := make([]string, 0, len(jtis)+1)
	for _, jti := range jtis {
		keys = append(keys, refreshRedisKey(jti))
	}
	keys = append(keys, setKey)
	if err := s.valkey.Del(ctx, keys...).Err(); err != nil {
		return fmt.Errorf("delete user refresh sessions: %w", err)
	}
	return nil
}

func (s *Service) GetMe(ctx context.Context, tenantID, userID uuid.UUID) (*MeResponse, error) {
	var resp MeResponse
	err := db.WithTenantTx(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT
				u.id, u.email, u.full_name, u.status,
				t.id, t.name, t.slug, t.status, tm.role
			FROM public.tenant_members tm
			INNER JOIN public.users u ON u.id = tm.user_id
			INNER JOIN public.tenants t ON t.id = tm.tenant_id
			WHERE tm.user_id = $1
		`, userID).Scan(
			&resp.User.ID,
			&resp.User.Email,
			&resp.User.FullName,
			&resp.User.Status,
			&resp.Tenant.TenantID,
			&resp.Tenant.TenantName,
			&resp.Tenant.TenantSlug,
			&resp.Tenant.TenantStatus,
			&resp.Tenant.Role,
		)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		return nil, fmt.Errorf("query current user membership: %w", err)
	}
	return &resp, nil
}

func (s *Service) fetchMembershipsByEmail(ctx context.Context, email string) ([]loginMembershipRow, error) {
	cleaned := strings.TrimSpace(email)
	rows, err := s.pool.Query(ctx, `
		SELECT
			user_id, email, password_hash, full_name, user_status,
			tenant_id, tenant_name, tenant_slug, tenant_status, role
		FROM public.auth_get_login_memberships($1)
	`, cleaned)
	if err != nil {
		return nil, fmt.Errorf("lookup login memberships: %w", err)
	}
	defer rows.Close()

	var result []loginMembershipRow
	for rows.Next() {
		var r loginMembershipRow
		if err := rows.Scan(
			&r.UserID,
			&r.Email,
			&r.PasswordHash,
			&r.FullName,
			&r.UserStatus,
			&r.TenantID,
			&r.TenantName,
			&r.TenantSlug,
			&r.TenantStatus,
			&r.Role,
		); err != nil {
			return nil, fmt.Errorf("scan login membership: %w", err)
		}
		result = append(result, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate login memberships: %w", err)
	}
	return result, nil
}

func (s *Service) issueTokenBundle(ctx context.Context, rows []loginMembershipRow, preferredTenantID uuid.UUID) (*AuthTokenResponse, error) {
	memberships := make([]TenantMembershipSummary, 0, len(rows))
	var active *TenantMembershipSummary

	for _, r := range rows {
		m := TenantMembershipSummary{
			TenantID:     r.TenantID,
			TenantName:   r.TenantName,
			TenantSlug:   r.TenantSlug,
			TenantStatus: r.TenantStatus,
			Role:         r.Role,
		}
		memberships = append(memberships, m)
		if r.TenantStatus == "active" {
			if preferredTenantID != uuid.Nil && r.TenantID == preferredTenantID {
				copyM := m
				active = &copyM
			} else if active == nil {
				copyM := m
				active = &copyM
			}
		}
	}

	if active == nil {
		return nil, ErrAccountInactive
	}

	first := rows[0]
	accessToken, err := s.tokens.GenerateAccessToken(first.UserID, active.TenantID, active.Role)
	if err != nil {
		return nil, fmt.Errorf("generate access token: %w", err)
	}
	refreshToken, jti, err := s.tokens.GenerateRefreshToken(first.UserID, active.TenantID, active.Role)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	sessPayload, err := json.Marshal(storedRefreshSession{
		UserID:   first.UserID.String(),
		Email:    first.Email,
		TenantID: active.TenantID.String(),
		Role:     active.Role,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal refresh session: %w", err)
	}

	if err := s.valkey.Set(ctx, refreshRedisKey(jti), sessPayload, s.tokens.RefreshTTL()).Err(); err != nil {
		return nil, fmt.Errorf("store refresh session: %w", err)
	}
	_ = s.valkey.SAdd(ctx, userRefreshSetKey(first.UserID), jti).Err()
	_ = s.valkey.Expire(ctx, userRefreshSetKey(first.UserID), s.tokens.RefreshTTL()).Err()

	return &AuthTokenResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.tokens.AccessTTL().Seconds()),
		User: UserSummary{
			ID:       first.UserID,
			Email:    first.Email,
			FullName: first.FullName,
			Status:   first.UserStatus,
		},
		ActiveTenant: *active,
		Memberships:  memberships,
	}, nil
}

func refreshRedisKey(jti string) string {
	return "vietsales:refresh:" + jti
}

func userRefreshSetKey(userID uuid.UUID) string {
	return "vietsales:user_refresh:" + userID.String()
}
