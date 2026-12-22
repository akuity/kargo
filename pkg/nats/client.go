// Package nats provides common NATS client configuration and connection logic
// used by Kargo's control plane components. Anything specific to how a single
// component uses NATS belongs with that component rather than here.
package nats

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"

	"github.com/akuity/kargo/pkg/logging"
)

// Config represents configuration for connecting to a NATS server.
type Config struct {
	// ServerURL is the URL of the NATS server to connect to, e.g.
	// "nats://<host>:4222". Multiple, comma-separated URLs may be given.
	ServerURL string `envconfig:"NATS_SERVER_URL"`
	// SeedKeyFile is the path to a file containing the nkey seed used to
	// authenticate with the NATS server. The key may be an Ed25519 or an ML-DSA
	// one. It is optional so that a server running without authentication can be
	// used.
	//
	// At most one of SeedKeyFile, CredsFile, Token, Username/Password, or
	// UsernameFile/PasswordFile may be specified.
	SeedKeyFile string `envconfig:"NATS_SEED_KEY_FILE"`
	// CredsFile is the path to a credentials file containing a user JWT and
	// the nkey seed used to sign server challenges, as used by servers in
	// decentralized (operator) mode. The key may be an Ed25519 or an ML-DSA one.
	// Unlike the other credentials, the file is re-read on every (re)connect, so
	// it can be rotated without a restart.
	CredsFile string `envconfig:"NATS_CREDS_FILE"`
	// Token is a token used to authenticate with the NATS server.
	Token string `envconfig:"NATS_TOKEN"`
	// Username is the username used to authenticate with the NATS server.
	// Password must also be specified.
	Username string `envconfig:"NATS_USERNAME"`
	// Password is the password used to authenticate with the NATS server.
	// Username must also be specified.
	Password string `envconfig:"NATS_PASSWORD"`
	// UsernameFile is the path to a file containing the username used to
	// authenticate with the NATS server. PasswordFile must also be specified.
	// Like CredsFile, both files are re-read on every (re)connect, so the
	// password can be rotated without a restart. Trailing newlines are not
	// considered part of either value.
	UsernameFile string `envconfig:"NATS_USERNAME_FILE"`
	// PasswordFile is the path to a file containing the password used to
	// authenticate with the NATS server. UsernameFile must also be specified.
	PasswordFile string `envconfig:"NATS_PASSWORD_FILE"`
	// TLSCertFile is the path to a file containing a PEM-encoded client
	// certificate presented to the NATS server. This is required by servers
	// that verify client certificates, including those that authenticate
	// clients by them. TLSKeyFile must also be specified.
	TLSCertFile string `envconfig:"NATS_TLS_CERT_FILE"`
	// TLSKeyFile is the path to a file containing the PEM-encoded private key
	// for TLSCertFile. TLSCertFile must also be specified.
	TLSKeyFile string `envconfig:"NATS_TLS_KEY_FILE"`
	// ClientName is the name given to the connection. The server reports it
	// in its monitoring endpoints, which makes it useful for identifying which
	// component (and which replica) a connection belongs to.
	ClientName string `envconfig:"NATS_CLIENT_NAME"`
	// ConnectTimeout is the timeout for establishing a connection to the NATS
	// server.
	ConnectTimeout time.Duration `envconfig:"NATS_CONNECT_TIMEOUT" default:"2s"`
}

// ConfigFromEnv returns a Config populated from environment variables.
func ConfigFromEnv() Config {
	cfg := Config{}
	envconfig.MustProcess("", &cfg)
	return cfg
}

// ConnectFromEnv reads NATS configuration from environment variables and uses
// it to connect to a NATS server. See Config.Connect.
func ConnectFromEnv(ctx context.Context, opts ...nats.Option) (*nats.Conn, error) {
	return ConfigFromEnv().Connect(ctx, opts...)
}

// Connect connects to the NATS server described by the Config. Any additional
// options provided are applied after those derived from the Config and
// therefore take precedence over them. The logger found in the provided
// context is used to report connection state changes for the lifetime of the
// connection.
func (c Config) Connect(ctx context.Context, opts ...nats.Option) (*nats.Conn, error) {
	natsOpts, err := c.options(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := nats.Connect(c.ServerURL, append(natsOpts, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("error connecting to NATS server: %w", err)
	}
	return conn, nil
}

// options returns the nats.Options derived from the Config. Connection state
// change handlers log using the logger found in the provided context.
func (c Config) options(ctx context.Context) ([]nats.Option, error) {
	if c.ServerURL == "" {
		return nil, errors.New("NATS_SERVER_URL is required")
	}
	logger := logging.LoggerFromContext(ctx)
	timeout := c.ConnectTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	opts := []nats.Option{nats.Timeout(timeout)}
	authOpts, err := c.authOptions(logger)
	if err != nil {
		return nil, err
	}
	opts = append(opts, authOpts...)
	if c.ClientName != "" {
		opts = append(opts, nats.Name(c.ClientName))
	}

	// Retry forever. The library otherwise gives up after 60 reconnect attempts
	// and permanently closes the connection, after which subscribers silently
	// stop receiving and publishes fail. We would rather ride out an outage of
	// any length and make it visible in the logs while it lasts.
	//
	// RetryOnFailedConnect is deliberately left off: a server that isn't
	// reachable at startup should fail loudly rather than let the component
	// come up in a reconnecting state and look healthy. This only governs a
	// connection that was established once and then lost.
	//
	// Retrying forever also has to cover auth errors, which the library
	// otherwise treats as fatal once the server rejects the same credentials
	// twice in a row. Rotated credentials reach us through a mounted file that
	// the kubelet refreshes only on its own sync period, which is far longer
	// than two reconnect attempts. A rotation that drops our connection would
	// therefore close it for good. Credentials read from files (CredsFile, or
	// UsernameFile and PasswordFile) are re-read on every attempt, so retrying
	// lets the connection recover once the files catch up.
	opts = append(
		opts,
		nats.MaxReconnects(-1),
		nats.IgnoreAuthErrorAbort(),
		nats.DisconnectErrHandler(func(conn *nats.Conn, err error) {
			if err == nil {
				// A nil error means the disconnect was initiated by us (e.g. Close)
				return
			}
			logger.Error(
				err, "disconnected from NATS server; reconnecting",
				"server", conn.ConnectedUrlRedacted(),
			)
		}),
		nats.ReconnectHandler(func(conn *nats.Conn) {
			logger.Info(
				"reconnected to NATS server",
				"server", conn.ConnectedUrlRedacted(),
			)
		}),
		nats.ClosedHandler(func(conn *nats.Conn) {
			if err := conn.LastError(); err != nil {
				logger.Error(err, "NATS connection closed")
				return
			}
			logger.Debug("NATS connection closed")
		}),
		nats.ErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
			var subject string
			if sub != nil {
				subject = sub.Subject
			}
			logger.Error(err, "asynchronous NATS error", "subject", subject)
		}),
	)
	return opts, nil
}

// authOptions returns the nats.Options for authenticating with, and securing
// the connection to, the NATS server. The provided logger reports failures to
// read credentials that happen after the connection was first established.
func (c Config) authOptions(logger *logging.Logger) ([]nats.Option, error) {
	var methods int
	for _, set := range []bool{
		c.SeedKeyFile != "",
		c.CredsFile != "",
		c.Token != "",
		c.Username != "" || c.Password != "",
		c.UsernameFile != "" || c.PasswordFile != "",
	} {
		if set {
			methods++
		}
	}
	// The server accepts a single set of credentials, and which one the
	// library would send if given several is not obvious.
	if methods > 1 {
		return nil, errors.New(
			"at most one of NATS_SEED_KEY_FILE, NATS_CREDS_FILE, NATS_TOKEN, " +
				"NATS_USERNAME/NATS_PASSWORD, or " +
				"NATS_USERNAME_FILE/NATS_PASSWORD_FILE may be specified",
		)
	}
	if (c.Username == "") != (c.Password == "") {
		return nil, errors.New(
			"NATS_USERNAME and NATS_PASSWORD must be specified together",
		)
	}
	if (c.UsernameFile == "") != (c.PasswordFile == "") {
		return nil, errors.New(
			"NATS_USERNAME_FILE and NATS_PASSWORD_FILE must be specified together",
		)
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return nil, errors.New(
			"NATS_TLS_CERT_FILE and NATS_TLS_KEY_FILE must be specified together",
		)
	}

	var opts []nats.Option
	switch {
	case c.SeedKeyFile != "":
		nkeyOpt, err := nats.NkeyOptionFromSeed(c.SeedKeyFile)
		if err != nil {
			return nil, fmt.Errorf("error loading NATS nkey seed: %w", err)
		}
		opts = append(opts, nkeyOpt, signNonceWithKeyFrom(c.SeedKeyFile))
	case c.CredsFile != "":
		// The library reads this lazily, on each connection attempt. Check it
		// up front so that a missing file is reported clearly rather than as a
		// failure to connect.
		if _, err := os.Stat(c.CredsFile); err != nil {
			return nil, fmt.Errorf("error loading NATS credentials: %w", err)
		}
		opts = append(
			opts,
			nats.UserCredentials(c.CredsFile),
			signNonceWithKeyFrom(c.CredsFile),
		)
	case c.Token != "":
		opts = append(opts, nats.Token(c.Token))
	case c.Username != "":
		opts = append(opts, nats.UserInfo(c.Username, c.Password))
	case c.UsernameFile != "":
		// As with the creds file, the files are read on each connection
		// attempt, so check them up front.
		for _, f := range []string{c.UsernameFile, c.PasswordFile} {
			if _, err := os.Stat(f); err != nil {
				return nil, fmt.Errorf(
					"error loading NATS username and password: %w", err,
				)
			}
		}
		opts = append(
			opts,
			nats.UserInfoHandler(
				userInfoFromFiles(logger, c.UsernameFile, c.PasswordFile),
			),
		)
	}
	// A client certificate also requires TLS for the connection.
	if c.TLSCertFile != "" {
		opts = append(opts, nats.ClientCert(c.TLSCertFile, c.TLSKeyFile))
	}
	return opts, nil
}

// signNonceWithKeyFrom overrides how the server's nonce is signed, adding
// support for ML-DSA keys. It must follow the option that sets up
// authentication with the key in the given file, which may be a seed file or a
// creds file.
//
// The server requires an ML-DSA key to sign the nonce with the context "NATS
// client auth nonce v1". nats.go signs without it, so the server refuses the
// login. Ed25519 keys have no context and work without this option. It can be
// removed once nats.go signs with the context itself, which v1.56.0 does not.
//
// The file is read on each connection attempt. If that fails, so does the
// attempt, and the reconnect options set in Config.options keep retrying.
func signNonceWithKeyFrom(path string) nats.Option {
	return func(o *nats.Options) error {
		o.SignatureCB = func(nonce []byte) ([]byte, error) {
			content, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("error reading NATS user key file: %w", err)
			}
			// Don't leave the seed in memory.
			defer clear(content)
			key, err := nkeys.ParseDecoratedNKey(content)
			if err != nil {
				return nil, fmt.Errorf("error loading NATS user key: %w", err)
			}
			defer key.Wipe()
			if key.Algorithm().IsPostQuantum() {
				return key.SignWithContext(nonce, nkeys.ContextClientAuthNonceV1)
			}
			// Ed25519 keys do not support a context.
			return key.Sign(nonce)
		}
		return nil
	}
}

// userInfoFromFiles returns a nats.UserInfoCB that reads the username and
// password from the given files each time the library calls it, which it does
// on every connection attempt.
//
// The callback has no way to return an error. If either file cannot be read,
// it logs the failure and presents no credentials. The server then refuses the
// connection, and the reconnect options set in Config.options keep retrying
// until the files can be read again.
func userInfoFromFiles(
	logger *logging.Logger,
	usernameFile string,
	passwordFile string,
) nats.UserInfoCB {
	return func() (string, string) {
		username, err := readCredentialFile(usernameFile)
		if err != nil {
			logger.Error(err, "error reading NATS username file")
			return "", ""
		}
		password, err := readCredentialFile(passwordFile)
		if err != nil {
			logger.Error(err, "error reading NATS password file")
			return "", ""
		}
		return username, password
	}
}

// readCredentialFile returns the content of the file at the given path with
// any trailing newline removed. A value projected from a Kubernetes Secret has
// none, but a file written by hand almost always does, and a newline is never
// meant to be part of a username or password.
func readCredentialFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}
