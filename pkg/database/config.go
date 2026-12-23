package database

import (
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/kelseyhightower/envconfig"
)

// Config represents how a component reaches the database. Either URL is set,
// which is used verbatim, or the individual fields are, from which a
// connection string is composed with the password properly escaped. The
// Helm chart uses the individual fields for the bundled PostgreSQL, since it
// cannot escape a password it reads from a Secret, and URL for an external
// database whose Secret already holds a complete connection string.
type Config struct {
	// URL is a complete connection string, for example
	// postgres://user:password@host:5432/dbname?sslmode=require.
	URL string `envconfig:"DATABASE_URL"`
	// Host is the database server's host name, used when URL is empty.
	Host string `envconfig:"DATABASE_HOST"`
	// Port is the database server's port, used when URL is empty.
	Port int `envconfig:"DATABASE_PORT" default:"5432"`
	// Name is the database to connect to, used when URL is empty.
	Name string `envconfig:"DATABASE_NAME" default:"kargo"`
	// User is the user to connect as, used when URL is empty.
	User string `envconfig:"DATABASE_USER" default:"kargo"`
	// Password is the user's password, used when URL is empty.
	Password string `envconfig:"DATABASE_PASSWORD"`
	// SSLMode is the libpq sslmode to use, used when URL is empty.
	SSLMode string `envconfig:"DATABASE_SSL_MODE" default:"disable"`
	// ConnectTimeout bounds how long a component keeps retrying the first
	// connection and, once connected, waiting for the schema to reach the
	// version it expects. The database may still be starting and the
	// migrations still running when a component does, so being unreachable,
	// not ready or behind is retried rather than treated as fatal until this
	// elapses. Errors that cannot clear on their own, such as a rejected
	// password, are not retried.
	ConnectTimeout time.Duration `envconfig:"DATABASE_CONNECT_TIMEOUT" default:"5m"`
	// MigrationLockTimeout bounds how long a migration run waits for another
	// run to release the lock on the schema before giving up. It must be
	// longer than the slowest migration, since that is exactly what a waiting
	// runner is waiting on.
	MigrationLockTimeout time.Duration `envconfig:"DATABASE_MIGRATION_LOCK_TIMEOUT" default:"1h"`
	// MuxConns is the number of pipelined connections the API server shares
	// among all queries. Zero uses the pool instead. It needs a direct
	// connection to PostgreSQL, not one through a pooler such as PgBouncer.
	MuxConns int `envconfig:"DATABASE_MUX_CONNS" default:"0"`
	// MuxStatementTimeout is the statement_timeout of each mux connection. A
	// query on a shared connection delays every query written after it, so
	// the server ends one that runs longer than this. Zero leaves the
	// server's setting.
	MuxStatementTimeout time.Duration `envconfig:"DATABASE_MUX_STATEMENT_TIMEOUT" default:"5s"`
	// MuxLockTimeout is the lock_timeout of each mux connection. A read that
	// reaches it runs again on the pool if MuxWritesOnPool is set. Zero leaves
	// the server's setting.
	MuxLockTimeout time.Duration `envconfig:"DATABASE_MUX_LOCK_TIMEOUT" default:"2s"`
	// MuxMaxLifetime is how long a mux connection serves before it is
	// replaced, give or take 10%. Zero keeps connections until they break.
	MuxMaxLifetime time.Duration `envconfig:"DATABASE_MUX_MAX_LIFETIME" default:"30m"`
	// MuxWritesOnPool sends everything but plain SELECTs to the pool, so a
	// write waiting on a lock never holds up reads. The pool must be
	// sized for the writes in flight: with few connections, writes queue for
	// one.
	MuxWritesOnPool bool `envconfig:"DATABASE_MUX_WRITES_ON_POOL" default:"true"`
}

// ConfigFromEnv returns a Config populated from environment variables.
func ConfigFromEnv() Config {
	cfg := Config{}
	envconfig.MustProcess("", &cfg)
	return cfg
}

// Configured returns true when the Config names a database, by URL or by
// host. Components treat an unconfigured database as a feature switch: the
// functionality that needs it stays off rather than failing to start.
func (c Config) Configured() bool {
	return c.URL != "" || c.Host != ""
}

// ConnString returns the connection string described by the Config.
func (c Config) ConnString() (string, error) {
	if c.URL != "" {
		return c.URL, nil
	}
	if c.Host == "" {
		return "", fmt.Errorf(
			"either DATABASE_URL or DATABASE_HOST must be set",
		)
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, c.Password),
		Host:     c.Host + ":" + strconv.Itoa(c.Port),
		Path:     "/" + c.Name,
		RawQuery: url.Values{"sslmode": {c.SSLMode}}.Encode(),
	}
	return u.String(), nil
}
