package trade

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/naranjax/inhousepredictor/internal/cpmm"
	"github.com/naranjax/inhousepredictor/internal/httpx"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

type executeParams struct {
	UserID   uuid.UUID
	MarketID uuid.UUID
	Side     Side
	OptionID *uuid.UUID
	Cost     int64
}

type executeResult struct {
	Trade       *Trade
	NewPool     cpmm.Pool
	UserBalance int64
	Options     []wsOptionProxy
}

type wsOptionProxy struct {
	OptionID    string
	Label       string
	Probability int
}

// execute runs a full trade atomically at serializable isolation:
// lock pool → validate market open → compute CPMM → debit user → update pool → record trade → upsert position.
func (r *Repository) execute(ctx context.Context, p executeParams) (*executeResult, error) {
	if p.OptionID != nil {
		return r.executeMulti(ctx, p)
	}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Read + lock pool to prevent concurrent trades on same market
	var snapshot MarketSnapshot
	err = tx.QueryRow(ctx, `
		SELECT m.status, m.creator_id, m.closes_at, p.yes_reserve, p.no_reserve, p.total_collateral
		FROM markets m
		JOIN pools p ON p.market_id = m.id
		WHERE m.id = $1
		FOR UPDATE OF p, m
	`, p.MarketID).Scan(&snapshot.Status, &snapshot.CreatorID, &snapshot.ClosesAt, &snapshot.YesReserve, &snapshot.NoReserve, &snapshot.TotalCollateral)
	if err != nil {
		return nil, fmt.Errorf("get pool: %w", err)
	}
	pool := cpmm.Pool{YesReserve: snapshot.YesReserve, NoReserve: snapshot.NoReserve, K: snapshot.YesReserve * snapshot.NoReserve}

	if snapshot.Status != "open" {
		return nil, httpx.NewError(409, httpx.CodeMarketClosed, "Trading is closed for this market.", nil)
	}
	if !snapshot.ClosesAt.After(nowUTC()) {
		_, _ = tx.Exec(ctx, `UPDATE markets SET status = 'closed' WHERE id = $1 AND status = 'open'`, p.MarketID)
		return nil, httpx.NewError(409, httpx.CodeMarketClosed, "Trading is closed for this market.", nil)
	}
	if snapshot.CreatorID == p.UserID {
		return nil, httpx.NewError(409, httpx.CodeCreatorRestricted, "You cannot trade a market you created.", nil)
	}

	priceBefore := pool.YesPrice()

	var shares float64
	var newPool cpmm.Pool
	var proceeds int64
	var isSell bool

	// Handle buy orders
	if p.Side == SideYes {
		shares, newPool, err = pool.BuyYes(p.Cost)
	} else if p.Side == SideNo {
		shares, newPool, err = pool.BuyNo(p.Cost)
	} else if p.Side == SideSellYes || p.Side == SideSellNo {
		// Handle sell orders
		isSell = true
		var yesShares, noShares float64
		err = tx.QueryRow(ctx, `
			SELECT yes_shares, no_shares FROM positions
			WHERE user_id = $1 AND market_id = $2
		`, p.UserID, p.MarketID).Scan(&yesShares, &noShares)
		if err != nil {
			return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have a position in this market.", err)
		}

		if p.Side == SideSellYes {
			if yesShares < float64(p.Cost) {
				return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have enough YES shares to sell.", nil)
			}
			shares = float64(p.Cost)
			proceeds, newPool, err = pool.SellYes(shares)
		} else {
			if noShares < float64(p.Cost) {
				return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have enough NO shares to sell.", nil)
			}
			shares = float64(p.Cost)
			proceeds, newPool, err = pool.SellNo(shares)
		}
	}

	if err != nil {
		return nil, httpx.NewError(400, httpx.CodeValidation, err.Error(), err)
	}

	priceAfter := newPool.YesPrice()

	// Update user balance (debit for buys, credit for sells)
	var userBalance int64
	var tag pgconn.CommandTag
	if isSell {
		tag, err = tx.Exec(ctx, `
			UPDATE users SET balance = balance + $1
			WHERE id = $2
		`, proceeds, p.UserID)
	} else {
		tag, err = tx.Exec(ctx, `
			UPDATE users SET balance = balance - $1
			WHERE id = $2 AND balance >= $1
		`, p.Cost, p.UserID)
	}
	if err != nil {
		return nil, fmt.Errorf("update user balance: %w", err)
	}
	if tag.RowsAffected() == 0 && !isSell {
		return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have enough points for this trade.", nil)
	}
	if err := tx.QueryRow(ctx, `SELECT balance FROM users WHERE id = $1`, p.UserID).Scan(&userBalance); err != nil {
		return nil, fmt.Errorf("get user balance: %w", err)
	}

	// Update pool state (add collateral for buys, subtract for sells)
	collateralDelta := p.Cost
	if isSell {
		collateralDelta = -proceeds
	}
	_, err = tx.Exec(ctx, `
		UPDATE pools
		SET yes_reserve = $1, no_reserve = $2,
		    total_collateral = total_collateral + $3, updated_at = NOW()
		WHERE market_id = $4
	`, newPool.YesReserve, newPool.NoReserve, collateralDelta, p.MarketID)
	if err != nil {
		return nil, fmt.Errorf("update pool: %w", err)
	}

	// Record immutable trade (negative cost for sells to track proceeds)
	tradeCost := p.Cost
	if isSell {
		tradeCost = -proceeds
	}
	t := &Trade{
		UserID: p.UserID, MarketID: p.MarketID,
		Side: p.Side, Shares: shares, Cost: tradeCost,
		UserBalance:    userBalance,
		YesPriceBefore: priceBefore, YesPriceAfter: priceAfter,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO trades
		  (user_id, market_id, side, shares, cost, yes_price_before, yes_price_after)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		RETURNING id, created_at
	`, t.UserID, t.MarketID, string(t.Side), t.Shares, t.Cost,
		t.YesPriceBefore, t.YesPriceAfter,
	).Scan(&t.ID, &t.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert trade: %w", err)
	}

	// Upsert position (add shares for buys, subtract for sells)
	shareDelta := shares
	if isSell {
		shareDelta = -shares
	}
	if p.Side == SideYes || p.Side == SideSellYes {
		_, err = tx.Exec(ctx, `
			INSERT INTO positions (user_id, market_id, yes_shares, no_shares)
			VALUES ($1,$2,$3,0)
			ON CONFLICT (user_id, market_id)
			DO UPDATE SET yes_shares = positions.yes_shares + $3
		`, p.UserID, p.MarketID, shareDelta)
	} else {
		_, err = tx.Exec(ctx, `
			INSERT INTO positions (user_id, market_id, yes_shares, no_shares)
			VALUES ($1,$2,0,$3)
			ON CONFLICT (user_id, market_id)
			DO UPDATE SET no_shares = positions.no_shares + $3
		`, p.UserID, p.MarketID, shareDelta)
	}
	if err != nil {
		return nil, fmt.Errorf("upsert position: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		if httpx.IsSerialization(err) || errors.Is(err, pgx.ErrTxCommitRollback) {
			return nil, err
		}
		return nil, fmt.Errorf("commit: %w", err)
	}

	return &executeResult{Trade: t, NewPool: newPool, UserBalance: userBalance}, nil
}

func (r *Repository) executeMulti(ctx context.Context, p executeParams) (*executeResult, error) {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, fmt.Errorf("begin multi tx: %w", err)
	}
	defer tx.Rollback(ctx)
	var status string
	var creatorID uuid.UUID
	var closesAt time.Time
	if err := tx.QueryRow(ctx, `SELECT status, creator_id, closes_at FROM markets WHERE id = $1 FOR UPDATE`, p.MarketID).Scan(&status, &creatorID, &closesAt); err != nil {
		return nil, fmt.Errorf("get market for multi trade: %w", err)
	}
	if status != "open" || !closesAt.After(nowUTC()) {
		return nil, httpx.NewError(409, httpx.CodeMarketClosed, "Trading is closed for this market.", nil)
	}
	if creatorID == p.UserID {
		return nil, httpx.NewError(409, httpx.CodeCreatorRestricted, "You cannot trade a market you created.", nil)
	}
	rows, err := tx.Query(ctx, `SELECT id, label, collateral, is_winner FROM market_options WHERE market_id = $1 ORDER BY sort_order ASC, created_at ASC FOR UPDATE`, p.MarketID)
	if err != nil {
		return nil, fmt.Errorf("load market options: %w", err)
	}
	defer rows.Close()
	type optionState struct {
		id         uuid.UUID
		label      string
		collateral int64
		winner     bool
	}
	var options []optionState
	var total int64
	for rows.Next() {
		var o optionState
		if err := rows.Scan(&o.id, &o.label, &o.collateral, &o.winner); err != nil {
			return nil, fmt.Errorf("scan option: %w", err)
		}
		total += o.collateral
		options = append(options, o)
	}
	if len(options) == 0 {
		return nil, httpx.NewError(409, httpx.CodeInvalidState, "This market has no options configured.", nil)
	}
	selectedIdx := -1
	for i, opt := range options {
		if opt.id == *p.OptionID {
			selectedIdx = i
			break
		}
	}
	if selectedIdx == -1 {
		return nil, httpx.NewError(400, httpx.CodeValidation, "Selected option is invalid for this market.", nil)
	}
	selected := options[selectedIdx]
	probBefore := float64(selected.collateral) / float64(total)
	if probBefore <= 0 {
		probBefore = 0.05
	}

	// Check if this is a sell order
	isSell := p.Side == SideSellYes || p.Side == SideSellNo
	fmt.Printf("[DEBUG] executeMulti - Side: %q, isSell: %v, OptionID: %v, Cost: %d\n", p.Side, isSell, p.OptionID, p.Cost)

	var shares float64
	var proceeds int64
	var userBalance int64
	var tag pgconn.CommandTag

	if isSell {
		// Handle sell order for multi-option market
		// Check user's position in option_positions first, then fall back to positions table
		var userShares float64
		err = tx.QueryRow(ctx, `
			SELECT shares FROM option_positions
			WHERE user_id = $1 AND market_option_id = $2
		`, p.UserID, *p.OptionID).Scan(&userShares)

		useBinaryPosition := false
		var yesShares, noShares float64
		if err != nil {
			// Try positions table (for binary markets bought through execute())
			err2 := tx.QueryRow(ctx, `
				SELECT yes_shares, no_shares FROM positions
				WHERE user_id = $1 AND market_id = $2
			`, p.UserID, p.MarketID).Scan(&yesShares, &noShares)
			if err2 != nil {
				return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have a position in this option.", err)
			}
			useBinaryPosition = true
			// Determine which shares to use based on option label
			if selected.label == "YES" {
				userShares = yesShares
			} else {
				userShares = noShares
			}
		}

		shares = float64(p.Cost) // p.Cost contains shares to sell for sell orders
		if userShares < shares {
			return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, fmt.Sprintf("You only have %.2f shares to sell.", userShares), nil)
		}

		// Calculate proceeds: shares * current probability
		proceeds = int64(shares * probBefore)
		if proceeds <= 0 {
			return nil, httpx.NewError(409, httpx.CodeInvalidState, "Cannot sell shares at current market price.", nil)
		}

		// Credit user balance
		tag, err = tx.Exec(ctx, `UPDATE users SET balance = balance + $1 WHERE id = $2`, proceeds, p.UserID)
		if err != nil {
			return nil, fmt.Errorf("credit user balance: %w", err)
		}

		// Reduce option collateral
		collateralReduction := proceeds
		if _, err := tx.Exec(ctx, `UPDATE market_options SET collateral = collateral - $1 WHERE id = $2`, collateralReduction, selected.id); err != nil {
			return nil, fmt.Errorf("update option collateral: %w", err)
		}
		selected.collateral -= collateralReduction
		total -= collateralReduction

		// Subtract shares from appropriate position table
		if useBinaryPosition {
			// Update positions table (binary market)
			if selected.label == "YES" {
				_, err = tx.Exec(ctx, `
					UPDATE positions SET yes_shares = yes_shares - $1
					WHERE user_id = $2 AND market_id = $3
				`, shares, p.UserID, p.MarketID)
			} else {
				_, err = tx.Exec(ctx, `
					UPDATE positions SET no_shares = no_shares - $1
					WHERE user_id = $2 AND market_id = $3
				`, shares, p.UserID, p.MarketID)
			}
		} else {
			// Update option_positions table (multi-option market)
			_, err = tx.Exec(ctx, `
				UPDATE option_positions SET shares = shares - $1
				WHERE user_id = $2 AND market_option_id = $3
			`, shares, p.UserID, *p.OptionID)
		}
		if err != nil {
			return nil, fmt.Errorf("update position: %w", err)
		}
	} else {
		// Handle buy order (existing logic)
		shares = float64(p.Cost) / probBefore
		tag, err = tx.Exec(ctx, `UPDATE users SET balance = balance - $1 WHERE id = $2 AND balance >= $1`, p.Cost, p.UserID)
		if err != nil {
			return nil, fmt.Errorf("debit user balance: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil, httpx.NewError(409, httpx.CodeInsufficientBalance, "You do not have enough points for this trade.", nil)
		}

		if _, err := tx.Exec(ctx, `UPDATE market_options SET collateral = collateral + $1 WHERE id = $2`, p.Cost, selected.id); err != nil {
			return nil, fmt.Errorf("update option collateral: %w", err)
		}
		selected.collateral += p.Cost
		total += p.Cost

		// Add shares to position
		if _, err := tx.Exec(ctx, `
			INSERT INTO option_positions (user_id, market_option_id, shares)
			VALUES ($1,$2,$3)
			ON CONFLICT (user_id, market_option_id)
			DO UPDATE SET shares = option_positions.shares + EXCLUDED.shares
		`, p.UserID, *p.OptionID, shares); err != nil {
			return nil, fmt.Errorf("upsert option position: %w", err)
		}
	}

	// Get updated user balance
	if err := tx.QueryRow(ctx, `SELECT balance FROM users WHERE id = $1`, p.UserID).Scan(&userBalance); err != nil {
		return nil, fmt.Errorf("load user balance: %w", err)
	}

	probAfter := float64(selected.collateral) / float64(total)
	if probAfter <= 0 {
		probAfter = 0.05
	}

	// Record trade (negative cost for sells to track proceeds)
	tradeCost := p.Cost
	if isSell {
		tradeCost = -proceeds
	}
	trade := &Trade{
		UserID: p.UserID, MarketID: p.MarketID, OptionID: p.OptionID, OptionLabel: selected.label,
		Shares: shares, Cost: tradeCost, Side: p.Side, UserBalance: userBalance,
		YesPriceBefore: probBefore, YesPriceAfter: probAfter,
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO option_trades (user_id, market_id, market_option_id, side, shares, cost, probability_before, probability_after)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id, created_at
	`, trade.UserID, trade.MarketID, *trade.OptionID, string(trade.Side), trade.Shares, trade.Cost, probBefore, probAfter).Scan(&trade.ID, &trade.CreatedAt); err != nil {
		return nil, fmt.Errorf("insert option trade: %w", err)
	}
	pointsJSON := "{"
	for i, opt := range options {
		if i > 0 {
			pointsJSON += ","
		}
		coll := opt.collateral
		if opt.id == selected.id {
			coll = selected.collateral
		}
		pointsJSON += fmt.Sprintf("\"%s\":%d", opt.label, coll)
	}
	pointsJSON += "}"
	if _, err := tx.Exec(ctx, `INSERT INTO market_probability_snapshots (market_id, points) VALUES ($1, $2::jsonb)`, p.MarketID, pointsJSON); err != nil {
		return nil, fmt.Errorf("insert probability snapshot: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		if httpx.IsSerialization(err) || errors.Is(err, pgx.ErrTxCommitRollback) {
			return nil, err
		}
		return nil, fmt.Errorf("commit multi trade: %w", err)
	}
	var proxies []wsOptionProxy
	for _, opt := range options {
		coll := opt.collateral
		if opt.id == selected.id {
			coll = selected.collateral
		}
		proxies = append(proxies, wsOptionProxy{OptionID: opt.id.String(), Label: opt.label, Probability: int((float64(coll) / float64(total)) * 10000)})
	}
	return &executeResult{Trade: trade, UserBalance: userBalance, Options: proxies}, nil
}

func (r *Repository) GetPositions(ctx context.Context, userID uuid.UUID) ([]*Position, error) {
	rowsOptions, err := r.db.Query(ctx, `
		SELECT mo.market_id, m.question, m.status, m.outcome::text,
		       winner.id, mo.id, mo.label, op.shares
		FROM option_positions op
		JOIN market_options mo ON mo.id = op.market_option_id
		JOIN markets m ON m.id = mo.market_id
		LEFT JOIN market_options winner ON winner.market_id = m.id AND winner.is_winner = true
		WHERE op.user_id = $1 AND op.shares > 0
	`, userID)
	if err == nil {
		defer rowsOptions.Close()
		positionsByMarket := map[uuid.UUID]*Position{}
		for rowsOptions.Next() {
			var marketID, optionID uuid.UUID
			var question, status string
			var outcome *string
			var winnerID *uuid.UUID
			var label string
			var shares float64
			if err := rowsOptions.Scan(&marketID, &question, &status, &outcome, &winnerID, &optionID, &label, &shares); err != nil {
				return nil, err
			}
			pos := positionsByMarket[marketID]
			if pos == nil {
				pos = &Position{UserID: userID, MarketID: marketID, MarketQuestion: question, MarketStatus: status, MarketOutcome: outcome, WinningOptionID: winnerID}
				positionsByMarket[marketID] = pos
			}
			if label == "YES" {
				pos.YesShares += shares
			} else if label == "NO" {
				pos.NoShares += shares
			}
			pos.Holdings = append(pos.Holdings, OptionHolding{OptionID: optionID, OptionLabel: label, Shares: shares})
		}
		if len(positionsByMarket) > 0 {
			var out []*Position
			for _, pos := range positionsByMarket {
				out = append(out, pos)
			}
			return out, rowsOptions.Err()
		}
	}
	rows, err := r.db.Query(ctx, `
		SELECT p.user_id, p.market_id, m.question, m.status, m.outcome::text, p.yes_shares, p.no_shares
		FROM positions p
		JOIN markets m ON m.id = p.market_id
		WHERE p.user_id = $1 AND (p.yes_shares > 0 OR p.no_shares > 0)
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Position
	for rows.Next() {
		pos := &Position{}
		if err := rows.Scan(&pos.UserID, &pos.MarketID, &pos.MarketQuestion, &pos.MarketStatus, &pos.MarketOutcome, &pos.YesShares, &pos.NoShares); err != nil {
			return nil, err
		}
		out = append(out, pos)
	}
	return out, rows.Err()
}

func (r *Repository) GetMarketTrades(ctx context.Context, marketID uuid.UUID, limit int) ([]*Trade, error) {
	rowsNew, err := r.db.Query(ctx, `
		SELECT ot.id, ot.user_id, ot.market_id, mo.label, ot.market_option_id, ot.side, ot.shares, ot.cost, ot.probability_before, ot.probability_after, ot.created_at
		FROM option_trades ot
		JOIN market_options mo ON mo.id = ot.market_option_id
		WHERE ot.market_id = $1
		ORDER BY ot.created_at DESC LIMIT $2
	`, marketID, limit)
	if err == nil {
		defer rowsNew.Close()
		var out []*Trade
		for rowsNew.Next() {
			t := &Trade{}
			if err := rowsNew.Scan(&t.ID, &t.UserID, &t.MarketID, &t.OptionLabel, &t.OptionID, &t.Side, &t.Shares, &t.Cost, &t.YesPriceBefore, &t.YesPriceAfter, &t.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		if len(out) > 0 {
			return out, rowsNew.Err()
		}
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, user_id, market_id, side, shares, cost,
		       yes_price_before, yes_price_after, created_at
		FROM trades WHERE market_id = $1
		ORDER BY created_at DESC LIMIT $2
	`, marketID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Trade
	for rows.Next() {
		t := &Trade{}
		if err := rows.Scan(&t.ID, &t.UserID, &t.MarketID, &t.Side,
			&t.Shares, &t.Cost, &t.YesPriceBefore, &t.YesPriceAfter, &t.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Payout distributes total market collateral to winning share holders or refunds on cancellation.
func (r *Repository) Payout(ctx context.Context, marketID uuid.UUID, outcome string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var totalCollateral int64
	var payoutAt *time.Time
	var persistedOutcome *string
	var eligible bool
	if err := tx.QueryRow(ctx, `
		SELECT p.total_collateral, m.payout_at, m.outcome::text,
		       COALESCE(m.status = 'resolved' AND m.dispute_deadline <= NOW() AND NOT m.is_shadow, false)
		FROM pools p JOIN markets m ON m.id = p.market_id
		WHERE p.market_id = $1
		FOR UPDATE OF m, p
	`, marketID).Scan(&totalCollateral, &payoutAt, &persistedOutcome, &eligible); err != nil {
		return fmt.Errorf("lock market for payout: %w", err)
	}
	// Re-check settlement state after acquiring the lock. A concurrent worker or
	// dispute can change eligibility between discovery and settlement.
	if payoutAt != nil || !eligible || persistedOutcome == nil || *persistedOutcome != outcome {
		return tx.Commit(ctx)
	}

	if outcome == "cancelled" {
		if _, err := tx.Exec(ctx, `
			UPDATE users u
			SET balance = balance + refunds.amount
			FROM (
				SELECT user_id, SUM(cost)::BIGINT AS amount
				FROM trades
				WHERE market_id = $1
				GROUP BY user_id
				UNION ALL
				SELECT creator_id AS user_id, initial_liquidity AS amount
				FROM markets WHERE id = $1
			) refunds
			WHERE u.id = refunds.user_id
		`, marketID); err != nil {
			return fmt.Errorf("refund cancelled market: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE markets SET payout_at = NOW() WHERE id = $1 AND payout_at IS NULL`, marketID); err != nil {
			return fmt.Errorf("mark cancelled payout complete: %w", err)
		}
		return tx.Commit(ctx)
	}

	var winnerOptionID *uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM market_options WHERE market_id = $1 AND is_winner = true`, marketID).Scan(&winnerOptionID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read winning option: %w", err)
	}
	if winnerOptionID != nil {
		var totalWinning float64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(shares), 0) FROM option_positions WHERE market_option_id = $1`, *winnerOptionID).Scan(&totalWinning); err != nil {
			return fmt.Errorf("winner option total: %w", err)
		}
		if totalWinning == 0 {
			return tx.Commit(ctx) // no winner policy is unchanged
		}
		payoutPerShare := float64(totalCollateral) / totalWinning
		if _, err := tx.Exec(ctx, `
			UPDATE users u SET balance = balance + FLOOR(op.shares * $1)::BIGINT
			FROM option_positions op
			WHERE op.market_option_id = $2 AND op.user_id = u.id AND op.shares > 0
		`, payoutPerShare, *winnerOptionID); err != nil {
			return fmt.Errorf("option payout: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE markets SET payout_at = NOW() WHERE id = $1 AND payout_at IS NULL`, marketID); err != nil {
			return fmt.Errorf("mark payout complete: %w", err)
		}
		return tx.Commit(ctx)
	}
	col := "yes_shares"
	if outcome == string(SideNo) {
		col = "no_shares"
	}

	var totalWinning float64
	if err := tx.QueryRow(ctx, fmt.Sprintf(
		`SELECT COALESCE(SUM(%s), 0) FROM positions WHERE market_id = $1`, col,
	), marketID).Scan(&totalWinning); err != nil {
		return fmt.Errorf("winner total: %w", err)
	}
	if totalWinning == 0 {
		return tx.Commit(ctx) // no winner policy is unchanged
	}

	payoutPerShare := float64(totalCollateral) / totalWinning

	_, err = tx.Exec(ctx, fmt.Sprintf(`
		UPDATE users u
		SET balance = balance + FLOOR(p.%s * $1)::BIGINT
		FROM positions p
		WHERE p.market_id = $2 AND p.user_id = u.id AND p.%s > 0
	`, col, col), payoutPerShare, marketID)
	if err != nil {
		return fmt.Errorf("payout: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE markets SET payout_at = NOW() WHERE id = $1 AND payout_at IS NULL`, marketID); err != nil {
		return fmt.Errorf("mark payout complete: %w", err)
	}

	return tx.Commit(ctx)
}

func (r *Repository) ReadyForPayout(ctx context.Context) ([]uuid.UUID, []string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, outcome::text
		FROM markets
		WHERE status = 'resolved'
		  AND is_shadow = false
		  AND outcome IS NOT NULL
		  AND payout_at IS NULL
		  AND dispute_deadline IS NOT NULL
		  AND dispute_deadline <= NOW()
		ORDER BY resolved_at ASC
	`)
	if err != nil {
		return nil, nil, fmt.Errorf("list ready payouts: %w", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	var outcomes []string
	for rows.Next() {
		var id uuid.UUID
		var outcome string
		if err := rows.Scan(&id, &outcome); err != nil {
			return nil, nil, fmt.Errorf("scan ready payout: %w", err)
		}
		ids = append(ids, id)
		outcomes = append(outcomes, outcome)
	}
	return ids, outcomes, rows.Err()
}

func nowUTC() time.Time { return time.Now().UTC() }
