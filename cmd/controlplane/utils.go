package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	stdos "os"

	natsgo "github.com/nats-io/nats.go"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/nats"
	"github.com/akuity/kargo/pkg/os"
	tlsutils "github.com/akuity/kargo/pkg/tls"
)

func argoCDExists(
	ctx context.Context,
	restCfg *rest.Config,
	namespace string,
) (bool, error) {
	c, err := dynamic.NewForConfig(restCfg)
	if err == nil {
		if _, err = c.Resource(
			schema.GroupVersionResource{
				Group:    "argoproj.io",
				Version:  "v1alpha1",
				Resource: "applications",
			},
		).Namespace(namespace).List(ctx, metav1.ListOptions{Limit: 1}); err == nil {
			return true, nil
		}
	}
	return false, client.IgnoreNotFound(err)
}

func argoRolloutsExists(ctx context.Context, restCfg *rest.Config) (bool, error) {
	c, err := dynamic.NewForConfig(restCfg)
	if err == nil {
		if _, err = c.Resource(
			schema.GroupVersionResource{
				Group:    "argoproj.io",
				Version:  "v1alpha1",
				Resource: "analysistemplates",
			},
		).List(ctx, metav1.ListOptions{Limit: 1}); err == nil {
			return true, nil
		}
	}
	return false, client.IgnoreNotFound(err)
}

func getLogVars() (logging.Level, logging.Format) {
	logLevelStr := os.GetEnv(logging.LogLevelEnvVar, "info")
	logLevel, err := logging.ParseLevel(logLevelStr)
	if err != nil {
		fmt.Fprintf(
			stdos.Stderr,
			"invalid LOG_LEVEL %q, defaulting to info: %v\n",
			logLevelStr,
			err,
		)
		logLevel = logging.InfoLevel
	}

	logFormatStr := os.GetEnv(logging.LogFormatEnvVar, string(logging.DefaultFormat))
	logFormat, err := logging.ParseFormat(logFormatStr)
	if err != nil {
		fmt.Fprintf(
			stdos.Stderr,
			"invalid LOG_FORMAT %q, defaulting to %q: %v\n",
			logFormatStr,
			logging.DefaultFormat,
			err,
		)
		logFormat = logging.DefaultFormat
	}
	return logLevel, logFormat
}

// connectNATS connects to the NATS server specified by environment variables.
// Components that use NATS require it, so failure to connect is returned as an
// error that callers should treat as fatal.
func connectNATS(ctx context.Context) (*natsgo.Conn, error) {
	conn, err := nats.ConnectFromEnv(ctx)
	if err != nil {
		return nil, err
	}
	logging.LoggerFromContext(ctx).Info(
		"connected to NATS server",
		"server", conn.ConnectedUrlRedacted(),
	)
	return conn, nil
}

// tlsListener returns l unchanged if cfg is nil. Otherwise, it returns a
// listener that accepts TLS connections on l, serving the certificate cfg
// locates and picking up renewals of it until ctx is canceled.
func tlsListener(
	ctx context.Context,
	l net.Listener,
	cfg *tlsutils.Config,
) (net.Listener, error) {
	if cfg == nil {
		return l, nil
	}
	certs, err := tlsutils.NewCertCache(ctx, cfg.CertPath, cfg.KeyPath)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(l, &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: certs.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1"},
	}), nil
}
