package freightstore

import (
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
	discovered := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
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
			name: "full row",
			row: func() Freight {
				f := row()
				f.Alias = &alias
				f.ArtifactsData = `{"images":[{"repoURL":"nginx","tag":"1.0"}],` +
					`"commits":[{"repoURL":"https://git","id":"c0ffee"}]}`
				f.Metadata = []byte(`{"k":{"a":1}}`)
				f.CurrentStages = []database.FreightCurrentStageRow{{
					FreightID: id,
					StageName: "dev",
					Since:     discovered,
				}}
				f.VerifiedStages = []database.FreightVerifiedStageRow{
					{FreightID: id, StageName: "dev", VerifiedAt: discovered},
					{FreightID: id, StageName: "qa", VerifiedAt: discovered, LongestSoak: &soak},
				}
				f.ApprovedStages = []database.FreightApprovedStageRow{{
					FreightID:  id,
					StageName:  "prod",
					ApprovedAt: discovered,
				}}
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
			freight, err := ToAPI(testCase.row())
			testCase.assert(t, freight, err)
		})
	}
}

func TestFromAPI(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	created := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	discovered := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	testCases := []struct {
		name    string
		freight *kargoapi.Freight
		assert  func(*testing.T, Freight, error)
	}{
		{
			name: "bad UID",
			freight: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Name: "abc", UID: "not-a-uuid"},
			},
			assert: func(t *testing.T, _ Freight, err error) {
				require.ErrorContains(t, err, "error parsing UID")
			},
		},
		{
			name: "bare resource",
			freight: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Namespace:         "demo",
					Name:              "abc",
					CreationTimestamp: metav1.NewTime(created),
				},
				Origin: kargoapi.FreightOrigin{
					Kind: kargoapi.FreightOriginKindWarehouse,
					Name: "wh",
				},
			},
			assert: func(t *testing.T, freight Freight, err error) {
				require.NoError(t, err)
				require.Equal(t, Freight{
					FreightRow: database.FreightRow{
						ProjectName:   "demo",
						Name:          "abc",
						OriginKind:    "Warehouse",
						OriginName:    "wh",
						ArtifactsData: `{}`,
						// Without discoveredAt, the creation time stands in.
						DiscoveredAt: created,
						Metadata:     []byte(`{}`),
					},
				}, freight)
			},
		},
		{
			name: "the alias comes from the alias field, not the label",
			freight: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{kargoapi.LabelKeyAlias: "from-label"},
				},
			},
			assert: func(t *testing.T, freight Freight, err error) {
				require.NoError(t, err)
				require.Nil(t, freight.Alias)
			},
		},
		{
			name:    "alias field",
			freight: &kargoapi.Freight{Alias: "from-field"},
			assert: func(t *testing.T, freight Freight, err error) {
				require.NoError(t, err)
				require.Equal(t, "from-field", *freight.Alias)
			},
		},
		{
			name: "full resource",
			freight: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Namespace:   "demo",
					Name:        "abc",
					UID:         types.UID(id.String()),
					Labels:      map[string]string{"team": "a"},
					Annotations: map[string]string{"note": "x"},
				},
				DiscoveredAt: &metav1.Time{Time: discovered},
				Images:       []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0"}},
				Charts:       []kargoapi.Chart{{RepoURL: "oci://charts", Name: "app", Version: "1.2.3"}},
				Status: kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{
						"qa":  {Since: &metav1.Time{Time: discovered}},
						"dev": {Since: &metav1.Time{Time: discovered}},
					},
					VerifiedIn: map[string]kargoapi.VerifiedStage{
						"dev": {
							VerifiedAt:           &metav1.Time{Time: discovered},
							LongestCompletedSoak: &metav1.Duration{Duration: time.Hour},
						},
					},
					ApprovedFor: map[string]kargoapi.ApprovedStage{
						"prod": {ApprovedAt: &metav1.Time{Time: discovered}},
					},
					Metadata: map[string]apiextensionsv1.JSON{"k": {Raw: []byte(`{"a":1}`)}},
				},
			},
			assert: func(t *testing.T, freight Freight, err error) {
				require.NoError(t, err)
				require.Equal(t, id, freight.ID)
				require.Nil(t, freight.Alias)
				require.True(t, freight.DiscoveredAt.Equal(discovered))
				require.JSONEq(
					t,
					`{"images":[{"repoURL":"nginx","tag":"1.0"}],`+
						`"charts":[{"repoURL":"oci://charts","name":"app","version":"1.2.3"}]}`,
					freight.ArtifactsData,
				)
				require.JSONEq(t, `{"k":{"a":1}}`, string(freight.Metadata))
				require.Equal(t, []database.FreightCurrentStageRow{
					{FreightID: id, ProjectName: "demo", StageName: "dev", Since: discovered},
					{FreightID: id, ProjectName: "demo", StageName: "qa", Since: discovered},
				}, freight.CurrentStages)
				soak := time.Hour
				require.Equal(t, []database.FreightVerifiedStageRow{{
					FreightID:   id,
					ProjectName: "demo",
					StageName:   "dev",
					VerifiedAt:  discovered,
					LongestSoak: &soak,
				}}, freight.VerifiedStages)
				require.Equal(t, []database.FreightApprovedStageRow{{
					FreightID:   id,
					ProjectName: "demo",
					StageName:   "prod",
					ApprovedAt:  discovered,
				}}, freight.ApprovedStages)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			freight, err := FromAPI(testCase.freight)
			testCase.assert(t, freight, err)
		})
	}
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	discovered := metav1.NewTime(time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
	original := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "demo",
			Name:      "abc",
			UID:       types.UID(uuid.NewString()),
		},
		Alias:        "happy-cat",
		DiscoveredAt: &discovered,
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "wh",
		},
		Commits:   []kargoapi.GitCommit{{RepoURL: "https://git", ID: "c0ffee", Branch: "main"}},
		Images:    []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0", Digest: "sha256:abc"}},
		Charts:    []kargoapi.Chart{{RepoURL: "oci://charts", Name: "app", Version: "1.2.3"}},
		Artifacts: []kargoapi.ArtifactReference{{ArtifactType: "blob", SubscriptionName: "s", Version: "v1"}},
		Status: kargoapi.FreightStatus{
			CurrentlyIn: map[string]kargoapi.CurrentStage{"dev": {Since: &discovered}},
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"dev": {
					VerifiedAt:           &discovered,
					LongestCompletedSoak: &metav1.Duration{Duration: time.Minute},
				},
			},
			ApprovedFor: map[string]kargoapi.ApprovedStage{"prod": {ApprovedAt: &discovered}},
			Metadata:    map[string]apiextensionsv1.JSON{"k": {Raw: []byte(`"v"`)}},
		},
	}
	stored, err := FromAPI(original)
	require.NoError(t, err)
	restored, err := ToAPI(stored)
	require.NoError(t, err)
	require.Equal(t, original, restored)
}
