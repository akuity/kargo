package utils

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
)

func TestNormalizeMigratedFreight(t *testing.T) {
	now := metav1.Now()
	freight := kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "project",
			Name:              "freight",
			CreationTimestamp: now,
			UID:               types.UID("uid"),
			ResourceVersion:   "1",
			Generation:        2,
			Labels:            map[string]string{"kargo.akuity.io/alias": "alias"},
			Annotations:       map[string]string{"a": "b"},
			Finalizers:        []string{kargoapi.FinalizerName},
			DeletionTimestamp: &now,
		},
		Alias:        "alias",
		Origin:       kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "gits"},
		Commits:      []kargoapi.GitCommit{{RepoURL: "https://example.com/repo.git", ID: "abc"}},
		DiscoveredAt: &now,
		Status: kargoapi.FreightStatus{
			ApprovedFor: map[string]kargoapi.ApprovedStage{"prod": {}},
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"test": {LongestCompletedSoak: &metav1.Duration{Duration: 1234567891}},
				"prod": {},
			},
		},
	}
	expectedStatus := freight.Status
	expectedStatus.VerifiedIn = map[string]kargoapi.VerifiedStage{
		"test": {LongestCompletedSoak: &metav1.Duration{Duration: 1234567000}},
		"prod": {},
	}
	require.Equal(
		t,
		kargoapi.Freight{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:         "project",
				Name:              "freight",
				CreationTimestamp: now,
			},
			Alias:        freight.Alias,
			Origin:       freight.Origin,
			Commits:      freight.Commits,
			DiscoveredAt: &now,
			Status:       expectedStatus,
		},
		NormalizeMigratedFreight(freight),
	)
	// The Freight is not modified
	require.Equal(
		t,
		1234567891*time.Nanosecond,
		freight.Status.VerifiedIn["test"].LongestCompletedSoak.Duration,
	)
}

func TestNormalizeMigratedFreightWithoutDiscoveredAt(t *testing.T) {
	created := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	freight := kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Name: "freight", CreationTimestamp: created},
	}
	normalized := NormalizeMigratedFreight(freight)
	require.Equal(t, &created, normalized.DiscoveredAt)
	require.Nil(t, freight.DiscoveredAt)
}

func TestDumpFreight(t *testing.T) {
	dir := t.TempDir()
	// Without a Kargo API client nothing can be queried
	err := DumpFreight("a", "b")(context.Background(), nil, dir)
	require.ErrorContains(t, err, `error querying Freight in project "a": no Kargo API client`)
	require.ErrorContains(t, err, `error querying Freight in project "b": no Kargo API client`)
	require.NoDirExists(t, filepath.Join(dir, "a"))
}

func TestDumpJSON(t *testing.T) {
	snapshot := FreightSnapshot{
		"project": {"freight": {ObjectMeta: metav1.ObjectMeta{Name: "freight"}}},
	}
	t.Run("no temp dir", func(t *testing.T) {
		DumpJSON(context.Background(), t, "snapshot.json", snapshot)
	})
	t.Run("temp dir", func(t *testing.T) {
		dir := t.TempDir()
		ctx := context.WithValue(context.Background(), envfuncs.TmpDirKey, dir)
		DumpJSON(ctx, t, "snapshot.json", snapshot)
		data, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
		require.NoError(t, err)
		written := FreightSnapshot{}
		require.NoError(t, json.Unmarshal(data, &written))
		require.Equal(t, "freight", written["project"]["freight"].Name)
	})
}

func TestRandomCommitID(t *testing.T) {
	id, err := randomCommitID()
	require.NoError(t, err)
	require.Len(t, id, 40)
	other, err := randomCommitID()
	require.NoError(t, err)
	require.NotEqual(t, id, other)
}
