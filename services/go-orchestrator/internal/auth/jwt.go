package auth

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	TokenTypeAccess  = "access"
	TokenTypeRefresh = "refresh"
	TokenTypeWidget  = "widget"
	TokenTypeRun     = "agent_run"
)

type Claims struct {
	TenantID  string `json:"tenant_id"`
	Role      string `json:"role"`
	TokenType string `json:"token_type"`
	jwt.RegisteredClaims
}

type WidgetClaims struct {
	TenantID        string `json:"tenant_id"`
	ConversationID  string `json:"conversation_id"`
	WidgetSessionID string `json:"widget_session_id"`
	Scope           string `json:"scope"`
	TokenType       string `json:"token_type"`
	jwt.RegisteredClaims
}

type RunClaims struct {
	AgentRunID     string `json:"agent_run_id"`
	TenantID       string `json:"tenant_id"`
	ConversationID string `json:"conversation_id"`
	CustomerID     string `json:"customer_id,omitempty"`
	Scope          string `json:"scope"`
	TokenType      string `json:"token_type"`
	jwt.RegisteredClaims
}

type TokenManager struct {
	secret     []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
}

func NewTokenManager(secret string, accessTTL, refreshTTL time.Duration) *TokenManager {
	return &TokenManager{
		secret:     []byte(secret),
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
	}
}

func (m *TokenManager) GenerateAccessToken(userID, tenantID uuid.UUID, role string) (string, error) {
	now := time.Now().UTC()
	claims := Claims{
		TenantID:  tenantID.String(),
		Role:      role,
		TokenType: TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.accessTTL)),
			Issuer:    "vietsales-ai",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(m.secret)
}

func (m *TokenManager) GenerateRefreshToken(userID, tenantID uuid.UUID, role string) (string, string, error) {
	now := time.Now().UTC()
	jti := uuid.NewString()
	claims := Claims{
		TenantID:  tenantID.String(),
		Role:      role,
		TokenType: TokenTypeRefresh,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.refreshTTL)),
			Issuer:    "vietsales-ai",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secret)
	if err != nil {
		return "", "", err
	}
	return signed, jti, nil
}

func (m *TokenManager) ParseToken(tokenString string) (*Claims, error) {
	parsed, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return m.secret, nil
	}, jwt.WithIssuer("vietsales-ai"))
	if err != nil {
		return nil, err
	}
	claims, ok := parsed.Claims.(*Claims)
	if !ok || !parsed.Valid {
		return nil, fmt.Errorf("invalid token claims")
	}
	return claims, nil
}

func (m *TokenManager) AccessTTL() time.Duration {
	return m.accessTTL
}

func (m *TokenManager) RefreshTTL() time.Duration {
	return m.refreshTTL
}

func (m *TokenManager) GenerateWidgetToken(tenantID, conversationID uuid.UUID, widgetSessionID string, ttl time.Duration) (string, time.Time, error) {
	now := time.Now().UTC()
	expiresAt := now.Add(ttl)
	claims := WidgetClaims{
		TenantID:        tenantID.String(),
		ConversationID:  conversationID.String(),
		WidgetSessionID: widgetSessionID,
		Scope:           "widget",
		TokenType:       TokenTypeWidget,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   widgetSessionID,
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			Issuer:    "vietsales-ai",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secret)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

func (m *TokenManager) ParseWidgetToken(tokenString string) (*WidgetClaims, error) {
	parsed, err := jwt.ParseWithClaims(tokenString, &WidgetClaims{}, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return m.secret, nil
	}, jwt.WithIssuer("vietsales-ai"))
	if err != nil {
		return nil, err
	}
	claims, ok := parsed.Claims.(*WidgetClaims)
	if !ok || !parsed.Valid || claims.TokenType != TokenTypeWidget || claims.Scope != "widget" {
		return nil, fmt.Errorf("invalid widget token claims")
	}
	return claims, nil
}

func (m *TokenManager) GenerateRunToken(agentRunID, tenantID, conversationID uuid.UUID, customerID *uuid.UUID, ttl time.Duration) (string, error) {
	now := time.Now().UTC()
	custStr := ""
	if customerID != nil && *customerID != uuid.Nil {
		custStr = customerID.String()
	}
	claims := RunClaims{
		AgentRunID:     agentRunID.String(),
		TenantID:       tenantID.String(),
		ConversationID: conversationID.String(),
		CustomerID:     custStr,
		Scope:          "tool_gateway",
		TokenType:      TokenTypeRun,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   agentRunID.String(),
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			Issuer:    "vietsales-ai",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(m.secret)
}

func (m *TokenManager) ParseRunToken(tokenString string) (*RunClaims, error) {
	parsed, err := jwt.ParseWithClaims(tokenString, &RunClaims{}, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return m.secret, nil
	}, jwt.WithIssuer("vietsales-ai"))
	if err != nil {
		return nil, err
	}
	claims, ok := parsed.Claims.(*RunClaims)
	if !ok || !parsed.Valid || claims.TokenType != TokenTypeRun || claims.Scope != "tool_gateway" {
		return nil, fmt.Errorf("invalid run token claims")
	}
	return claims, nil
}
