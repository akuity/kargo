package dex

import (
	"net/http/httputil"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewProxy(t *testing.T) {
	testCases := []struct {
		name       string
		cfg        ProxyConfig
		assertions func(*testing.T, *httputil.ReverseProxy, error)
	}{
		{
			name: "invalid server address",
			cfg:  ProxyConfig{ServerAddr: "://nope"},
			assertions: func(t *testing.T, _ *httputil.ReverseProxy, err error) {
				require.ErrorContains(t, err, "error parsing URL")
			},
		},
		{
			name: "valid server address",
			cfg:  ProxyConfig{ServerAddr: "https://kargo-dex-server.kargo.svc"},
			assertions: func(t *testing.T, proxy *httputil.ReverseProxy, err error) {
				require.NoError(t, err)
				require.NotNil(t, proxy)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			proxy, err := NewProxy(testCase.cfg)
			testCase.assertions(t, proxy, err)
		})
	}
}
