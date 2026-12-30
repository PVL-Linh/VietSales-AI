package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var ErrSettingsNotFound = errors.New("tenant settings not found")

type TenantSettings struct {
	WorkingHours      map[string]any `json:"working_hours"`
	HandoffTimeoutSec int            `json:"handoff_timeout_sec"`
	AllowedDomains    []string       `json:"allowed_domains"`
	ConsentText       string         `json:"consent_text"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type UpdateSettingsInput struct {
	WorkingHours      map[string]any `json:"working_hours"`
	HandoffTimeoutSec *int           `json:"handoff_timeout_sec"`
	AllowedDomains    []string       `json:"allowed_domains"`
	ConsentText       *string        `json:"consent_text"`
}

type SettingsRepository struct {
	pool *pgxpool.Pool
}

func NewSettingsRepository(pool *pgxpool.Pool) *SettingsRepository {
	return &SettingsRepository{pool: pool}
}

func (r *SettingsRepository) Get(ctx context.Context, tenantID uuid.UUID) (*TenantSettings, error) {
	var result TenantSettings
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var rawHours []byte
		err := tx.QueryRow(ctx, `
			SELECT working_hours, handoff_timeout_sec, allowed_domains, consent_text, updated_at
			FROM public.tenant_settings
		`).Scan(
			&rawHours,
			&result.HandoffTimeoutSec,
			&result.AllowedDomains,
			&result.ConsentText,
			&result.UpdatedAt,
		)
		if err != nil {
			return err
		}
		result.WorkingHours = map[string]any{}
		if len(rawHours) > 0 {
			if err := json.Unmarshal(rawHours, &result.WorkingHours); err != nil {
				return fmt.Errorf("unmarshal working_hours: %w", err)
			}
		}
		if result.AllowedDomains == nil {
			result.AllowedDomains = []string{}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSettingsNotFound
		}
		return nil, fmt.Errorf("get tenant settings: %w", err)
	}
	return &result, nil
}

func (r *SettingsRepository) Update(ctx context.Context, tenantID uuid.UUID, in UpdateSettingsInput) (*TenantSettings, error) {
	var result TenantSettings
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var rawHours []byte
		var currentHours []byte
		var currentTimeout int
		var currentDomains []string
		var currentConsent string

		err := tx.QueryRow(ctx, `
			SELECT working_hours, handoff_timeout_sec, allowed_domains, consent_text
			FROM public.tenant_settings
			FOR UPDATE
		`).Scan(&currentHours, &currentTimeout, &currentDomains, &currentConsent)
		if err != nil {
			return err
		}

		nextHours := currentHours
		if in.WorkingHours != nil {
			marshaled, err := json.Marshal(in.WorkingHours)
			if err != nil {
				return fmt.Errorf("marshal working_hours: %w", err)
			}
			nextHours = marshaled
		}
		nextTimeout := currentTimeout
		if in.HandoffTimeoutSec != nil {
			nextTimeout = *in.HandoffTimeoutSec
		}
		nextDomains := currentDomains
		if in.AllowedDomains != nil {
			nextDomains = in.AllowedDomains
		}
		nextConsent := currentConsent
		if in.ConsentText != nil {
			nextConsent = *in.ConsentText
		}

		err = tx.QueryRow(ctx, `
			UPDATE public.tenant_settings
			SET working_hours = $1::jsonb,
				handoff_timeout_sec = $2,
				allowed_domains = $3,
				consent_text = $4
			RETURNING working_hours, handoff_timeout_sec, allowed_domains, consent_text, updated_at
		`, string(nextHours), nextTimeout, nextDomains, nextConsent).Scan(
			&rawHours,
			&result.HandoffTimeoutSec,
			&result.AllowedDomains,
			&result.ConsentText,
			&result.UpdatedAt,
		)
		if err != nil {
			return err
		}

		result.WorkingHours = map[string]any{}
		if len(rawHours) > 0 {
			if err := json.Unmarshal(rawHours, &result.WorkingHours); err != nil {
				return fmt.Errorf("unmarshal updated working_hours: %w", err)
			}
		}
		if result.AllowedDomains == nil {
			result.AllowedDomains = []string{}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSettingsNotFound
		}
		return nil, fmt.Errorf("update tenant settings: %w", err)
	}
	return &result, nil
}
