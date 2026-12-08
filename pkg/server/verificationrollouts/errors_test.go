package verificationrollouts

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/akuity/kargo/pkg/database"
	libhttp "github.com/akuity/kargo/pkg/http"
)

func TestStoreError(t *testing.T) {
	t.Parallel()
	require.True(t, apierrors.IsNotFound(storeError(database.ErrNotFound, "x")))
	require.True(t, apierrors.IsAlreadyExists(storeError(database.ErrAlreadyExists, "x")))
	require.True(t, apierrors.IsConflict(storeError(database.ErrConflict, "x")))
	var httpErr *libhttp.HTTPError
	require.ErrorAs(t, storeError(database.ErrInvalid, "x"), &httpErr)
	require.Equal(t, http.StatusUnprocessableEntity, httpErr.Code())
	require.ErrorAs(t, storeError(database.ErrNotMirrored, "x"), &httpErr)
	require.Equal(t, http.StatusServiceUnavailable, httpErr.Code())
	other := errors.New("boom")
	require.Same(t, other, storeError(other, "x"))
}
