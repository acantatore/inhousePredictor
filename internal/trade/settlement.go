package trade

import (
	"context"
	"fmt"
	"math/big"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type settlementHolding struct {
	userID uuid.UUID
	shares float64
}

// allocateSettlement returns integral awards whose sum is exactly collateral.
// Fractional remainders are ranked by size; user ID provides a stable tie-break.
func allocateSettlement(collateral int64, holdings []settlementHolding) (map[uuid.UUID]int64, error) {
	if collateral < 0 || len(holdings) == 0 {
		return nil, fmt.Errorf("settlement blocked: nonnegative collateral and positive winning holdings required")
	}
	totalShares := new(big.Rat)
	weights := make(map[uuid.UUID]*big.Rat, len(holdings))
	for _, h := range holdings {
		weight := new(big.Rat).SetFloat64(h.shares)
		if weight == nil || weight.Sign() <= 0 {
			return nil, fmt.Errorf("settlement blocked: invalid winning shares")
		}
		if _, exists := weights[h.userID]; exists {
			return nil, fmt.Errorf("settlement blocked: duplicate winning holding")
		}
		weights[h.userID] = weight
		totalShares.Add(totalShares, weight)
	}
	type remainder struct {
		userID uuid.UUID
		fraction *big.Rat
	}
	remainders := make([]remainder, 0, len(weights))
	awards := make(map[uuid.UUID]int64, len(weights))
	remaining := collateral
	for id, weight := range weights {
		exact := new(big.Rat).Mul(new(big.Rat).SetInt64(collateral), weight)
		exact.Quo(exact, totalShares)
		floor := new(big.Int).Quo(exact.Num(), exact.Denom()).Int64()
		awards[id] = floor
		remaining -= floor
		remainders = append(remainders, remainder{id, new(big.Rat).Sub(exact, new(big.Rat).SetInt64(floor))})
	}
	if remaining < 0 || remaining >= int64(len(remainders)) {
		return nil, fmt.Errorf("settlement blocked: inconsistent allocation remainder")
	}
	sort.Slice(remainders, func(i, j int) bool {
		switch remainders[i].fraction.Cmp(remainders[j].fraction) {
		case 0:
			return remainders[i].userID.String() < remainders[j].userID.String()
		case 1:
			return true
		default:
			return false
		}
	})
	for _, r := range remainders[:int(remaining)] {
		awards[r.userID]++
	}
	return awards, nil
}

// readSettlementRefunds collects creator liquidity plus net trade costs.
// A negative net refund would require an approved clawback policy rather than
// silently debiting users. Likewise, an inconsistent ledger must be reconciled.
func readSettlementRefunds(ctx context.Context, tx pgx.Tx, marketID uuid.UUID, initialLiquidity int64, creatorID uuid.UUID, optionLedger bool, collateral int64) (map[uuid.UUID]int64, error) {
	table := "trades"
	if optionLedger {
		table = "option_trades"
	}
	rows, err := tx.Query(ctx, fmt.Sprintf(`
		SELECT user_id, SUM(cost)::BIGINT
		FROM (
			SELECT user_id, cost FROM %s WHERE market_id = $1
			UNION ALL
			SELECT $2::uuid, $3::bigint
		) costs
		GROUP BY user_id
	`, table), marketID, creatorID, initialLiquidity)
	if err != nil {
		return nil, fmt.Errorf("read cancellation refunds: %w", err)
	}
	defer rows.Close()
	refunds := make(map[uuid.UUID]int64)
	remaining := collateral
	for rows.Next() {
		var id uuid.UUID
		var refund int64
		if err := rows.Scan(&id, &refund); err != nil {
			return nil, err
		}
		if refund < 0 {
			return nil, fmt.Errorf("settlement blocked: negative net cancellation refund needs policy")
		}
		if refund > remaining {
			return nil, fmt.Errorf("settlement blocked: refunds exceed collateral")
		}
		refunds[id] = refund
		remaining -= refund
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if remaining != 0 {
		return nil, fmt.Errorf("settlement blocked: cancellation ledger does not match collateral")
	}
	return refunds, nil
}

func readWinningHoldings(ctx context.Context, tx pgx.Tx, marketID uuid.UUID, outcome string, optionLedger bool) ([]settlementHolding, error) {
	var rows pgx.Rows
	var err error
	if optionLedger {
		// The option is the actual resolution identity for an option market.
		winners, err := tx.Query(ctx, `SELECT id FROM market_options WHERE market_id = $1 AND is_winner = true LIMIT 2`, marketID)
		if err != nil {
			return nil, err
		}
		var ids []uuid.UUID
		for winners.Next() {
			var id uuid.UUID
			if err := winners.Scan(&id); err != nil {
				winners.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		err = winners.Err()
		winners.Close()
		if err != nil {
			return nil, err
		}
		if len(ids) != 1 {
			return nil, fmt.Errorf("settlement blocked: exactly one winning option is required")
		}
		rows, err = tx.Query(ctx, `SELECT user_id, shares FROM option_positions WHERE market_option_id = $1 AND shares > 0`, ids[0])
		if err != nil {
			return nil, err
		}
	} else {
		var col string
		switch outcome {
		case "yes":
			col = "yes_shares"
		case "no":
			col = "no_shares"
		default:
			return nil, fmt.Errorf("settlement blocked: invalid binary outcome")
		}
		rows, err = tx.Query(ctx, fmt.Sprintf(`SELECT user_id, %s FROM positions WHERE market_id = $1 AND %s > 0`, col, col), marketID)
		if err != nil {
			return nil, err
		}
	}
	defer rows.Close()
	var holdings []settlementHolding
	for rows.Next() {
		var holding settlementHolding
		if err := rows.Scan(&holding.userID, &holding.shares); err != nil {
			return nil, err
		}
		holdings = append(holdings, holding)
	}
	return holdings, rows.Err()
}

func applySettlementAwards(ctx context.Context, tx pgx.Tx, awards map[uuid.UUID]int64) error {
	ids := make([]uuid.UUID, 0, len(awards))
	for id := range awards {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, id := range ids {
		tag, err := tx.Exec(ctx, `UPDATE users SET balance = balance + $1 WHERE id = $2`, awards[id], id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("settlement blocked: recipient account unavailable")
		}
	}
	return nil
}
