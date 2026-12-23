package freightstore

import (
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

func TestToAPI(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	created := time.Date(2019, 1, 2, 3, 4, 5, 0, time.UTC)
	discovered := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	updated := time.Date(2021, 1, 2, 3, 4, 5, 0, time.UTC)
	deleted := time.Date(2022, 1, 2, 3, 4, 5, 0, time.UTC)
	alias := "happy-cat"
	soak := time.Hour
	row := func() Freight {
		return Freight{
			FreightRow: database.FreightRow{
				ID:            id,
				ProjectName:   "demo",
				Name:          "abc",
				OriginKind:    "Warehouse",
				OriginName:    "wh",
				ArtifactsData: `{}`,
				DiscoveredAt:  discovered,
				Metadata:      []byte(`{}`),
			},
		}
	}
	testCases := []struct {
		name   string
		row    func() Freight
		assert func(*testing.T, *kargoapi.Freight, error)
	}{
		{
			name: "bad artifacts",
			row: func() Freight {
				f := row()
				f.ArtifactsData = `[`
				return f
			},
			assert: func(t *testing.T, _ *kargoapi.Freight, err error) {
				require.ErrorContains(t, err, "error decoding artifacts")
			},
		},
		{
			name: "bad metadata",
			row: func() Freight {
				f := row()
				f.Metadata = []byte(`[]`)
				return f
			},
			assert: func(t *testing.T, _ *kargoapi.Freight, err error) {
				require.ErrorContains(t, err, "error decoding metadata")
			},
		},
		{
			name: "bare row",
			row:  row,
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.NoError(t, err)
				require.Equal(t, &kargoapi.Freight{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "demo",
						Name:      "abc",
						UID:       types.UID(id.String()),
					},
					DiscoveredAt: &metav1.Time{Time: discovered},
					Origin: kargoapi.FreightOrigin{
						Kind: kargoapi.FreightOriginKindWarehouse,
						Name: "wh",
					},
				}, freight)
			},
		},
		{
			name: "timestamps",
			row: func() Freight {
				f := row()
				f.CreatedAt = created
				f.UpdatedAt = updated
				f.DeletedAt = &deleted
				return f
			},
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.NoError(t, err)

				resourceVersion := strconv.FormatInt(updated.UTC().UnixMicro(), 10)
				require.Equal(t, &kargoapi.Freight{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:         "demo",
						Name:              "abc",
						UID:               types.UID(id.String()),
						CreationTimestamp: metav1.Time{Time: created},
						DeletionTimestamp: &metav1.Time{Time: deleted},
						ResourceVersion:   resourceVersion,
					},
					DiscoveredAt: &metav1.Time{Time: discovered},
					Origin: kargoapi.FreightOrigin{
						Kind: kargoapi.FreightOriginKindWarehouse,
						Name: "wh",
					},
				}, freight)
			},
		},
		{
			name: "full row",
			row: func() Freight {
				f := row()
				f.Alias = &alias
				f.ArtifactsData = `{"images":[{"repoURL":"nginx","tag":"1.0"}],` +
					`"commits":[{"repoURL":"https://git","id":"c0ffee"}]}`
				f.Metadata = []byte(`{"k":{"a":1}}`)
				f.FreightStages = []database.FreightStageRow{{
					FreightID:    id,
					StageName:    "dev",
					CurrentSince: &discovered,
					VerifiedAt:   &discovered,
				},
					{FreightID: id, StageName: "qa", VerifiedAt: &discovered, LongestSoak: soak},
					{
						FreightID:  id,
						StageName:  "prod",
						ApprovedAt: &discovered,
					},
				}
				return f
			},
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.NoError(t, err)
				require.Nil(t, freight.Labels)
				require.Nil(t, freight.Annotations)
				require.Equal(t, alias, freight.Alias)
				require.Equal(t, []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0"}}, freight.Images)
				require.Equal(t, []kargoapi.GitCommit{{RepoURL: "https://git", ID: "c0ffee"}}, freight.Commits)
				require.Nil(t, freight.Charts)
				require.Nil(t, freight.Artifacts)
				require.Equal(t, kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{
						"dev": {Since: &metav1.Time{Time: discovered}},
					},
					VerifiedIn: map[string]kargoapi.VerifiedStage{
						"dev": {VerifiedAt: &metav1.Time{Time: discovered}},
						"qa": {
							VerifiedAt:           &metav1.Time{Time: discovered},
							LongestCompletedSoak: &metav1.Duration{Duration: soak},
						},
					},
					ApprovedFor: map[string]kargoapi.ApprovedStage{
						"prod": {ApprovedAt: &metav1.Time{Time: discovered}},
					},
					Metadata: map[string]apiextensionsv1.JSON{"k": {Raw: []byte(`{"a":1}`)}},
				}, freight.Status)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			freight, err := toAPI(testCase.row())
			testCase.assert(t, freight, err)
		})
	}
}
