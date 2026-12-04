package trade

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PayoutService struct {
	db *pgxpool.Pool
}

func NewPayoutService(db *pgxpool.Pool) *PayoutService {
	return &PayoutService{db: db}
}

func (s *PayoutService) Payout(ctx context.Context, marketID uuid.UUID, outcome string) error {
	repo := NewRepository(s.db)
	return repo.Payout(ctx, marketID, outcome)
}

func (s *PayoutService) FinalizeEligiblePayouts(ctx context.Context) error {
	repo := NewRepository(s.db)
	ids, outcomes, err := repo.ReadyForPayout(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for i := range ids {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := repo.Payout(ctx, ids[i], outcomes[i]); err != nil {
			failures = append(failures, fmt.Errorf("settle market %s: %w", ids[i], err))
		}
	}
	return errors.Join(failures...)
}
