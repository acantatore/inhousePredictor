package forecast

import (
	"math"
	"time"
)

// A constant forecast of 50% has Brier loss 0.25 for either binary outcome.
// This is a neutral reference, not an independent expert or historical base rate.
const neutralBaselineBrier = 0.25

func binaryOutcome(outcome QuestionOutcome) (int, bool) {
	switch outcome {
	case OutcomeDelivered:
		return 1, true
	case OutcomeNotDelivered:
		return 0, true
	default:
		return 0, false
	}
}

func brierScore(probabilityBps, outcomeValue int) float64 {
	delta := float64(probabilityBps)/10000 - float64(outcomeValue)
	return delta * delta
}

func skillVsNeutral(brier float64) float64 {
	return 1 - brier/neutralBaselineBrier
}

func scoringCutoff(closesAt, resolvedAt time.Time) time.Time {
	if resolvedAt.Before(closesAt) {
		return resolvedAt
	}
	return closesAt
}

func coverageScore(createdAt, cutoff, firstRevisionAt time.Time) float64 {
	duration := cutoff.Sub(createdAt)
	if duration <= 0 {
		return 0
	}
	return math.Min(1, math.Max(0, float64(cutoff.Sub(firstRevisionAt))/float64(duration)))
}
