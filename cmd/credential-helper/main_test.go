package main

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_answer(t *testing.T) {
	const (
		testOrigin   = "https://example.com"
		testUsername = "user"
		testPassword = "pass"
		testCreds    = "username=user\npassword=pass\n"
	)
	request := func(protocol, host string) io.Reader {
		return strings.NewReader(
			"capability[]=authtype\n" +
				"protocol=" + protocol + "\n" +
				"host=" + host + "\n" +
				"wwwauth[]=Basic realm=\"x\"\n" +
				"\n",
		)
	}
	testCases := []struct {
		name     string
		action   string
		input    io.Reader
		origin   string
		username string
		password string
		assert   func(*testing.T, string, error)
	}{
		{
			name:     "askpass-style call",
			action:   "Password for 'https://example.com': ",
			input:    unreadable{},
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "unsupported action")
			},
		},
		{
			name:     "store",
			action:   "store",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "erase",
			action:   "erase",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "no password",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			assert: func(t *testing.T, _ string, err error) {
				require.EqualError(t, err, "GIT_PASSWORD must be set")
			},
		},
		{
			name:     "same origin",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "other host",
			action:   "get",
			input:    request("https", "evil.example"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "other scheme",
			action:   "get",
			input:    request("http", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "other port",
			action:   "get",
			input:    request("https", "example.com:8443"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "default port from git",
			action:   "get",
			input:    request("https", "example.com:443"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "default port in origin",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   "https://example.com:443",
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "letter case",
			action:   "get",
			input:    request("https", "EXAMPLE.com"),
			origin:   "HTTPS://Example.COM",
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "IPv6",
			action:   "get",
			input:    request("http", "[::1]:8080"),
			origin:   "http://[::1]:8080",
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "non-HTTP protocol",
			action:   "get",
			input:    request("cert", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "no protocol or host",
			action:   "get",
			input:    strings.NewReader("\n"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "empty origin",
			action:   "get",
			input:    request("https", "example.com"),
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "unparseable origin",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   "%",
			username: testUsername,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Empty(t, res)
			},
		},
		{
			name:     "empty username",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			password: testPassword,
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, "username=\npassword=pass\n", res)
			},
		},
		{
			name:     "trailing newline",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword + "\n",
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
		{
			name:     "embedded newline",
			action:   "get",
			input:    request("https", "example.com"),
			origin:   testOrigin,
			username: testUsername,
			password: testPassword + "\nhost=evil",
			assert: func(t *testing.T, res string, err error) {
				require.NoError(t, err)
				require.Equal(t, testCreds, res)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			res, err := answer(
				testCase.action,
				testCase.input,
				testCase.origin,
				testCase.username,
				testCase.password,
			)
			testCase.assert(t, res, err)
		})
	}
}

// unreadable is an io.Reader for cases that must not read their input. Read
// panics, which fails the test.
type unreadable struct{}

func (unreadable) Read([]byte) (int, error) {
	panic("input was read")
}
