package builtin

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/hashicorp/go-cleanhttp"
	"github.com/xeipuuv/gojsonschema"
	"sigs.k8s.io/yaml"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	kargoio "github.com/akuity/kargo/pkg/io"
	"github.com/akuity/kargo/pkg/logging"
	kargonet "github.com/akuity/kargo/pkg/net"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

const (
	stepKindHTTP = "http"

	maxResponseBytes      = 2 << 20
	requestTimeoutDefault = 10 * time.Second

	// downloadModeTimeoutDefault is the default request timeout when outPath
	// is set. Downloads need longer than the default for plain requests, but
	// not the 5m the http-download step uses.
	downloadModeTimeoutDefault = 1 * time.Minute

	// downloadTempPattern names the temporary file a download is streamed to,
	// next to outPath. It is fixed rather than derived from outPath, so that a
	// destination name near the file system's length limit still fits.
	downloadTempPattern = ".kargo-download-*.tmp"

	// httpPollIntervalDefault is the suggested interval at which the http step
	// re-polls its URL while waiting for its success or failure criteria to be
	// met, absent an explicitly configured pollInterval.
	httpPollIntervalDefault = 30 * time.Second

	contentTypeHeader = "Content-Type"

	contentTypeJSON      = "application/json"
	contentTypeYAML      = "application/yaml"
	contentTypeYAMLAlt   = "text/yaml"
	contentTypeYAMLX     = "application/x-yaml"
	contentTypeTextPlain = "text/plain"
)

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:  stepKindHTTP,
			Value: newHTTPRequester,
		},
	)
}

// httpRequester is an implementation of the promotion.StepRunner interface that
// sends an HTTP request and processes the response.
type httpRequester struct {
	schemaLoader gojsonschema.JSONLoader
}

// newHTTPRequester returns an implementation of the promotion.StepRunner
// interface that sends an HTTP request and processes the response.
func newHTTPRequester(promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &httpRequester{schemaLoader: getConfigSchemaLoader(stepKindHTTP)}

}

// Run implements the promotion.StepRunner interface.
func (h *httpRequester) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := h.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return h.run(ctx, stepCtx, cfg)
}

// convert validates httpRequester configuration against a JSON schema and
// converts it into a stepconfig.HTTPConfig struct.
func (h *httpRequester) convert(cfg promotion.Config) (stepconfig.HTTPConfig, error) {
	return validateAndConvert[stepconfig.HTTPConfig](h.schemaLoader, cfg, stepKindHTTP)
}

func (h *httpRequester) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.HTTPConfig,
) (promotion.StepResult, error) {
	// Compile both criteria before sending the request, so that an expression
	// that does not compile is reported without the request being sent, and
	// even when the other one decides the outcome.
	successProgram, err := h.compileCriteria("success", cfg.SuccessExpression)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}
	failureProgram, err := h.compileCriteria("failure", cfg.FailureExpression)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	dl, err := h.prepareDownload(stepCtx, cfg)
	if err != nil {
		return promotion.StepResult{Status: statusForError(err)}, err
	}

	req, err := h.buildRequest(ctx, stepCtx, cfg)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			&promotion.TerminalError{Err: fmt.Errorf("error building HTTP request: %w", err)}
	}
	client, err := h.getClient(cfg)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			&promotion.TerminalError{Err: fmt.Errorf("error creating HTTP client: %w", err)}
	}
	// #nosec G704 -- The client is using a custom dialer that mitigates the worst
	// practical risks of SSRF by refusing to dial link-local addresses.
	resp, err := client.Do(req)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error sending HTTP request: %w", err)
	}
	defer resp.Body.Close()

	var env map[string]any
	if dl == nil {
		env, err = h.buildExprEnv(ctx, resp, cfg.ResponseContentType)
	} else {
		// The temporary file is kept only if dl.complete() moves it to outPath
		// below. Every other return discards it.
		defer dl.discard()
		env, err = h.buildDownloadEnv(ctx, resp, cfg.ResponseContentType, dl)
	}
	if err != nil {
		return promotion.StepResult{Status: statusForError(err)},
			fmt.Errorf("error building expression context from HTTP response: %w", err)
	}

	// Failure takes precedence over success, so evaluate the failure criteria
	// first and the success criteria only if they are not met. An error
	// response seldom has the shape a success expression expects, so
	// evaluating it then could fail and hide the failure.
	failureResult, err := h.evaluateCriteria("failure", failureProgram, env)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error evaluating failure criteria: %w", err)
	}

	var successResult *bool
	if failureResult == nil || !*failureResult {
		if successResult, err = h.evaluateCriteria("success", successProgram, env); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("error evaluating success criteria: %w", err)
		}
	}

	// Determine outcome based on criteria evaluation results
	switch {
	case failureResult != nil && *failureResult:
		// Failure criteria met: terminal failure. Optionally enrich the error
		// with a message extracted from the response.
		errorMessage, err := h.extractErrorMessageFromResponse(ctx, cfg, env)
		if err != nil {
			// Only a misconfigured (uncompilable) expression is surfaced here,
			// consistent with the success and failure expressions.
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
		}
		if errorMessage == "" {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusFailed},
				&promotion.TerminalError{Err: fmt.Errorf(
					"HTTP (%d) response met failure criteria",
					resp.StatusCode,
				)}
		}

		return promotion.StepResult{Status: kargoapi.PromotionStepStatusFailed},
			&promotion.TerminalError{Err: fmt.Errorf(
				"HTTP (%d) response met failure criteria: %q",
				resp.StatusCode,
				errorMessage,
			)}
	case successResult != nil && *successResult:
		// Success criteria met: success
		outputs, err := h.buildOutputs(cfg.Outputs, env)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("error extracting outputs from HTTP response: %w", err)
		}
		if err = dl.complete(); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
		}
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusSucceeded,
			Output: outputs,
		}, nil
	case successResult == nil && failureResult == nil:
		// Both criteria undefined: fall back to response code logic
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			// 2xx: success
			outputs, err := h.buildOutputs(cfg.Outputs, env)
			if err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("error extracting outputs from HTTP response: %w", err)
			}
			if err = dl.complete(); err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
			}
			return promotion.StepResult{
				Status: kargoapi.PromotionStepStatusSucceeded,
				Output: outputs,
			}, nil
		}
		// Non-2xx: retried failure (not terminal)
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusFailed}, nil
	default:
		// All other cases: running (polled)
		// This includes:
		// - Success unmet, failure undefined
		// - Success undefined, failure unmet
		// - Success unmet, failure unmet
		pollInterval, err := resolvePollInterval(cfg.PollInterval, httpPollIntervalDefault)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
		}
		return promotion.StepResult{
			Status:     kargoapi.PromotionStepStatusRunning,
			RetryAfter: &pollInterval,
		}, nil
	}
}

// statusForError returns the step status for an error that ends the step:
// Failed if the error is terminal, and Errored otherwise.
func statusForError(err error) kargoapi.PromotionStepStatus {
	if promotion.IsTerminal(err) {
		return kargoapi.PromotionStepStatusFailed
	}
	return kargoapi.PromotionStepStatusErrored
}

// httpDownload tracks the temporary file a response body is streamed to when
// the http step's outPath is set. Both paths are relative to root. The file is
// moved to outPath only if the step succeeds and is discarded otherwise.
type httpDownload struct {
	root     *os.Root
	outPath  string
	tempPath string
	moved    bool
}

// discard removes the temporary file unless it was moved to outPath. It is a
// no-op on a nil receiver or before a temporary file exists.
func (d *httpDownload) discard() {
	if d == nil || d.moved || d.tempPath == "" {
		return
	}
	_ = d.root.Remove(d.tempPath)
}

// complete moves the temporary file to outPath. It is a no-op on a nil
// receiver, so that callers need not distinguish plain requests.
func (d *httpDownload) complete() error {
	if d == nil {
		return nil
	}
	if err := replace(d.root, d.tempPath, d.outPath); err != nil {
		return fmt.Errorf("failed to move downloaded file to %s: %w", d.outPath, err)
	}
	d.moved = true
	return nil
}

// prepareDownload validates the destination when outPath is set and creates
// its parent directory. A file that already exists while allowOverwrite is
// false fails terminally before any request is sent. It returns nil when
// outPath is not set.
func (h *httpRequester) prepareDownload(
	stepCtx *promotion.StepContext,
	cfg stepconfig.HTTPConfig,
) (*httpDownload, error) {
	if cfg.OutPath == "" {
		return nil, nil
	}
	if stepCtx == nil {
		return nil, fmt.Errorf("cannot download to outPath %q without a step context", cfg.OutPath)
	}
	outPath, err := promotion.WorkspacePath(cfg.OutPath)
	if err != nil {
		return nil, err
	}
	if !cfg.AllowOverwrite {
		// Lstat rather than Stat, so that a dangling symlink counts as an
		// existing file instead of being replaced.
		_, err = stepCtx.Root.Lstat(outPath)
		switch {
		case err == nil:
			return nil, &promotion.TerminalError{Err: fmt.Errorf(
				"file already exists at %s and overwrite is not allowed", cfg.OutPath,
			)}
		case !os.IsNotExist(err):
			return nil, fmt.Errorf("error checking destination file: %w", err)
		}
	}
	if err = stepCtx.Root.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return nil, fmt.Errorf("failed to create destination directory: %w", err)
	}
	return &httpDownload{root: stepCtx.Root, outPath: outPath}, nil
}

// buildDownloadEnv streams the response body to a temporary file next to
// outPath and builds the expression env from it. A body over maxDownloadSize
// is a terminal failure: retrying would download the same body again. A body
// over maxResponseBytes is not parsed into response.body, so criteria for
// large downloads should use the status and headers, which are always set.
func (h *httpRequester) buildDownloadEnv(
	ctx context.Context,
	resp *http.Response,
	contentType string,
	dl *httpDownload,
) (map[string]any, error) {
	// Fail fast on a declared size over the cap, before downloading anything.
	if resp.ContentLength > maxDownloadSize {
		return nil, &promotion.TerminalError{Err: fmt.Errorf(
			"response exceeds download limit of %d bytes", maxDownloadSize,
		)}
	}

	tempPath, size, err := streamResponseToTempFile(
		ctx,
		dl.root,
		resp.Body,
		filepath.Dir(dl.outPath),
		downloadTempPattern,
	)
	if err != nil {
		return nil, err
	}
	dl.tempPath = tempPath

	var bodyBytes []byte
	if size > maxResponseBytes {
		logging.LoggerFromContext(ctx).Debug(
			"downloaded response body exceeds parse limit; leaving response.body empty",
			"size", size,
			"limit", maxResponseBytes,
		)
	} else if bodyBytes, err = dl.root.ReadFile(tempPath); err != nil {
		return nil, fmt.Errorf("error reading downloaded response body: %w", err)
	}

	return h.buildExprEnvFromBytes(
		ctx,
		resp.StatusCode,
		resp.Header,
		bodyBytes,
		contentType,
	)
}

// streamResponseToTempFile streams r to a new temporary file in dir, a
// directory relative to root, capped at maxDownloadSize. It returns the
// file's path relative to root and its size. Exceeding the cap is a terminal
// failure. The file is removed on any error; on success the caller owns it.
func streamResponseToTempFile(
	ctx context.Context,
	root *os.Root,
	r io.Reader,
	dir string,
	pattern string,
) (string, int64, error) {
	tempFile, tempPath, err := createTempFile(root, dir, pattern)
	if err != nil {
		return "", 0, fmt.Errorf("failed to create temporary file: %w", err)
	}
	// Decide whether to keep the file with a local rather than the results,
	// which every error return resets before deferred functions run.
	keep := false
	defer func() {
		_ = tempFile.Close()
		if !keep {
			_ = root.Remove(tempPath)
		}
	}()

	buf := downloadBufferPool.Get().([]byte) // nolint:forcetypeassert
	defer func() {
		clear(buf)
		downloadBufferPool.Put(buf) // nolint:staticcheck
	}()

	limitedReader := io.LimitReader(r, maxDownloadSize)
	var size int64
	for {
		select {
		case <-ctx.Done():
			return "", 0, fmt.Errorf("download canceled: %w", ctx.Err())
		default:
		}
		n, readErr := limitedReader.Read(buf)
		if n > 0 {
			if _, err = tempFile.Write(buf[:n]); err != nil {
				return "", 0, fmt.Errorf("failed to write to temporary file: %w", err)
			}
			size += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", 0, fmt.Errorf("failed to read response body: %w", readErr)
		}
	}

	if size == maxDownloadSize {
		// The body may be larger than the cap; probe for one more byte.
		var probe [1]byte
		n, probeErr := r.Read(probe[:])
		if probeErr != nil && probeErr != io.EOF {
			return "", 0, fmt.Errorf("failed to check for additional content: %w", probeErr)
		}
		if n > 0 {
			return "", 0, &promotion.TerminalError{Err: fmt.Errorf(
				"response exceeds download limit of %d bytes", maxDownloadSize,
			)}
		}
	}

	if err = tempFile.Close(); err != nil {
		return "", 0, fmt.Errorf("failed to close temporary file: %w", err)
	}

	keep = true
	return tempPath, size, nil
}

// compileCriteria compiles a success or failure criteria expression, named by
// kind, returning a terminal error if it does not compile. If the expression is
// not defined, it returns a nil program.
func (h *httpRequester) compileCriteria(
	kind string,
	expression string,
) (*vm.Program, error) {
	if expression == "" {
		return nil, nil
	}
	program, err := expr.Compile(expression)
	if err != nil {
		return nil, &promotion.TerminalError{
			Err: fmt.Errorf("error compiling %s expression %q: %w", kind, expression, err),
		}
	}
	return program, nil
}

// evaluateCriteria evaluates a compiled success or failure criteria expression,
// named by kind. If the program is nil, meaning the expression is not defined,
// it returns a nil result.
func (h *httpRequester) evaluateCriteria(
	kind string,
	program *vm.Program,
	env map[string]any,
) (*bool, error) {
	if program == nil {
		return nil, nil
	}

	resultAny, err := expr.Run(program, env)
	if err != nil {
		return nil, fmt.Errorf(
			"error evaluating %s expression %q: %w",
			kind, program.Source().String(), err,
		)
	}
	if result, ok := resultAny.(bool); ok {
		return &result, nil
	}
	return nil, fmt.Errorf(
		"%s expression %q did not evaluate to a boolean (got %T)",
		kind, program.Source().String(), resultAny,
	)
}

// extractErrorMessageFromResponse evaluates the error expression, if defined,
// returning the message it extracts from the response. The cases are
// distinguished as follows:
//
//   - No expression defined: returns an empty string and no error.
//   - Compilation error: returns a TerminalError, consistent with the success
//     and failure expressions, since an uncompilable expression is a
//     misconfiguration the user must fix.
//   - Evaluation error: best-effort, since the response may not be shaped as the
//     expression expects. Logs at debug level and returns an empty string so the
//     caller falls back to the default error message.
//   - Nil or non-string result: expected (e.g. nil coalescing that finds no
//     matching field). Returns an empty string so the caller falls back.
func (h *httpRequester) extractErrorMessageFromResponse(
	ctx context.Context,
	cfg stepconfig.HTTPConfig,
	env map[string]any,
) (string, error) {
	if cfg.ErrorExpression == "" {
		return "", nil
	}

	program, err := expr.Compile(cfg.ErrorExpression)
	if err != nil {
		return "", &promotion.TerminalError{
			Err: fmt.Errorf("error compiling error expression %q: %w", cfg.ErrorExpression, err),
		}
	}
	errorAny, err := expr.Run(program, env)
	if err != nil {
		logging.LoggerFromContext(ctx).Debug(
			"error evaluating error expression for HTTP response",
			"expression", cfg.ErrorExpression,
			"error", err,
		)
		return "", nil
	}
	errorMessage, _ := errorAny.(string)
	return errorMessage, nil
}

func (h *httpRequester) buildRequest(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.HTTPConfig,
) (*http.Request, error) {
	method := cfg.Method
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader = strings.NewReader(cfg.Body)
	if cfg.BodyFromFile != "" {
		if stepCtx == nil {
			return nil, fmt.Errorf("cannot read bodyFromFile %q without a step context", cfg.BodyFromFile)
		}
		bodyPath, err := promotion.WorkspacePath(cfg.BodyFromFile)
		if err != nil {
			return nil, fmt.Errorf("could not read bodyFromFile %q: %w", cfg.BodyFromFile, err)
		}
		bodyFile, err := stepCtx.Root.Open(bodyPath)
		if err != nil {
			return nil, fmt.Errorf("could not read bodyFromFile %q: %w", cfg.BodyFromFile, err)
		}
		defer bodyFile.Close()
		bodyBytes, err := kargoio.LimitRead(bodyFile, maxResponseBytes)
		if err != nil {
			return nil, fmt.Errorf("could not read bodyFromFile %q: %w", cfg.BodyFromFile, err)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(
		ctx,
		method,
		cfg.URL,
		bodyReader,
	)
	if err != nil {
		return nil, fmt.Errorf("error creating HTTP request: %w", err)
	}
	for _, header := range cfg.Headers {
		req.Header.Add(header.Name, header.Value)
	}
	if len(cfg.QueryParams) > 0 {
		q := req.URL.Query()
		for _, queryParam := range cfg.QueryParams {
			q.Add(queryParam.Name, queryParam.Value)
		}
		req.URL.RawQuery = q.Encode()
	}
	return req, nil
}

func (h *httpRequester) getClient(cfg stepconfig.HTTPConfig) (*http.Client, error) {
	httpTransport := cleanhttp.DefaultTransport()
	kargonet.HardenTransport(httpTransport, nil)
	if cfg.InsecureSkipTLSVerify {
		httpTransport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // nolint: gosec
		}
	}
	timeout := requestTimeoutDefault
	if cfg.OutPath != "" {
		timeout = downloadModeTimeoutDefault
	}
	if cfg.Timeout != "" {
		var err error
		if timeout, err = time.ParseDuration(cfg.Timeout); err != nil {
			// Input is validated, so this really should not happen
			return nil, fmt.Errorf("error parsing timeout: %w", err)
		}
	}
	if cfg.Proxy != "" {
		proxyURL, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("error parsing proxy URL: %w", err)
		}
		httpTransport.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{
		Transport: httpTransport,
		Timeout:   timeout,
	}, nil
}

func (h *httpRequester) buildExprEnv(
	ctx context.Context,
	resp *http.Response,
	contentType string,
) (map[string]any, error) {
	// Early check of Content-Length if available
	if contentLength := resp.ContentLength; contentLength > maxResponseBytes {
		return nil, fmt.Errorf("response body size %d exceeds limit of %d bytes", contentLength, maxResponseBytes)
	}

	// Read the response body up to the maximum allowed size
	bodyBytes, err := kargoio.LimitRead(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}

	return h.buildExprEnvFromBytes(
		ctx,
		resp.StatusCode,
		resp.Header,
		bodyBytes,
		contentType,
	)
}

// buildExprEnvFromBytes builds the expression env from an already read
// response body. Plain requests and downloads share it so that both parse
// responses the same way. An empty bodyBytes leaves response.body an empty
// map.
func (h *httpRequester) buildExprEnvFromBytes(
	ctx context.Context,
	statusCode int,
	header http.Header,
	bodyBytes []byte,
	contentType string,
) (map[string]any, error) {
	// TODO(hidde): It has proven to be difficult to figure out why a HTTP step
	// fails or is not working as expected. To remediate this, we log the
	// response body and headers at trace level. This is a temporary solution
	// until we have a better way to present this information to the user, e.g.
	// as part of the step output or error message.
	logging.LoggerFromContext(ctx).Trace(
		"HTTP request response",
		"status", statusCode,
		"header", header,
		"body", string(bodyBytes),
	)

	response := map[string]any{
		// TODO(krancour): Casting as an int64 is a short-term fix here because
		// deep copy of the output map will panic if any value is an int. This is
		// a near-term fix and a better solution will be PR'ed soon.
		"status":  int64(statusCode),
		"header":  header.Get,
		"headers": header,
		"body":    map[string]any{},
	}

	if contentType == "" {
		contentType, _, _ = mime.ParseMediaType(header.Get(contentTypeHeader))
	}

	if len(bodyBytes) > 0 {
		parseMode := h.determineResponseParseMode(contentType)

		switch parseMode {
		case httpParseModeJSON:
			if contentType != contentTypeJSON {
				if !json.Valid(bodyBytes) {
					logging.LoggerFromContext(ctx).Debug(
						"unrecognized content type is not valid JSON, ignoring response body",
						"contentType", contentType,
					)
					break
				}
			}
			var parsedBody any
			if err := json.Unmarshal(bodyBytes, &parsedBody); err != nil {
				return nil, fmt.Errorf("failed to parse JSON response: %w", err)
			}
			response["body"] = parsedBody
		case httpParseModeYAML:
			var parsedBody any
			if err := yaml.Unmarshal(bodyBytes, &parsedBody); err != nil {
				return nil, fmt.Errorf("failed to parse YAML response: %w", err)
			}
			response["body"] = parsedBody
		case httpParseModeText:
			response["body"] = string(bodyBytes)
		}
	}

	return map[string]any{
		"response": response,
	}, nil
}

func (h *httpRequester) buildOutputs(
	outputExprs []stepconfig.HTTPOutput,
	env map[string]any,
) (map[string]any, error) {
	outputs := make(map[string]any, len(outputExprs))
	for _, output := range outputExprs {
		program, err := expr.Compile(output.FromExpression)
		if err != nil {
			return nil, &promotion.TerminalError{
				Err: fmt.Errorf("error compiling output expression %q: %w", output.Name, err),
			}
		}
		if outputs[output.Name], err = expr.Run(program, env); err != nil {
			return nil, fmt.Errorf("error evaluating output expression %q: %w", output.Name, err)
		}
	}
	return outputs, nil
}

// httpResponseParseMode identifies how an HTTP response should be parsed.
type httpResponseParseMode string

const (
	httpParseModeJSON httpResponseParseMode = "JSON"
	httpParseModeYAML httpResponseParseMode = "YAML"
	httpParseModeText httpResponseParseMode = "text"
)

// determineResponseParseMode determines how to parse the response body based on
// the provided MIME media type.
func (h *httpRequester) determineResponseParseMode(contentType string) httpResponseParseMode {
	switch {
	case strings.EqualFold(contentType, contentTypeJSON):
		return httpParseModeJSON
	case strings.EqualFold(contentType, contentTypeYAML),
		strings.EqualFold(contentType, contentTypeYAMLAlt),
		strings.EqualFold(contentType, contentTypeYAMLX):
		return httpParseModeYAML
	case strings.EqualFold(contentType, contentTypeTextPlain):
		return httpParseModeText
	default:
		// Fallback: try to parse as JSON
		return httpParseModeJSON
	}
}
