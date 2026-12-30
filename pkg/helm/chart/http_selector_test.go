package chart

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/helm"
	intio "github.com/akuity/kargo/pkg/io"
)

func TestNewHTTPSelector(t *testing.T) {
	testCases := []struct {
		name       string
		sub        kargoapi.ChartSubscription
		creds      *helm.Credentials
		assertions func(*testing.T, Selector, error)
	}{
		{
			name: "error building base selector",
			sub: kargoapi.ChartSubscription{
				SemverConstraint: "invalid", // This will force an error
			},
			assertions: func(t *testing.T, _ Selector, err error) {
				require.ErrorContains(t, err, "error building base selector")
			},
		},
		{
			name: "success",
			sub: kargoapi.ChartSubscription{
				RepoURL: "https://charts.example.com",
				Name:    "my-chart",
			},
			creds: &helm.Credentials{
				Username: "foo",
				Password: "bar",
			},
			assertions: func(t *testing.T, s Selector, err error) {
				require.NoError(t, err)
				h, ok := s.(*httpSelector)
				require.True(t, ok)
				require.NotNil(t, h.baseSelector)
				require.True(
					t,
					strings.HasPrefix(h.indexURL, "https://charts.example.com"),
				)
				require.Equal(t, "my-chart", h.chartName)
				require.Equal(
					t,
					&helm.Credentials{
						Username: "foo",
						Password: "bar",
					},
					h.creds,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s, err := newHTTPSelector(testCase.sub, testCase.creds)
			testCase.assertions(t, s, err)
		})
	}
}

func Test_httpSelector_Select_insecureTLS(t *testing.T) {
	// Use a TLS test server with a self-signed certificate to verify that
	// insecureSkipTLSVerify controls whether TLS errors are ignored.
	tlsServer := httptest.NewTLSServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer r.Body.Close()
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte(`entries:
  fake-chart:
    - version: 1.0.0
`))
			require.NoError(t, err)
		}),
	)
	defer tlsServer.Close()

	testCases := []struct {
		name                  string
		insecureSkipTLSVerify bool
		assertions            func(t *testing.T, versions []string, err error)
	}{
		{
			name:                  "TLS error when insecureSkipTLSVerify is false",
			insecureSkipTLSVerify: false,
			assertions: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "error querying repository index")
			},
		},
		{
			name:                  "success when insecureSkipTLSVerify is true",
			insecureSkipTLSVerify: true,
			assertions: func(t *testing.T, versions []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"1.0.0"}, versions)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			repoURL := fmt.Sprintf("%s/fake-repo", tlsServer.URL)
			s := &httpSelector{
				baseSelector: &baseSelector{
					repoURL:               repoURL,
					insecureSkipTLSVerify: testCase.insecureSkipTLSVerify,
				},
				indexURL:    fmt.Sprintf("%s/index.yaml", repoURL),
				chartName:   "fake-chart",
				indexReader: yamlIndexReader{},
			}
			versions, err := s.Select(t.Context())
			testCase.assertions(t, versions, err)
		})
	}
}

func Test_httpSelector_Select(t *testing.T) {
	// This is a mock registry. Depending on the request path, it returns a 404,
	// invalid YAML, or valid YAML.
	testServer := httptest.NewServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer r.Body.Close()
				switch r.URL.Path {
				case "/bad-repo/index.yaml":
					w.WriteHeader(http.StatusOK)
					_, err := w.Write([]byte("this isn't yaml"))
					require.NoError(t, err)
				case "/fake-repo/index.yaml":
					w.WriteHeader(http.StatusOK)
					_, err := w.Write([]byte(`entries:
  fake-chart:
    - version: 1.0.0
    - version: 1.1.0
    - version: 1.2.0
`))
					require.NoError(t, err)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			},
		),
	)
	defer testServer.Close()
	testCases := []struct {
		name       string
		repoURL    string
		chart      string
		assertions func(t *testing.T, versions []string, err error)
	}{
		{
			name:    "request for repo index returns non-200 status",
			repoURL: fmt.Sprintf("%s/non-existent-repo", testServer.URL),
			chart:   "fake-chart",
			assertions: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "received unexpected HTTP 404")
			},
		},
		{
			name:    "index isn't valid YAML",
			repoURL: fmt.Sprintf("%s/bad-repo", testServer.URL),
			chart:   "fake-chart",
			assertions: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "error reading repository index")
			},
		},
		{
			name:    "no versions found",
			repoURL: fmt.Sprintf("%s/fake-repo", testServer.URL),
			chart:   "non-existent-chart",
			assertions: func(t *testing.T, _ []string, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "success",
			repoURL: fmt.Sprintf("%s/fake-repo", testServer.URL),
			chart:   "fake-chart",
			assertions: func(t *testing.T, versions []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"1.2.0", "1.1.0", "1.0.0"}, versions)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s := &httpSelector{
				baseSelector: &baseSelector{repoURL: testCase.repoURL},
				indexURL: fmt.Sprintf(
					"%s/index.yaml",
					strings.TrimSuffix(testCase.repoURL, "/"),
				),
				chartName:   testCase.chart,
				indexReader: yamlIndexReader{},
			}
			versions, err := s.Select(t.Context())
			testCase.assertions(t, versions, err)
		})
	}
}

func Test_httpSelector_Select_honorsContext(t *testing.T) {
	// A server that never responds within the test's lifetime.
	blocked := make(chan struct{})
	testServer := httptest.NewServer(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			<-blocked
		}),
	)
	t.Cleanup(func() {
		close(blocked)
		testServer.Close()
	})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	s := &httpSelector{
		baseSelector: &baseSelector{repoURL: testServer.URL},
		indexURL:     fmt.Sprintf("%s/index.yaml", testServer.URL),
		chartName:    "fake-chart",
		indexReader:  yamlIndexReader{},
	}
	_, err := s.Select(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func Test_httpSelector_Select_indexTooLarge(t *testing.T) {
	// This server answers with a gzip stream that decompresses to far more
	// than maxIndexSize. The transport decompresses it transparently, so only
	// a cap on the decompressed bytes stops it.
	testServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer r.Body.Close()
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusOK)
			gw, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
			if err != nil {
				return
			}
			block := bytes.Repeat([]byte("#"), 1<<20)
			for range 2 * maxIndexSize / len(block) {
				if _, err = gw.Write(block); err != nil {
					return // Client stopped reading
				}
			}
			_ = gw.Close()
		}),
	)
	defer testServer.Close()

	s := &httpSelector{
		baseSelector: &baseSelector{repoURL: testServer.URL},
		indexURL:     fmt.Sprintf("%s/index.yaml", testServer.URL),
		chartName:    "fake-chart",
		indexReader:  yamlIndexReader{},
	}
	_, err := s.Select(t.Context())
	require.ErrorContains(t, err, "error reading repository index")
	var tooLargeErr *intio.BodyTooLargeError
	require.ErrorAs(t, err, &tooLargeErr)
}

// yamlIndexReader decodes an index in this process, with yaml.v3, so that
// tests of httpSelector do not depend on kargo-yaml.
type yamlIndexReader struct{}

func (yamlIndexReader) chartVersions(
	_ context.Context,
	index io.Reader,
	chart string,
) ([]string, error) {
	b, err := io.ReadAll(index)
	if err != nil {
		return nil, err
	}
	var idx struct {
		Entries map[string][]struct {
			Version string `yaml:"version"`
		} `yaml:"entries"`
	}
	if err = yaml.Unmarshal(b, &idx); err != nil {
		return nil, err
	}
	var versions []string
	for _, entry := range idx.Entries[chart] {
		versions = append(versions, entry.Version)
	}
	return versions, nil
}
