package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerificationRollout_GetStatus(t *testing.T) {
	t.Parallel()
	rollout := &VerificationRollout{
		Status: VerificationRolloutStatus{Phase: VerificationPhaseRunning},
	}
	status := rollout.GetStatus()
	require.Same(t, &rollout.Status, status)
	require.Equal(t, VerificationPhaseRunning, status.Phase)
}
