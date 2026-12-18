package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"connectrpc.com/connect"
	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	sigyaml "sigs.k8s.io/yaml"

	svcv1alpha1 "github.com/akuity/kargo/api/service/v1alpha1"
	libhttp "github.com/akuity/kargo/pkg/http"
)

func (s *server) DeleteResource(
	ctx context.Context,
	req *connect.Request[svcv1alpha1.DeleteResourceRequest],
) (*connect.Response[svcv1alpha1.DeleteResourceResponse], error) {
	projects, otherResources, err := splitYAML(req.Msg.GetManifest())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("parse manifest: %w", err))
	}
	resources := append(otherResources, projects...)
	res := make([]*svcv1alpha1.DeleteResourceResult, 0, len(resources))
	for _, r := range resources {
		resource := r // Avoid implicit memory aliasing
		deleteResult := s.deleteResourceProto(ctx, &resource)
		if deleteResult.GetError() != "" && len(resources) == 1 {
			return nil, errors.New(deleteResult.GetError())
		}
		res = append(res, deleteResult)
	}
	return &connect.Response[svcv1alpha1.DeleteResourceResponse]{
		Msg: &svcv1alpha1.DeleteResourceResponse{
			Results: res,
		},
	}, nil
}

func (s *server) deleteResourceProto(
	ctx context.Context,
	obj *unstructured.Unstructured,
) *svcv1alpha1.DeleteResourceResult {
	if obj.GroupVersionKind() == secretGVK && !s.cfg.SecretManagementEnabled {
		return &svcv1alpha1.DeleteResourceResult{
			Result: &svcv1alpha1.DeleteResourceResult_Error{
				Error: errSecretManagementDisabled.Error(),
			},
		}
	}

	var opts []client.DeleteOption
	if obj.GroupVersionKind() == secretGVK {
		var err error
		if opts, err = s.secretDeleteOptions(ctx, obj); err != nil {
			return &svcv1alpha1.DeleteResourceResult{
				Result: &svcv1alpha1.DeleteResourceResult_Error{
					Error: err.Error(),
				},
			}
		}
	}
	if err := s.client.Delete(ctx, obj, opts...); err != nil {
		return &svcv1alpha1.DeleteResourceResult{
			Result: &svcv1alpha1.DeleteResourceResult_Error{
				Error: fmt.Errorf("delete resource: %w", err).Error(),
			},
		}
	}

	deletedManifest, err := sigyaml.Marshal(obj)
	if err != nil {
		return &svcv1alpha1.DeleteResourceResult{
			Result: &svcv1alpha1.DeleteResourceResult_Error{
				Error: fmt.Errorf("marshal deleted manifest: %w", err).Error(),
			},
		}
	}
	return &svcv1alpha1.DeleteResourceResult{
		Result: &svcv1alpha1.DeleteResourceResult_DeletedResourceManifest{
			DeletedResourceManifest: deletedManifest,
		},
	}
}

type deleteResourceResponse struct {
	Results []deleteResourceResult `json:"results,omitempty"`
} // @name DeleteResourceResponse

type deleteResourceResult struct {
	DeletedResourceManifest map[string]any `json:"deletedResourceManifest,omitempty"`
	Error                   string         `json:"error,omitempty"`
} // @name DeleteResourceResult

// @id DeleteResource
// @Summary Delete resources
// @Description Delete one or more Kargo resources using namespaces and names
// @Description obtained from YAML or JSON manifests.
// @Tags Resources
// @Security BearerAuth
// @Accept text/plain
// @Produce json
// @Param manifest body string true "YAML or JSON manifest(s)"
// @Success 200 {object} deleteResourceResponse
// @Router /v1beta1/resources [delete]
func (s *server) deleteResources(c *gin.Context) {
	ctx := c.Request.Context()

	// Note that there's middleware in place that limits the body size, which is
	// why we're not defensive about that here.
	manifest, err := io.ReadAll(c.Request.Body)
	if err != nil {
		_ = c.Error(libhttp.Error(err, http.StatusBadRequest))
		return
	}

	projects, otherResources, err := splitYAML(manifest)
	if err != nil {
		_ = c.Error(libhttp.Error(err, http.StatusBadRequest))
		return
	}
	// Delete other resources first, then projects
	resources := append(otherResources, projects...)

	if len(resources) == 0 {
		_ = c.Error(libhttp.ErrorStr(
			"no resources found in request body",
			http.StatusBadRequest,
		))
		return
	}

	results := make([]deleteResourceResult, 0, len(resources))
	for _, r := range resources {
		resource := r // Avoid implicit memory aliasing
		result, err := s.deleteResource(ctx, &resource)
		if err != nil && len(resources) == 1 {
			_ = c.Error(err)
			return
		}
		results = append(results, result)
	}

	c.JSON(http.StatusOK, deleteResourceResponse{Results: results})
}

func (s *server) deleteResource(
	ctx context.Context,
	obj *unstructured.Unstructured,
) (deleteResourceResult, error) {
	if obj.GroupVersionKind() == secretGVK && !s.cfg.SecretManagementEnabled {
		return deleteResourceResult{
			Error: errSecretManagementDisabled.Error(),
		}, errSecretManagementDisabled
	}
	var opts []client.DeleteOption
	if obj.GroupVersionKind() == secretGVK {
		var err error
		if opts, err = s.secretDeleteOptions(ctx, obj); err != nil {
			return deleteResourceResult{Error: err.Error()}, err
		}
	}
	if err := s.client.Delete(ctx, obj, opts...); err != nil {
		return deleteResourceResult{
			Error: fmt.Errorf("delete resource: %w", err).Error(),
		}, err
	}
	return deleteResourceResult{DeletedResourceManifest: obj.Object}, nil
}
