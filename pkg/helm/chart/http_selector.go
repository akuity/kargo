package chart

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/hashicorp/go-cleanhttp"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/helm"
	intio "github.com/akuity/kargo/pkg/io"
)

// responseHeaderTimeout bounds how long a request to a chart repository may
// wait for response headers after the request is fully written. Repositories
// answer in milliseconds; prolonged header silence means the connection is
// effectively dead. This bounds only time-to-first-header per request and
// imposes no limit on the total duration of a response transfer.
const responseHeaderTimeout = 30 * time.Second

// maxIndexSize is the largest repository index, in bytes, that will be read.
// The transport transparently decompresses gzip-encoded responses, so this
// limits the decompressed size. It matches the limit Helm itself applies to
// repository indices. The index is decoded as a stream (see indexReader), so
// this bounds the time spent reading one rather than the memory.
const maxIndexSize = 100 * 1024 * 1024 // 100 MiB

// httpSelector is an implementation of Selector that interacts with classic
// (http/s-based) Helm chart repositories.
type httpSelector struct {
	*baseSelector
	indexURL    string
	chartName   string
	creds       *helm.Credentials
	indexReader indexReader
}

func newHTTPSelector(
	sub kargoapi.ChartSubscription,
	creds *helm.Credentials,
) (Selector, error) {
	base, err := newBaseSelector(sub)
	if err != nil {
		return nil, fmt.Errorf("error building base selector: %w", err)
	}
	return &httpSelector{
		baseSelector: base,
		indexURL: fmt.Sprintf(
			"%s/index.yaml",
			strings.TrimSuffix(sub.RepoURL, "/"),
		),
		chartName:   sub.Name,
		creds:       creds,
		indexReader: kargoYAMLIndexReader{},
	}, nil
}

// Select implements Selector.
func (h *httpSelector) Select(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.indexURL, nil)
	if err != nil {
		return nil,
			fmt.Errorf("error preparing HTTP/S request to %q: %w", h.indexURL, err)
	}
	if h.creds != nil {
		req.SetBasicAuth(h.creds.Username, h.creds.Password)
	}
	httpTransport := cleanhttp.DefaultTransport()
	httpTransport.ResponseHeaderTimeout = responseHeaderTimeout
	if h.insecureSkipTLSVerify {
		httpTransport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // #nosec G402 -- explicitly allowed by insecureSkipTLSVerify
		}
	}
	httpClient := &http.Client{Transport: httpTransport}
	res, err := httpClient.Do(req) // #nosec G704 -- SSRF mitigated: no method/header control, no response access
	if err != nil {
		return nil,
			fmt.Errorf("error querying repository index at %q: %w", h.indexURL, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"received unexpected HTTP %d when querying repository index at %q",
			res.StatusCode,
			h.indexURL,
		)
	}
	versions, err := h.indexReader.chartVersions(
		ctx,
		intio.LimitReader(res.Body, maxIndexSize),
		h.chartName,
	)
	if err != nil {
		return nil,
			fmt.Errorf("error reading repository index from %q: %w", h.indexURL, err)
	}
	if len(versions) == 0 {
		return nil, nil
	}
	semvers := make(semver.Collection, 0, len(versions))
	for _, version := range versions {
		sv, err := semver.NewVersion(version)
		if err == nil {
			semvers = append(semvers, sv)
		}
	}
	semvers = h.filterSemvers(semvers)
	h.sort(semvers)
	return h.semversToVersionStrings(semvers), nil
}
