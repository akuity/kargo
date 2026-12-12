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
			Phase: kargoapi.PromotionPhaseSucceeded,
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
	failed := promoted.DeepCopy()
	failed.Name = "promo-2"
	failed.Status.Phase = kargoapi.PromotionPhaseFailed
	targetAware := newStage(promoted)
	targetAware.Spec.Targets = &kargoapi.StageTargets{}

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
				name:          "target-aware stage",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, targetAware),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getStageLiveDiffResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Contains(t, resp.Reason, "targets")
					require.Empty(t, resp.Applications)
				},
			},
			{
				name:          "last promotion did not succeed",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(failed)),
				serverSetup: func(t *testing.T, s *server) {
					s.liveDiffer = &fakeDiffer{fn: func(livediff.Request) (livediff.ApplicationDiff, error) {
						t.Fatal("a failed Promotion must not be compared")
						return livediff.ApplicationDiff{}, nil
					}}
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getStageLiveDiffResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Equal(t, "promo-2", resp.Promotion)
					require.Contains(t, resp.Reason, "did not succeed (Failed)")
					require.Empty(t, resp.Applications)
				},
			},
			{
				name:          "differ error affects only its application",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, newStage(promoted)),
				serverSetup: func(_ *testing.T, s *server) {
					s.liveDiffer = &fakeDiffer{fn: func(req livediff.Request) (livediff.ApplicationDiff, error) {
						if req.Application.Name == "app-1" {
							return livediff.ApplicationDiff{}, errors.New("boom")
						}
						return livediff.ApplicationDiff{
							Name:      req.Application.Name,
							Namespace: req.Application.Namespace,
							Resources: []livediff.ResourceDiff{
								{Name: "a", Status: livediff.ResourceStatusDrifted},
							},
						}, nil
					}}
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					var resp getStageLiveDiffResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
					require.Len(t, resp.Applications, 2)
					require.Equal(t, "app-1", resp.Applications[0].Name)
					require.Equal(t, "boom", resp.Applications[0].Error)
					require.Empty(t, resp.Applications[1].Error)
					require.Equal(t, liveDiffSummary{
						Total:   1,
						Drifted: 1,
						Errors:  1,
					}, resp.Summary)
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
					require.Empty(t, resp.Reason)
					// An Application that could not be compared is reported, and
					// the request still succeeds.
					require.Equal(t, "not supported", resp.Applications[1].Error)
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
