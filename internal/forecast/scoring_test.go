package forecast

import (
	"math"
	"testing"
	"time"
)

func TestBrierAndNeutralSkill(t *testing.T) {
	tests := []struct {
		name string
		p, y int
		brier, skill float64
	}{
		{"perfect delivery", 10000, 1, 0, 1},
		{"perfect failure", 0, 0, 0, 1},
		{"neutral delivery", 5000, 1, .25, 0},
		{"neutral failure", 5000, 0, .25, 0},
		{"confident wrong", 10000, 0, 1, -3},
		{"80 percent correct", 8000, 1, .04, .84},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := brierScore(tt.p, tt.y)
			if math.Abs(got-tt.brier) > 1e-9 {
				t.Errorf("Brier = %v, want %v", got, tt.brier)
			}
			if skill := skillVsNeutral(got); math.Abs(skill-tt.skill) > 1e-9 {
				t.Errorf("skill = %v, want %v", skill, tt.skill)
			}
		})
	}
}

func TestBinaryOutcome(t *testing.T) {
	for _, tt := range []struct{outcome QuestionOutcome; value int; ok bool}{
		{OutcomeDelivered, 1, true},
		{OutcomeNotDelivered, 0, true},
		{OutcomeCancelled, 0, false},
		{"unknown", 0, false},
	} {
		value, ok := binaryOutcome(tt.outcome)
		if value != tt.value || ok != tt.ok {
			t.Errorf("%s = (%d,%t), want (%d,%t)", tt.outcome, value, ok, tt.value, tt.ok)
		}
	}
}

func TestScoringCutoffAndCoverage(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	close := start.Add(24*time.Hour)
	early := start.Add(12*time.Hour)
	late := start.Add(48*time.Hour)
	if !scoringCutoff(close, early).Equal(early) || !scoringCutoff(close, late).Equal(close) {
		t.Fatal("scoring cutoff must be the earlier of close and resolution")
	}
	for _, tt := range []struct{ first time.Time; want float64 }{
		{start.Add(-time.Hour), 1},
		{start, 1},
		{start.Add(6*time.Hour), .5},
		{early, 0},
		{late, 0},
	} {
		if got := coverageScore(start, early, tt.first); got != tt.want {
			t.Errorf("coverage at %v = %v, want %v", tt.first, got, tt.want)
		}
	}
	if coverageScore(start, start, start) != 0 {
		t.Fatal("a zero-duration period cannot imply full coverage")
	}
}
