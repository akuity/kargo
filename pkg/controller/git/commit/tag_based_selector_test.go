package commit

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
)

func Test_tagBasedSelector_ListRefs(t *testing.T) {
	makeRefs := func(n int) []git.RemoteRef {
		refs := make([]git.RemoteRef, n)
		for i := range refs {
			refs[i] = git.RemoteRef{
				Name: tagPrefix + "v0." + strconv.Itoa(i),
				ID:   strconv.Itoa(i),
			}
		}
		return refs
	}
	testCases := []struct {
		name       string
		selector   *tagBasedSelector
		lsRemoteFn func(
			ctx context.Context,
			repoURL string,
			clientOpts *git.ClientOptions,
			patterns ...string,
		) ([]git.RemoteRef, error)
		assertions func(*testing.T, *kargoapi.GitDiscoveryRefs, error)
	}{
		{
			name: "error listing refs",
			lsRemoteFn: func(
				context.Context,
				string,
				*git.ClientOptions,
				...string,
			) ([]git.RemoteRef, error) {
				return nil, errors.New("something went wrong")
			},
			assertions: func(t *testing.T, refs *kargoapi.GitDiscoveryRefs, err error) {
				require.ErrorContains(t, err, "something went wrong")
				require.Nil(t, refs)
			},
		},
		{
			name: "filters by name and sorts",
			selector: &tagBasedSelector{
				allowTagsRegexes: []*regexp.Regexp{regexp.MustCompile(`^v1\.`)},
			},
			lsRemoteFn: func(
				_ context.Context,
				_ string,
				_ *git.ClientOptions,
				patterns ...string,
			) ([]git.RemoteRef, error) {
				require.Equal(t, []string{tagPrefix + "*"}, patterns)
				return []git.RemoteRef{
					{Name: tagPrefix + "v1.2.0", ID: "b"},
					{Name: tagPrefix + "v0.9.0", ID: "z"}, // filtered out
					{Name: tagPrefix + "v1.1.0", ID: "a"},
				}, nil
			},
			assertions: func(t *testing.T, refs *kargoapi.GitDiscoveryRefs, err error) {
				require.NoError(t, err)
				require.Equal(t, &kargoapi.GitDiscoveryRefs{
					Tags: []kargoapi.DiscoveredRef{
						{Name: "v1.1.0", ID: "a"},
						{Name: "v1.2.0", ID: "b"},
					},
				}, refs)
			},
		},
		{
			name:     "tag count over cap suppresses observation",
			selector: &tagBasedSelector{},
			lsRemoteFn: func(
				context.Context,
				string,
				*git.ClientOptions,
				...string,
			) ([]git.RemoteRef, error) {
				return makeRefs(maxObservedTags + 1), nil
			},
			assertions: func(t *testing.T, refs *kargoapi.GitDiscoveryRefs, err error) {
				require.NoError(t, err)
				require.Nil(t, refs)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s := testCase.selector
			if s == nil {
				s = &tagBasedSelector{}
			}
			s.baseSelector = &baseSelector{lsRemoteFn: testCase.lsRemoteFn}
			refs, err := s.ListRefs(t.Context())
			testCase.assertions(t, refs, err)
		})
	}
}

func TestNewTagBasedSelector(t *testing.T) {
	testCases := []struct {
		name       string
		sub        kargoapi.GitSubscription
		assertions func(*testing.T, *tagBasedSelector, error)
	}{
		{
			name: "error building base selector",
			sub: kargoapi.GitSubscription{
				ExpressionFilter: "(1 + 2", // This will force an error
			}, // No RepoURL
			assertions: func(t *testing.T, _ *tagBasedSelector, err error) {
				require.ErrorContains(t, err, "error building base selector")
			},
		},
		{
			name: "error compiling AllowTagsRegexes",
			sub: kargoapi.GitSubscription{
				RepoURL:          "https://github.com/example/repo.git",
				AllowTagsRegexes: []string{"["}, // Invalid regex
			},
			assertions: func(t *testing.T, _ *tagBasedSelector, err error) {
				require.ErrorContains(t, err, "error compiling regular expression")
			},
		},
		{
			name: "error compiling IgnoreTagsRegexes",
			sub: kargoapi.GitSubscription{
				RepoURL:           "https://github.com/example/repo.git",
				IgnoreTagsRegexes: []string{"["}, // Invalid regex
			},
			assertions: func(t *testing.T, _ *tagBasedSelector, err error) {
				require.ErrorContains(t, err, "error compiling regular expression")
			},
		},
		{
			name: "success",
			sub: kargoapi.GitSubscription{
				RepoURL:           "https://github.com/foo/bar",
				AllowTagsRegexes:  []string{`^v2\.`},
				IgnoreTagsRegexes: []string{`^v1\.0\..*`},
			},
			assertions: func(t *testing.T, s *tagBasedSelector, err error) {
				require.NoError(t, err)
				require.NotNil(t, s.baseSelector)
				require.Len(t, s.allowTagsRegexes, 1)
				require.Equal(t, `^v2\.`, s.allowTagsRegexes[0].String())
				require.Len(t, s.ignoreTagsRegexes, 1)
				require.Equal(t, `^v1\.0\..*`, s.ignoreTagsRegexes[0].String())
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s, err := newTagBasedSelector(testCase.sub, nil)
			testCase.assertions(t, s, err)
		})
	}
}

func Test_tagBasedSelector_MatchesRef(t *testing.T) {
	testCases := []struct {
		name        string
		selector    *tagBasedSelector
		ref         string
		shouldMatch bool
	}{
		{
			name:        "invalid tag ref",
			selector:    &tagBasedSelector{},
			ref:         "invalid",
			shouldMatch: false,
		},
		{
			name:        "no regex specified",
			selector:    &tagBasedSelector{},
			ref:         "refs/tags/abc",
			shouldMatch: true,
		},
		{
			name: "regex matches",
			selector: &tagBasedSelector{
				allowTagsRegexes: []*regexp.Regexp{regexp.MustCompile("[a-z]+")},
			},
			ref:         "refs/tags/abc",
			shouldMatch: true,
		},
		{
			name: "regex does not match",
			selector: &tagBasedSelector{
				allowTagsRegexes: []*regexp.Regexp{regexp.MustCompile("[a-z]+")},
			},
			ref:         "refs/tags/123",
			shouldMatch: false,
		},
		{
			name: "ignored",
			selector: &tagBasedSelector{
				ignoreTagsRegexes: []*regexp.Regexp{regexp.MustCompile("^abc$")},
			},
			ref:         "refs/tags/abc",
			shouldMatch: false,
		},
		{
			name: "not ignored",
			selector: &tagBasedSelector{
				ignoreTagsRegexes: []*regexp.Regexp{regexp.MustCompile("^abc$")},
			},
			ref:         "refs/tags/123",
			shouldMatch: true,
		},
		{
			name: "regex matches, but ignored",
			selector: &tagBasedSelector{
				allowTagsRegexes:  []*regexp.Regexp{regexp.MustCompile("[a-z]+")},
				ignoreTagsRegexes: []*regexp.Regexp{regexp.MustCompile("^abc$")},
			},
			ref:         "refs/tags/abc",
			shouldMatch: false,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.shouldMatch,
				testCase.selector.MatchesRef(testCase.ref),
			)
		})
	}
}

func Test_tagBasedSelector_filterTagsByExpression(t *testing.T) {
	testCases := []struct {
		name       string
		tags       []git.TagMetadata
		expression string
		assertions func(*testing.T, []git.TagMetadata, error)
	}{
		{
			name:       "empty expression returns all tags",
			expression: "",
			tags: []git.TagMetadata{
				{Tag: "v1.0.0"},
				{Tag: "v2.0.0"},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Len(t, tags, 2)
			},
		},
		{
			name:       "boolean expression filters correctly",
			expression: "hasPrefix(tag, 'v1.')",
			tags: []git.TagMetadata{
				{Tag: "v1.0.0"},
				{Tag: "v2.0.0"},
				{Tag: "v1.2.3"},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{
					{Tag: "v1.0.0"},
					{Tag: "v1.2.3"},
				}, tags)
			},
		},
		{
			name:       "non-boolean expression converted to boolean",
			expression: "1", // Should be converted to true
			tags: []git.TagMetadata{
				{Tag: "v1.0.0"},
				{Tag: "v2.0.0"},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Len(t, tags, 2)
			},
		},
		{
			name:       "non-boolean expression false",
			expression: "0", // Should be converted to false
			tags: []git.TagMetadata{
				{Tag: "v1.0.0"},
				{Tag: "v2.0.0"},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Empty(t, tags)
			},
		},
		{
			name:       "error parsing non-boolean result",
			expression: "'invalid'", // Can't be parsed as boolean
			tags:       []git.TagMetadata{{Tag: "v1.0.0"}},
			assertions: func(t *testing.T, _ []git.TagMetadata, err error) {
				require.ErrorContains(t, err, "error parsing expression result")
			},
		},
		{
			name:       "complex expression with tag metadata",
			expression: "tag contains '1.' && author == 'test-author'",
			tags: []git.TagMetadata{
				{Tag: "v1.0.0", Author: "test-author"},
				{Tag: "v1.2.3", Author: "other-author"},
				{Tag: "v2.0.0", Author: "test-author"},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{
					{Tag: "v1.0.0", Author: "test-author"},
				}, tags)
			},
		},
		{
			name:       "expression with date comparison",
			expression: "creatorDate.Year() >= 2023",
			tags: []git.TagMetadata{
				{Tag: "v1.0.0", CreatorDate: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)},
				{Tag: "v2.0.0", CreatorDate: time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)},
			},
			assertions: func(t *testing.T, tags []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{
					{Tag: "v1.0.0", CreatorDate: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)},
				}, tags)
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var expression *vm.Program
			if testCase.expression != "" {
				var err error
				expression, err = expr.Compile(testCase.expression)
				require.NoError(t, err)
			}
			s := &tagBasedSelector{
				baseSelector: &baseSelector{
					filterExpression: expression,
				},
			}
			tags, err := s.filterTagsByExpression(testCase.tags)
			testCase.assertions(t, tags, err)
		})
	}
}

func Test_tagBasedSelector_filterTagsByDiffPaths(t *testing.T) {
	tags := []git.TagMetadata{
		{Tag: "v3", CommitID: "c3"},
		{Tag: "v2", CommitID: "c2"},
		{Tag: "v1", CommitID: "c1"},
	}
	diffPaths := map[string][]string{
		"c3": {"charts/app/values.yaml"},
		"c2": {"docs/README.md"},
		"c1": {"charts/app/Chart.yaml", "charts/app/README.md"},
	}
	diffPathsFn := func(_ context.Context, id string) ([]string, error) {
		paths, ok := diffPaths[id]
		if !ok {
			return nil, errors.New("unknown commit")
		}
		return paths, nil
	}
	testCases := []struct {
		name           string
		includePaths   []string
		excludePaths   []string
		discoveryLimit int
		diffPathsFn    func(context.Context, string) ([]string, error)
		tags           []git.TagMetadata
		assertions     func(*testing.T, []git.TagMetadata, error)
	}{
		{
			name: "no path selectors returns all tags",
			tags: tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, tags, filtered)
			},
		},
		{
			name:         "no tags",
			includePaths: []string{"glob:charts/**"},
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Empty(t, filtered)
			},
		},
		{
			name:           "include keeps tags whose commit touches a path",
			includePaths:   []string{"glob:charts/**"},
			discoveryLimit: 10,
			diffPathsFn:    diffPathsFn,
			tags:           tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{tags[0], tags[2]}, filtered)
			},
		},
		{
			name:           "exclude drops tags whose commit touches only excluded paths",
			excludePaths:   []string{"regexp:README\\.md$"},
			discoveryLimit: 10,
			diffPathsFn:    diffPathsFn,
			tags:           tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{tags[0], tags[2]}, filtered)
			},
		},
		{
			name:           "include and exclude combined",
			includePaths:   []string{"glob:charts/**"},
			excludePaths:   []string{"glob:charts/app/values.yaml"},
			discoveryLimit: 10,
			diffPathsFn:    diffPathsFn,
			tags:           tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{tags[2]}, filtered)
			},
		},
		{
			name:           "stops at discovery limit",
			includePaths:   []string{"glob:charts/**"},
			discoveryLimit: 1,
			diffPathsFn: func(ctx context.Context, id string) ([]string, error) {
				require.Equal(t, "c3", id, "should stop after the first match")
				return diffPathsFn(ctx, id)
			},
			tags: tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.NoError(t, err)
				require.Equal(t, []git.TagMetadata{tags[0]}, filtered)
			},
		},
		{
			name:           "error getting diff paths",
			includePaths:   []string{"glob:charts/**"},
			discoveryLimit: 10,
			diffPathsFn: func(context.Context, string) ([]string, error) {
				return nil, errors.New("something went wrong")
			},
			tags: tags,
			assertions: func(t *testing.T, filtered []git.TagMetadata, err error) {
				require.ErrorContains(t, err, `error getting diff paths for tag "v3"`)
				require.ErrorContains(t, err, "something went wrong")
				require.Nil(t, filtered)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			includePaths, err := getPathSelectors(testCase.includePaths)
			require.NoError(t, err)
			excludePaths, err := getPathSelectors(testCase.excludePaths)
			require.NoError(t, err)
			s := &tagBasedSelector{
				baseSelector: &baseSelector{
					includePaths:   includePaths,
					excludePaths:   excludePaths,
					discoveryLimit: testCase.discoveryLimit,
				},
			}
			repo := &git.MockRepo{GetDiffPathsForCommitIDFn: testCase.diffPathsFn}
			filtered, err := s.filterTagsByDiffPaths(t.Context(), repo, testCase.tags)
			testCase.assertions(t, filtered, err)
		})
	}
}
