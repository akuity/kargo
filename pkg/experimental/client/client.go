// Package client wraps the generated Kargo API client
// (pkg/x/client/generated) with calls that return response bodies as they
// are, or decoded into Kargo's own API types rather than the generated
// models. It is experimental: nothing in it is stable.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	kargogen "github.com/akuity/kargo/pkg/x/client/generated"
)

// Client is the generated API client, every call of which stays available,
// plus calls returning raw response bodies. Those are made with the generated
// client's configuration: its server, HTTP client, default headers (which
// carry the credential) and user agent.
type Client struct {
	*kargogen.APIClient
}

// New wraps the generated API client.
func New(apiClient *kargogen.APIClient) *Client {
	return &Client{APIClient: apiClient}
}

// StatusError is returned for a response with a status of 300 or above. Body
// is the response body, which carries the server's explanation.
type StatusError struct {
	StatusCode int
	Status     string
	Body       []byte
}

func (e *StatusError) Error() string {
	if len(e.Body) == 0 {
		return e.Status
	}
	return fmt.Sprintf("%s: %s", e.Status, e.Body)
}

// GetFreightOptions narrows how GetFreight and GetFreightRaw find a piece of
// Freight. Without them, it is found by name or alias. The server refuses
// both at once.
type GetFreightOptions struct {
	// NameOnly finds the Freight by its name only.
	NameOnly bool
	// AliasOnly finds the Freight by its alias only.
	AliasOnly bool
}

// GetFreightRaw gets a piece of Freight, by name or alias, and returns the
// response body -- the Freight as JSON -- without parsing it. opts may be
// nil.
func (c *Client) GetFreightRaw(
	ctx context.Context,
	project string,
	freightNameOrAlias string,
	opts *GetFreightOptions,
) ([]byte, error) {
	query := map[string]string{}
	if opts != nil && opts.NameOnly {
		query["nameOnly"] = "true"
	}
	if opts != nil && opts.AliasOnly {
		query["aliasOnly"] = "true"
	}
	_, body, err := c.doRaw(
		ctx,
		http.MethodGet,
		"/v1beta1/projects/"+url.PathEscape(project)+
			"/freight/"+url.PathEscape(freightNameOrAlias),
		query,
		nil,
	)
	return body, err
}

// GetFreight gets a piece of Freight, by name or alias, decoded from the
// response body into the API type. opts may be nil.
func (c *Client) GetFreight(
	ctx context.Context,
	project string,
	freightNameOrAlias string,
	opts *GetFreightOptions,
) (*kargoapi.Freight, error) {
	body, err := c.GetFreightRaw(ctx, project, freightNameOrAlias, opts)
	if err != nil {
		return nil, err
	}
	freight := &kargoapi.Freight{}
	if err = json.Unmarshal(body, freight); err != nil {
		return nil, fmt.Errorf("error decoding Freight: %w", err)
	}
	return freight, nil
}

// createFreightRequest is copied from pkg/server/create_freight.go.

// createFreightRequest is the request body for creating a piece of Freight.
type createFreightRequest struct {
	// Freight is the Freight resource to create. Its namespace is overridden with
	// the Project from the request path.
	Freight *kargoapi.Freight `json:"freight"`
	// Metadata is optional status metadata to record on the Freight. Each key is
	// set only if absent (fill-if-missing), so re-creating an already-existing
	// piece of Freight never overwrites metadata already recorded for it.
	Metadata map[string]apiextensionsv1.JSON `json:"metadata,omitempty"`
} // @name CreateFreightRequest

// CreateFreightRaw creates a piece of Freight in the Project from the request
// body, which is sent as it is: a createFreightRequest as JSON. It returns
// the response body -- the Freight as JSON -- without parsing it, and whether
// the Freight was created rather than already existing.
func (c *Client) CreateFreightRaw(
	ctx context.Context,
	project string,
	body []byte,
) ([]byte, bool, error) {
	status, respBody, err := c.doRaw(
		ctx,
		http.MethodPost,
		"/v1beta1/projects/"+url.PathEscape(project)+"/freight",
		nil,
		body,
	)
	if err != nil {
		return nil, false, err
	}
	return respBody, status == http.StatusCreated, nil
}

// CreateFreight creates a piece of Freight in the Project, recording the
// metadata, which may be nil, on it. It returns the stored Freight and
// whether it was created rather than already existing.
func (c *Client) CreateFreight(
	ctx context.Context,
	project string,
	freight *kargoapi.Freight,
	metadata map[string]apiextensionsv1.JSON,
) (*kargoapi.Freight, bool, error) {
	body, err := json.Marshal(createFreightRequest{
		Freight:  freight,
		Metadata: metadata,
	})
	if err != nil {
		return nil, false, fmt.Errorf("error encoding request: %w", err)
	}
	respBody, created, err := c.CreateFreightRaw(ctx, project, body)
	if err != nil {
		return nil, false, err
	}
	stored := &kargoapi.Freight{}
	if err = json.Unmarshal(respBody, stored); err != nil {
		return nil, false, fmt.Errorf("error decoding Freight: %w", err)
	}
	return stored, created, nil
}

// doRaw makes a request of the path, with the query string parameters, on
// the configuration's first server. The request body, if not nil, is sent as
// it is, as JSON. It returns the response's status code and its body as it
// is.
func (c *Client) doRaw(
	ctx context.Context,
	method string,
	path string,
	query map[string]string,
	body []byte,
) (int, []byte, error) {
	cfg := c.GetConfig()
	if len(cfg.Servers) == 0 {
		return 0, nil, errors.New("no server configured")
	}
	reqURL := cfg.Servers[0].URL + path
	if len(query) > 0 {
		values := url.Values{}
		for key, value := range query {
			values.Set(key, value)
		}
		reqURL += "?" + values.Encode()
	}
	var reqBody io.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reqBody)
	if err != nil {
		return 0, nil, fmt.Errorf("error creating request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if cfg.UserAgent != "" {
		req.Header.Set("User-Agent", cfg.UserAgent)
	}
	for header, value := range cfg.DefaultHeader {
		req.Header.Add(header, value)
	}
	// A credential may also be given by the context, as the generated client
	// allows.
	if keys, ok := ctx.Value(kargogen.ContextAPIKeys).(map[string]kargogen.APIKey); ok {
		if key, ok := keys["BearerAuth"]; ok {
			value := key.Key
			if key.Prefix != "" {
				value = key.Prefix + " " + key.Key
			}
			req.Header.Set("Authorization", value)
		}
	}

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("error making request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("error reading response body: %w", err)
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return 0, nil, &StatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
			Body:       respBody,
		}
	}
	return resp.StatusCode, respBody, nil
}
