package external

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	xhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/io"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/telemetry"
)

// route routes inbound webhook requests to a sender-specific handler.
func (s *server) route(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var project string
	receiverType := "unknown"
	rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
	w = rec
	if requests != nil {
		defer func() {
			requests.WithLabelValues(project, receiverType, strconv.Itoa(rec.code)).Inc()
		}()
	}

	logger := logging.LoggerFromContext(ctx).WithValues("path", r.URL.Path)
	ctx = logging.ContextWithLogger(ctx, logger)

	logger.Debug("routing inbound webhook request")

	// Strategy: Search for a ProjectConfig that defines a webhook receiver
	// for the path. If none is found, check if ClusterConfig defines a
	// webhook receiver for the path. If neither is found, return a 404.
	//
	// Find the config for the webhook receiver that matches the path and
	// use that to obtain an appropriate handler to delegate the request to.

	var secretsNamespace string
	var receiverCfgs []kargoapi.WebhookReceiverConfig
	var receivers []kargoapi.WebhookReceiverDetails

	projectConfigs := kargoapi.ProjectConfigList{}
	if err := s.client.List(
		ctx,
		&projectConfigs,
		client.MatchingFields{
			indexer.ProjectConfigsByWebhookReceiverPathsField: r.URL.Path,
		},
	); err != nil {
		logger.Error(err, "error listing ProjectConfigs")
		xhttp.WriteErrorJSON(w, err)
		return
	}

	// At most one ProjectConfig should match the path
	if len(projectConfigs.Items) == 1 {
		project = projectConfigs.Items[0].Namespace
		logger.Debug("found ProjectConfig", "project", project)
		secretsNamespace = project
		receiverCfgs = projectConfigs.Items[0].Spec.WebhookReceivers
		receivers = projectConfigs.Items[0].Status.WebhookReceivers
	} else {
		logger.Debug(
			"no ProjectConfigs define a WebhookReceiver for the path; "+
				"will check ClusterConfig",
			"path", r.URL.Path,
		)
		clusterCfg, err := api.GetClusterConfig(ctx, s.client)
		if err != nil {
			logger.Error(err, "error getting ClusterConfig")
			xhttp.WriteErrorJSON(w, err)
			return
		}
		if clusterCfg == nil {
			logger.Debug("found no ClusterConfig")
			xhttp.WriteErrorJSON(w, xhttp.Error(nil, http.StatusNotFound))
			return
		}
		logger.Debug("found ClusterConfig")
		if s.cfg.SystemResourcesNamespace == "" {
			logger.Error(
				nil,
				"no namespace is designated for storing Secrets referenced by "+
					"cluster-level resources; please ensure environment variable "+
					`"SYSTEM_RESOURCES_NAMESPACE" is set`,
			)
			xhttp.WriteErrorJSON(
				w,
				xhttp.Error(nil, http.StatusInternalServerError),
			)
			return
		}
		secretsNamespace = s.cfg.SystemResourcesNamespace
		receiverCfgs = clusterCfg.Spec.WebhookReceivers
		receivers = clusterCfg.Status.WebhookReceivers
	}

	receiverCfg := s.getWebhookReceiverConfig(receiverCfgs, receivers, r.URL.Path)
	if receiverCfg == nil {
		logger.Debug("found no WebhookReceiverConfig")
		xhttp.WriteErrorJSON(w, xhttp.Error(nil, http.StatusNotFound))
		return
	}
	logger.Debug("found WebhookReceiverConfig")
	// The last segment, a hash of the receiver's secret, is redacted.
	trace.SpanFromContext(ctx).SetAttributes(
		semconv.URLPath(telemetry.RedactLastPathSegment(r.URL.Path)),
	)

	receiver, err := NewReceiver(
		ctx,
		s.client,
		s.apiReader,
		s.cfg.BaseURL,
		project,
		secretsNamespace,
		*receiverCfg,
	)
	if err != nil {
		logger.Error(err, "error creating WebhookReceiver")
		xhttp.WriteErrorJSON(w, err)
		return
	}
	receiverType = receiver.getReceiverType()

	// Early check of Content-Length if available
	maxBodyBytes := receiver.getMaxRequestBodyBytes()
	if contentLength := r.ContentLength; contentLength > maxBodyBytes {
		xhttp.WriteErrorJSON(
			w,
			xhttp.Error(
				fmt.Errorf("content exceeds limit of %d bytes", maxBodyBytes),
				http.StatusRequestEntityTooLarge,
			),
		)
		return
	}

	body, err := io.LimitRead(r.Body, maxBodyBytes)
	if err != nil {
		if errors.Is(err, &io.BodyTooLargeError{}) {
			xhttp.WriteErrorJSON(
				w,
				xhttp.Error(err, http.StatusRequestEntityTooLarge),
			)
			return
		}
		xhttp.WriteErrorJSON(w, err)
		return
	}

	receiver.getHandler(body)(w, r)
}

// getWebhookReceiverConfig attempts to find and return WebhookReceiverConfig
// corresponding to the provided path, using the provided WebhookReceivers as
// associative entities. If no matching WebhookReceiverConfig is found, it
// returns nil.
func (s *server) getWebhookReceiverConfig(
	receiverCfgs []kargoapi.WebhookReceiverConfig,
	receivers []kargoapi.WebhookReceiverDetails,
	path string,
) *kargoapi.WebhookReceiverConfig {
	for _, receiver := range receivers {
		if path == receiver.Path {
			for _, receiverCfg := range receiverCfgs {
				if receiverCfg.Name == receiver.Name {
					return &receiverCfg
				}
			}
			return nil
		}
	}
	return nil
}
