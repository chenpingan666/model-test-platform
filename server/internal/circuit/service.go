package circuit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"model-test-platform/server/internal/domain"
)

const (
	StateClosed = "closed"
	StateOpen   = "open"

	ScopeProvider      = "provider"
	ScopeKey           = "provider_key"
	ScopeProviderModel = "provider_model"
	ScopeKeyModel      = "provider_key_model"
)

var ErrOpen = errors.New("circuit is open")

type Service struct {
	db  *gorm.DB
	now func() time.Time
}

func NewService(db *gorm.DB) *Service {
	return &Service{
		db:  db,
		now: time.Now,
	}
}

func (s *Service) CheckOpen(ctx context.Context, scope string, id uint64) error {
	var state domain.CircuitState
	err := s.db.WithContext(ctx).
		Where("scope = ? AND scope_id = ? AND state = ?", scope, id, StateOpen).
		First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if state.Reason != "" {
		return fmt.Errorf("%w: %s", ErrOpen, state.Reason)
	}
	return ErrOpen
}

func (s *Service) RecordOutcome(ctx context.Context, scope string, id uint64, errorClass domain.ErrorClass, threshold int) error {
	if errorClass == "" {
		return s.close(ctx, scope, id)
	}
	if threshold <= 0 {
		threshold = 1
	}
	scopes := affectedScopes(scope, id, errorClass)
	if len(scopes) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, target := range scopes {
			if err := s.recordFailure(ctx, tx, target.scope, target.id, errorClass, threshold); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) close(ctx context.Context, scope string, id uint64) error {
	now := s.now()
	return s.db.WithContext(ctx).
		Where("scope = ? AND scope_id = ?", scope, id).
		Assign(domain.CircuitState{
			State:        StateClosed,
			Reason:       "",
			FailureCount: 0,
			OpenedAt:     nil,
			HalfOpenAt:   nil,
			ClosedAt:     &now,
		}).
		FirstOrCreate(&domain.CircuitState{
			Scope:   scope,
			ScopeID: id,
		}).Error
}

func (s *Service) recordFailure(ctx context.Context, tx *gorm.DB, scope string, id uint64, errorClass domain.ErrorClass, threshold int) error {
	var state domain.CircuitState
	err := tx.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("scope = ? AND scope_id = ?", scope, id).
		First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state = domain.CircuitState{
			Scope:   scope,
			ScopeID: id,
			State:   StateClosed,
		}
		if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	state.FailureCount++
	if state.FailureCount >= threshold {
		now := s.now()
		state.State = StateOpen
		state.OpenedAt = &now
		state.ClosedAt = nil
		state.Reason = fmt.Sprintf("%s circuit opened after %d %s failures", scope, state.FailureCount, errorClass)
	}
	return tx.WithContext(ctx).Save(&state).Error
}

type scopedID struct {
	scope string
	id    uint64
}

func affectedScopes(scope string, id uint64, errorClass domain.ErrorClass) []scopedID {
	switch errorClass {
	case domain.ErrorUpstream5xx, domain.ErrorTransientNetwork, domain.ErrorRateLimit:
		if scope == ScopeProviderModel || scope == ScopeKeyModel {
			return []scopedID{{scope: scope, id: id}}
		}
	case domain.ErrorConfigAuth:
		if scope == ScopeKey {
			return []scopedID{{scope: ScopeKey, id: id}}
		}
	}
	return nil
}
