package utils

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPromotionNameFromBody(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name     string
		body     string
		expected string
	}{
		{
			name:     "promotion",
			body:     `{"metadata":{"name":"test.abc"},"spec":{"stage":"test"}}`,
			expected: "test.abc",
		},
		{
			name:     "wrapped promotion",
			body:     `{"promotion":{"metadata":{"name":"test.abc"},"spec":{"stage":"test"}}}`,
			expected: "test.abc",
		},
		{
			name: "no name",
			body: `{"promotion":{"spec":{"stage":"test"}}}`,
		},
		{
			name: "not JSON",
			body: `not json`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, promotionNameFromBody([]byte(testCase.body)))
		})
	}
}
