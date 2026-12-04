package trade

import (
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAllocateSettlementConservesIntegerPoints(t *testing.T) {
	first := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	second := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	third := uuid.MustParse("00000000-0000-0000-0000-000000000003")

	// Equal fractional remainders are assigned using stable identity order.
	holdings := []settlementHolding{{third, 1}, {first, 1}, {second, 1}}
	awards, err := allocateSettlement(101, holdings)
	require.NoError(t, err)
	require.Equal(t, map[uuid.UUID]int64{first: 34, second: 34, third: 33}, awards)

	// Fractional shares remain proportional, and no point is stranded.
	awards, err = allocateSettlement(11, []settlementHolding{{first, 0.5}, {second, 1.5}, {third, 3}})
	require.NoError(t, err)
	require.Equal(t, map[uuid.UUID]int64{first: 1, second: 3, third: 7}, awards)
}

func TestAllocateSettlementRejectsAmbiguousHoldings(t *testing.T) {
	_, err := allocateSettlement(100, nil)
	require.Error(t, err)

	id := uuid.New()
	_, err = allocateSettlement(100, []settlementHolding{{id, math.NaN()}})
	require.Error(t, err)
	_, err = allocateSettlement(100, []settlementHolding{{id, 1}, {id, 2}})
	require.Error(t, err)
}
