package utils

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/x/client/generated"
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

func TestCreatedPromotionName(t *testing.T) {
	t.Parallel()
	// GenericOpenAPIError can't be built outside its package: the parsing of
	// its body is covered by TestPromotionNameFromBody
	require.Empty(t, CreatedPromotionName(http.StatusCreated, nil))
	require.Empty(t, CreatedPromotionName(http.StatusCreated, errors.New("error")))
	require.Empty(t, CreatedPromotionName(http.StatusBadRequest, &generated.GenericOpenAPIError{}))
}
