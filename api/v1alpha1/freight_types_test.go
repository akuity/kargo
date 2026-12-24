package v1alpha1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGitCommitDeepEquals(t *testing.T) {
	testCases := []struct {
		name           string
		a              *GitCommit
		b              *GitCommit
		expectedResult bool
	}{
		{
			name:           "a and b both nil",
			expectedResult: true,
		},
		{
			name:           "only a is nil",
			b:              &GitCommit{},
			expectedResult: false,
		},
		{
			name:           "only b is nil",
			a:              &GitCommit{},
			expectedResult: false,
		},
		{
			name: "repoURLs differ",
			a: &GitCommit{
				RepoURL: "foo",
			},
			b: &GitCommit{
				RepoURL: "bar",
			},
			expectedResult: false,
		},
		{
			name: "commit IDs differ",
			a: &GitCommit{
				RepoURL: "fake-url",
				ID:      "foo",
			},
			b: &GitCommit{
				RepoURL: "fake-url",
				ID:      "bar",
			},
			expectedResult: false,
		},
		{
			name: "branch names differ",
			a: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Branch:  "foo",
			},
			b: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Branch:  "bar",
			},
			expectedResult: false,
		},
		{
			name: "tags differ",
			a: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Tag:     "foo",
			},
			b: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Tag:     "bar",
			},
			expectedResult: false,
		},
		{
			name: "messages differ",
			a: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Message: "foo",
			},
			b: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Message: "bar",
			},
			expectedResult: false,
		},
		{
			name: "authors differ",
			a: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Author:  "foo",
			},
			b: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
				Author:  "bar",
			},
			expectedResult: false,
		},
		{
			name: "committers differ",
			a: &GitCommit{
				RepoURL:   "fake-url",
				ID:        "fake-commit-id",
				Committer: "foo",
			},
			b: &GitCommit{
				RepoURL:   "fake-url",
				ID:        "fake-commit-id",
				Committer: "bar",
			},
			expectedResult: false,
		},
		{
			name: "perfect match",
			a: &GitCommit{
				RepoURL:   "fake-url",
				ID:        "fake-commit-id",
				Branch:    "fake-branch",
				Tag:       "fake-tag",
				Message:   "fake-message",
				Author:    "fake-author",
				Committer: "fake-committer",
			},
			b: &GitCommit{
				RepoURL:   "fake-url",
				ID:        "fake-commit-id",
				Branch:    "fake-branch",
				Tag:       "fake-tag",
				Message:   "fake-message",
				Author:    "fake-author",
				Committer: "fake-committer",
			},
			expectedResult: true,
		},
		{
			name: "subscription names differ",
			a: &GitCommit{
				RepoURL:          "fake-url",
				ID:               "fake-commit-id",
				SubscriptionName: "sub-a",
			},
			b: &GitCommit{
				RepoURL:          "fake-url",
				ID:               "fake-commit-id",
				SubscriptionName: "sub-b",
			},
			expectedResult: false,
		},
		{
			name: "perfect match with subscription name",
			a: &GitCommit{
				RepoURL:          "fake-url",
				ID:               "fake-commit-id",
				SubscriptionName: "my-sub",
			},
			b: &GitCommit{
				RepoURL:          "fake-url",
				ID:               "fake-commit-id",
				SubscriptionName: "my-sub",
			},
			expectedResult: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.a.DeepEquals(testCase.b))
			require.Equal(t, testCase.expectedResult, testCase.b.DeepEquals(testCase.a))
		})
	}
}

func TestGitCommitEquals(t *testing.T) {
	testCases := []struct {
		name           string
		lhs            *GitCommit
		rhs            *GitCommit
		expectedResult bool
	}{
		{
			name:           "lhs and rhs both nil",
			expectedResult: true,
		},
		{
			name:           "only lhs is nil",
			rhs:            &GitCommit{},
			expectedResult: false,
		},
		{
			name:           "only rhs is nil",
			lhs:            &GitCommit{},
			expectedResult: false,
		},
		{
			name: "repoUrls differ",
			lhs: &GitCommit{
				RepoURL: "foo",
				ID:      "fake-commit-id",
			},
			rhs: &GitCommit{
				RepoURL: "bar",
				ID:      "fake-commit-id",
			},
			expectedResult: false,
		},
		{
			name: "commit IDs differ",
			lhs: &GitCommit{
				RepoURL: "fake-url",
				ID:      "foo",
			},
			rhs: &GitCommit{
				RepoURL: "fake-url",
				ID:      "bar",
			},
			expectedResult: false,
		},
		{
			name: "perfect match",
			lhs: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
			},
			rhs: &GitCommit{
				RepoURL: "fake-url",
				ID:      "fake-commit-id",
			},
			expectedResult: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.expectedResult,
				testCase.lhs.Equals(testCase.rhs),
			)
		})
	}
}

func TestFreight_IsCurrentlyIn(t *testing.T) {
	const testStage = "fake-stage"
	freight := &Freight{}
	require.False(t, freight.IsCurrentlyIn(testStage))
	freight.Status.CurrentlyIn = map[string]CurrentStage{testStage: {}}
	require.True(t, freight.IsCurrentlyIn(testStage))
}

func TestFreight_IsVerifiedIn(t *testing.T) {
	const testStage = "fake-stage"
	freight := &Freight{}
	require.False(t, freight.IsVerifiedIn(testStage))
	freight.Status.VerifiedIn = map[string]VerifiedStage{testStage: {}}
	require.True(t, freight.IsVerifiedIn(testStage))
}

func TestFreight_IsApprovedFor(t *testing.T) {
	const testStage = "fake-stage"
	freight := &Freight{}
	require.False(t, freight.IsApprovedFor(testStage))
	freight.Status.ApprovedFor = map[string]ApprovedStage{testStage: {}}
	require.True(t, freight.IsApprovedFor(testStage))
}

func TestFreight_GetLongestSoak(t *testing.T) {
	testStage := "fake-stage"
	testCases := []struct {
		name       string
		status     FreightStatus
		assertions func(t *testing.T, status FreightStatus, longestSoak time.Duration)
	}{
		{
			name: "Freight is not currently in the Stage and was never verified there",
			assertions: func(t *testing.T, _ FreightStatus, longestSoak time.Duration) {
				require.Zero(t, longestSoak)
			},
		},
		{
			name: "Freight is not currently in the Stage but was verified there",
			status: FreightStatus{
				VerifiedIn: map[string]VerifiedStage{
					testStage: {LongestCompletedSoak: &metav1.Duration{Duration: time.Hour}},
				},
			},
			assertions: func(t *testing.T, _ FreightStatus, longestSoak time.Duration) {
				require.Equal(t, time.Hour, longestSoak)
			},
		},
		{
			name: "Freight is currently in the Stage but was never verified there",
			status: FreightStatus{
				CurrentlyIn: map[string]CurrentStage{
					testStage: {Since: &metav1.Time{Time: time.Now().Add(-time.Hour)}},
				},
			},
			assertions: func(t *testing.T, _ FreightStatus, longestSoak time.Duration) {
				require.Zero(t, longestSoak)
			},
		},
		{
			name: "Freight is currently in the Stage and has been verified there; current soak is longer",
			status: FreightStatus{
				CurrentlyIn: map[string]CurrentStage{
					testStage: {Since: &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}},
				},
				VerifiedIn: map[string]VerifiedStage{
					testStage: {LongestCompletedSoak: &metav1.Duration{Duration: time.Hour}},
				},
			},
			assertions: func(t *testing.T, _ FreightStatus, longestSoak time.Duration) {
				// Expect these to be equal within a second. TODO(krancour): There's probably a
				// more elegant way to do this, but I consider good enough.
				require.GreaterOrEqual(t, longestSoak, 2*time.Hour)
				require.LessOrEqual(t, longestSoak, 2*time.Hour+time.Second)
			},
		},
		{
			name: "Freight is currently in the Stage and has been verified there; a previous soak was longer",
			status: FreightStatus{
				CurrentlyIn: map[string]CurrentStage{
					testStage: {Since: &metav1.Time{Time: time.Now().Add(-time.Hour)}},
				},
				VerifiedIn: map[string]VerifiedStage{
					testStage: {LongestCompletedSoak: &metav1.Duration{Duration: 2 * time.Hour}},
				},
			},
			assertions: func(t *testing.T, _ FreightStatus, longestSoak time.Duration) {
				// Expect these to be equal within a second. TODO(krancour): There's probably a
				// more elegant way to do this, but I consider good enough.
				require.GreaterOrEqual(t, longestSoak, 2*time.Hour)
				require.LessOrEqual(t, longestSoak, 2*time.Hour+time.Second)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			freight := &Freight{
				Status: testCase.status,
			}
			testCase.assertions(t, freight.Status, freight.GetLongestSoak(testStage))
		})
	}
}

func TestFreightStatus_GetMetadata(t *testing.T) {
	status := FreightStatus{
		Metadata: map[string]apiextensionsv1.JSON{
			"string-key": {Raw: []byte(`"test-value"`)},
			"int-key":    {Raw: []byte(`42`)},
			"bool-key":   {Raw: []byte(`true`)},
			"slice-key":  {Raw: []byte(`[1,2,3]`)},
			"struct-key": {Raw: []byte(`{"name":"test-user","age":30,"active":true}`)},
		},
	}

	t.Run("get string value", func(t *testing.T) {
		var value string
		found, err := status.GetMetadata("string-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-value", value)
	})

	t.Run("get int value", func(t *testing.T) {
		var value int
		found, err := status.GetMetadata("int-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, 42, value)
	})

	t.Run("get bool value", func(t *testing.T) {
		var value bool
		found, err := status.GetMetadata("bool-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, true, value)
	})

	t.Run("get slice value", func(t *testing.T) {
		var value []int
		found, err := status.GetMetadata("slice-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, []int{1, 2, 3}, value)
	})

	t.Run("get struct value", func(t *testing.T) {
		var value struct {
			Name   string `json:"name"`
			Age    int    `json:"age"`
			Active bool   `json:"active"`
		}
		found, err := status.GetMetadata("struct-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-user", value.Name)
		require.Equal(t, 30, value.Age)
		require.Equal(t, true, value.Active)
	})

	t.Run("get any value -- string", func(t *testing.T) {
		var value any
		found, err := status.GetMetadata("string-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-value", value)
	})

	t.Run("get any value -- map", func(t *testing.T) {
		var value any
		found, err := status.GetMetadata("struct-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(
			t,
			map[string]any{
				"name":   "test-user",
				"age":    float64(30),
				"active": true,
			},
			value,
		)
	})

	t.Run("key not found", func(t *testing.T) {
		var value string
		found, err := status.GetMetadata("nonexistent-key", &value)
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("nil target", func(t *testing.T) {
		found, err := status.GetMetadata("string-key", nil)
		require.Error(t, err)
		require.False(t, found)
	})

	t.Run("wrong target type", func(t *testing.T) {
		var value int
		found, err := status.GetMetadata("string-key", &value)
		require.Error(t, err)
		require.False(t, found)
	})
}
