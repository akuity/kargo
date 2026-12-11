package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/livediff"
	"github.com/akuity/kargo/pkg/server/config"
)

type fakeDiffer struct {
	reqs []livediff.Request
	fn   func(livediff.Request) (livediff.ApplicationDiff, error)
}

func (f *fakeDiffer) Diff(
	_ context.Context,
	req livediff.Request,
) (livediff.ApplicationDiff, error) {
	f.reqs = append(f.reqs, req)
	return f.fn(req)
}

func Test_server_getStageLiveDiff(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	newStage := func(lastPromo *kargoapi.PromotionReference) *kargoapi.Stage {
		return &kargoapi.Stage{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testProject.Name,
				Name:      "fake-stage",
			},
			Status: kargoapi.StageStatus{LastPromotion: lastPromo},
		}
	}
	promoted := &kargoapi.PromotionReference{
		Name:    "promo-1",
		Freight: &kargoapi.FreightReference{Name: "freight-1"},
		Status: &kargoapi.PromotionStatus{
			HealthChecks: []kargoapi.HealthCheckStep{
				{
					Uses:   "some-other-check",
					Config: &apiextensionsv1.JSON{Raw: []byte(`{"apps":[{"name":"nope"}]}`)},
				},
				{
					Uses: argocdUpdateHealthCheck,
					Config: &apiextensionsv1.JSON{Raw: []byte(
						`{"apps":[{"name":"app-1","desiredRevisions":["sha-1"]},` +
							`{"name":"app-2","namespace":"other"}]}`,
					)},
				},
			},
		},
	}
	url := "/v1beta1/projects/" + testProject.Name + "/stages/fake-stage/live-diff"
	enabled := &config.ServerConfig{LiveDiffEnabled: true}

	differ := &fakeDiffer{fn: func(req livediff.Request) (livediff.ApplicationDiff, error) {
		res := livediff.ApplicationDiff{
			Name:      req.Application.Name,
			Namespace: req.Application.Namespace,
		}
		if req.Application.Name == "app-1" {
			res.Resources = []livediff.ResourceDiff{
				{Name: "a", Status: livediff.ResourceStatusSynced},
				{Name: "b", Status: livediff.ResourceStatusDrifted},
				{Name: "c", Status: livediff.ResourceStatusMissing},
			}
		} else {
			res.Error = "not supported"
		}
		return res, nil
	}}

	testRESTEndpoint(
		t, enabled,
		http.MethodGet,
		url,
		[]restTestCase{
			{
				name:          "feature disabled",
				serverConfig:  &config.ServerConfig{},
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(nil)),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotImplemented, w.Code)
				},
			},
			{
				name:          "stage does not exist",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:          "stage never promoted",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(nil)),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getStageLiveDiffResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Empty(t, resp.Freight)
					require.Empty(t, resp.Applications)
				},
			},
			{
				name:          "differ error",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(promoted)),
				serverSetup: func(_ *testing.T, s *server) {
					s.liveDiffer = &fakeDiffer{fn: func(livediff.Request) (livediff.ApplicationDiff, error) {
						return livediff.ApplicationDiff{}, errors.New("boom")
					}}
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:          "success",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(promoted)),
				serverSetup: func(_ *testing.T, s *server) {
					s.liveDiffer = differ
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getStageLiveDiffResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Equal(t, "freight-1", resp.Freight)
					require.Equal(t, "promo-1", resp.Promotion)
					require.Len(t, resp.Applications, 2)
					require.Equal(t, liveDiffSummary{
						Total:   3,
						Synced:  1,
						Drifted: 1,
						Missing: 1,
						Errors:  1,
					}, resp.Summary)

					require.Len(t, differ.reqs, 2)
					stageKey := types.NamespacedName{Namespace: testProject.Name, Name: "fake-stage"}
					require.Equal(t, livediff.Request{
						Stage:            stageKey,
						Application:      types.NamespacedName{Namespace: "argocd", Name: "app-1"},
						DesiredRevisions: []string{"sha-1"},
					}, differ.reqs[0])
					require.Equal(t, livediff.Request{
						Stage:       stageKey,
						Application: types.NamespacedName{Namespace: "other", Name: "app-2"},
					}, differ.reqs[1])
				},
			},
		},
	)
}
