package freightstore

import (
	"encoding/json"
	"fmt"
	"strconv"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

// Freight is a stored piece of Freight: its row and its records of the
// Stages it is currently in, has been verified in, and has been approved
// for.
type Freight struct {
	database.FreightRow
	FreightStages []database.FreightStageRow
}

// artifactsData is the JSON rendering of a piece of Freight's artifacts kept
// in its row's artifacts_data. A kind of artifact the Freight has none of is
// left out.
type artifactsData struct {
	Commits   []kargoapi.GitCommit         `json:"commits,omitempty"`
	Images    []kargoapi.Image             `json:"images,omitempty"`
	Charts    []kargoapi.Chart             `json:"charts,omitempty"`
	Artifacts []kargoapi.ArtifactReference `json:"artifacts,omitempty"`
}

// ToAPI presents a stored piece of Freight as the Freight resource the API
// serves.
func toAPI(freight Freight) (*kargoapi.Freight, error) {
	var artifacts artifactsData
	if err := json.Unmarshal([]byte(freight.ArtifactsData), &artifacts); err != nil {
		return nil, fmt.Errorf("error decoding artifacts of Freight %q: %w", freight.Name, err)
	}
	var metadata map[string]apiextensionsv1.JSON
	if len(freight.Metadata) > 0 {
		if err := json.Unmarshal(freight.Metadata, &metadata); err != nil {
			return nil, fmt.Errorf("error decoding metadata of Freight %q: %w", freight.Name, err)
		}
	}
	if len(metadata) == 0 {
		metadata = nil
	}
	var alias string
	if freight.Alias != nil {
		alias = *freight.Alias
	}
	var deleteTimestamp *metav1.Time
	if freight.DeletedAt != nil {
		deleteTimestamp = &metav1.Time{Time: *freight.DeletedAt}
	}

	currentStages := map[string]kargoapi.CurrentStage{}
	verifiedStages := map[string]kargoapi.VerifiedStage{}
	approvedStages := map[string]kargoapi.ApprovedStage{}

	for _, freightStage := range freight.FreightStages {
		if freightStage.CurrentSince != nil {
			currentStages[freightStage.StageName] = kargoapi.CurrentStage{
				Since: &metav1.Time{Time: *freightStage.CurrentSince}}
		}
		if freightStage.VerifiedAt != nil {
			verifiedStage := kargoapi.VerifiedStage{
				VerifiedAt: &metav1.Time{Time: *freightStage.VerifiedAt}}
			if freightStage.LongestSoak != 0 {
				verifiedStage.LongestCompletedSoak = &metav1.Duration{Duration: freightStage.LongestSoak}
			}

			verifiedStages[freightStage.StageName] = verifiedStage
		}
		if freightStage.ApprovedAt != nil {
			approvedStages[freightStage.StageName] = kargoapi.ApprovedStage{
				ApprovedAt: &metav1.Time{Time: *freightStage.ApprovedAt}}
		}
	}

	// Watch mechanisms rely on resourceVersion to order ADDED and MODIFIED events.
	// TODO: this needs to be removed together with using ObjectMeta in Freight when
	// transitioning to different API types
	resourceVersion := strconv.FormatInt(freight.UpdatedAt.UTC().UnixMicro(), 10)
	// This is for convenience in testing mostly.
	if freight.UpdatedAt.IsZero() {
		resourceVersion = ""
	}

	return &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         freight.ProjectName,
			Name:              freight.Name,
			UID:               types.UID(freight.ID.String()),
			CreationTimestamp: metav1.Time{Time: freight.CreatedAt},
			DeletionTimestamp: deleteTimestamp,
			ResourceVersion:   resourceVersion,
		},
		Alias:        alias,
		DiscoveredAt: &metav1.Time{Time: freight.DiscoveredAt},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKind(freight.OriginKind),
			Name: freight.OriginName,
		},
		Commits:   artifacts.Commits,
		Images:    artifacts.Images,
		Charts:    artifacts.Charts,
		Artifacts: artifacts.Artifacts,
		Status: kargoapi.FreightStatus{
			CurrentlyIn: mapOrNil(currentStages),
			VerifiedIn:  mapOrNil(verifiedStages),
			ApprovedFor: mapOrNil(approvedStages),
			Metadata:    metadata,
		},
	}, nil
}

func mapOrNil[T any](m map[string]T) map[string]T {
	if len(m) == 0 {
		return nil
	}
	return m
}
