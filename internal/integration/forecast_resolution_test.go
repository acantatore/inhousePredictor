package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/naranjax/inhousepredictor/internal/forecast"
	"github.com/naranjax/inhousepredictor/internal/market"
	"github.com/naranjax/inhousepredictor/internal/testutil"
)

func TestForecastResolutionSynchronizesLinkedMarketAndIsIdempotent(t *testing.T) {
	pool, cleanup := testutil.StartPostgres(t)
	defer cleanup()
	ctx := context.Background()

	ownerID := createUser(t, pool, "owner@example.com", false)
	resolverID := createUser(t, pool, "resolver@example.com", false)
	svc := forecast.NewService(forecast.NewRepository(pool), market.NewRepository(pool), nil)
	q, err := svc.CreateQuestion(ctx, forecast.CreateQuestionParams{
		Title: "Will this milestone be delivered?",
		Description: "Resolution transaction test",
		Program: "forecast",
		OwnerID: ownerID,
		ResolverID: resolverID,
		ResolutionRule: "A signed-off milestone meets the definition of done.",
		ClosesAt: time.Now().Add(time.Hour),
		ResolvesAt: time.Now().Add(2*time.Hour),
	})
	require.NoError(t, err)
	require.NotNil(t, q.LinkedMarketID)
	_, err = svc.SubmitForecast(ctx, forecast.SubmitForecastParams{QuestionID: q.ID, UserID: ownerID, ProbabilityBps: 8000, Rationale: "Milestone on track."})
	require.NoError(t, err)

	const evidence = "https://example.com/evidence"
	resolved, err := svc.ResolveQuestion(ctx, q.ID, resolverID, forecast.OutcomeDelivered, evidence)
	require.NoError(t, err)
	require.Equal(t, forecast.QuestionStatusResolved, resolved.Status)
	require.Len(t, resolved.Scores, 1)
	require.InDelta(t, 0.04, resolved.Scores[0].BrierScore, 1e-9)
	require.InDelta(t, 0.25, resolved.Scores[0].NeutralBaselineBrier, 1e-9)
	require.InDelta(t, 0.84, resolved.Scores[0].SkillVsNeutral, 1e-9)

	var status, outcome, storedEvidence string
	var resolvedAt time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT status::text, outcome::text, evidence_url, resolved_at FROM markets WHERE id = $1`, *q.LinkedMarketID).Scan(&status, &outcome, &storedEvidence, &resolvedAt))
	require.Equal(t, "resolved", status)
	require.Equal(t, "yes", outcome)
	require.Equal(t, evidence, storedEvidence)
	require.NotNil(t, resolved.ResolvedAt)
	require.True(t, resolvedAt.Equal(*resolved.ResolvedAt))

	retried, err := svc.ResolveQuestion(ctx, q.ID, resolverID, forecast.OutcomeDelivered, evidence)
	require.NoError(t, err)
	require.Len(t, retried.Scores, 1)
	require.True(t, retried.ResolvedAt.Equal(*resolved.ResolvedAt))
	_, err = svc.ResolveQuestion(ctx, q.ID, resolverID, forecast.OutcomeNotDelivered, evidence)
	require.Error(t, err)
	_, err = svc.ResolveQuestion(ctx, q.ID, ownerID, forecast.OutcomeDelivered, evidence)
	require.Error(t, err)
}

func TestForecastResolutionRollsBackOnInconsistentLinkedMarket(t *testing.T) {
	pool, cleanup := testutil.StartPostgres(t)
	defer cleanup()
	ctx := context.Background()
	ownerID := createUser(t, pool, "owner@example.com", false)
	resolverID := createUser(t, pool, "resolver@example.com", false)
	svc := forecast.NewService(forecast.NewRepository(pool), market.NewRepository(pool), nil)
	q, err := svc.CreateQuestion(ctx, forecast.CreateQuestionParams{
		Title: "Will the milestone be delivered?",
		Description: "Resolution consistency test",
		Program: "forecast",
		OwnerID: ownerID, ResolverID: resolverID,
		ResolutionRule: "Milestone accepted.",
		ClosesAt: time.Now().Add(time.Hour), ResolvesAt: time.Now().Add(2*time.Hour),
	})
	require.NoError(t, err)
	require.NotNil(t, q.LinkedMarketID)
	_, err = svc.SubmitForecast(ctx, forecast.SubmitForecastParams{QuestionID: q.ID, UserID: ownerID, ProbabilityBps: 7500, Rationale: "Progress confirmed."})
	require.NoError(t, err)

	// A deliberately inconsistent fixture must not allow forecast resolution
	// to modify a non-shadow market or partially commit its score/snapshot.
	_, err = pool.Exec(ctx, `UPDATE markets SET is_shadow = false WHERE id = $1`, *q.LinkedMarketID)
	require.NoError(t, err)
	_, err = svc.ResolveQuestion(ctx, q.ID, resolverID, forecast.OutcomeDelivered, "https://example.com/evidence")
	require.Error(t, err)
	after, err := svc.GetQuestion(ctx, q.ID)
	require.NoError(t, err)
	require.Equal(t, forecast.QuestionStatusOpen, after.Status)
	require.Nil(t, after.Outcome)
	require.Empty(t, after.Scores)
	var snapshots int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM forecast_snapshots WHERE forecast_question_id = $1`, q.ID).Scan(&snapshots))
	require.Zero(t, snapshots)
	var status string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status::text FROM markets WHERE id = $1`, *q.LinkedMarketID).Scan(&status))
	require.Equal(t, "open", status)

	// Repair test fixture, then prove cancellation succeeds without binary scoring.
	_, err = pool.Exec(ctx, `UPDATE markets SET is_shadow = true WHERE id = $1`, *q.LinkedMarketID)
	require.NoError(t, err)
	cancelled, err := svc.ResolveQuestion(ctx, q.ID, resolverID, forecast.OutcomeCancelled, "https://example.com/cancelled")
	require.NoError(t, err)
	require.Equal(t, forecast.QuestionStatusCancelled, cancelled.Status)
	require.Empty(t, cancelled.Scores)
	var outcome string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status::text, outcome::text FROM markets WHERE id = $1`, *q.LinkedMarketID).Scan(&status, &outcome))
	require.Equal(t, "cancelled", status)
	require.Equal(t, "cancelled", outcome)
	var scoreCount int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM forecast_score_records WHERE forecast_question_id = $1`, q.ID).Scan(&scoreCount))
	require.Zero(t, scoreCount)
}

func TestForecastProgramRiskEmptyList(t *testing.T) {
	pool, cleanup := testutil.StartPostgres(t)
	defer cleanup()
	repo := forecast.NewRepository(pool)
	ctx := context.Background()
	questions, err := repo.ListQuestions(ctx, "empty", "")
	require.NoError(t, err)
	require.NotNil(t, questions)
	require.Empty(t, questions)
	view, err := repo.ProgramRiskView(ctx, "empty")
	require.NoError(t, err)
	require.NotNil(t, view.Questions)
	require.Empty(t, view.Questions)
}
