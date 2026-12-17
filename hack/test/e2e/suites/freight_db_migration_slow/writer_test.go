package freight_db_migration_slow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/x/client/generated"
)

func TestFreightWriterRecord(t *testing.T) {
	w := newFreightWriter(generated.APIClient{}, nil, "")
	require.True(t, w.record(writeCreate, nil))
	require.False(t, w.record(writeCreate, errors.New("denied")))
	// Canceled writes are not counted
	require.False(t, w.record(writeApprove, context.Canceled))

	freight := &expectedFreight{Project: "b", Name: "f1"}
	w.freight[freightKey("b", "f1")] = freight
	w.freight[freightKey("a", "f2")] = &expectedFreight{Project: "a", Name: "f2"}
	w.update(freight, func(f *expectedFreight) { f.Alias = "alias" })

	results, stats := w.results()
	require.Equal(
		t,
		[]expectedFreight{
			{Project: "a", Name: "f2"},
			{Project: "b", Name: "f1", Alias: "alias"},
		},
		results,
	)
	require.Equal(
		t,
		writeStats{
			Succeeded: 1,
			Failed:    1,
			LastError: "denied",
			Errors:    map[string]int{"denied": 1},
		},
		stats[writeCreate],
	)
	// The returned stats are a copy
	stats[writeCreate].Errors["denied"] = 5
	_, stats = w.results()
	require.Equal(t, 1, stats[writeCreate].Errors["denied"])
	require.Equal(t, writeStats{}, stats[writeApprove])
	require.Equal(t, writeStats{}, stats[writePromote])
	require.Equal(t, 1, succeeded(stats))

	w.promotions = append(w.promotions, windowPromotion{Project: "a", Name: "p1", Freight: "f2"})
	promotions := w.createdPromotions()
	require.Equal(t, []windowPromotion{{Project: "a", Name: "p1", Freight: "f2"}}, promotions)
	// The returned Promotions are a copy
	promotions[0].Name = "changed"
	require.Equal(t, "p1", w.createdPromotions()[0].Name)

	require.Equal(
		t,
		map[string]map[string]expectedFreight{
			"a": {"f2": {Project: "a", Name: "f2"}},
			"b": {"f1": {Project: "b", Name: "f1", Alias: "alias"}},
		},
		toSnapshot(results),
	)
}

func TestErrorMessage(t *testing.T) {
	testCases := []struct {
		name     string
		err      error
		expected string
	}{
		{
			name:     "plain error",
			err:      errors.New("denied"),
			expected: "denied",
		},
		{
			name:     "API error without body",
			err:      &generated.GenericOpenAPIError{},
			expected: "",
		},
		{
			name:     "long error",
			err:      errors.New(strings.Repeat("x", maxErrorLength+1)),
			expected: strings.Repeat("x", maxErrorLength) + "...",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, errorMessage(testCase.err))
		})
	}
}
