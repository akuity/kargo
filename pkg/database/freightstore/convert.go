package freightstore

import (
	"encoding/json"
	"fmt"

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
	CurrentStages  []database.FreightCurrentStageRow
	VerifiedStages []database.FreightVerifiedStageRow
	ApprovedStages []database.FreightApprovedStageRow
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
// serves. The row's id is the UID. Of the metadata, only the namespace, name
// and UID are set: the database keeps no labels or annotations, and nothing
// that tracks the row's versions.
func ToAPI(freight Freight) (*kargoapi.Freight, error) {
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
	return &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         freight.ProjectName,
			Name:              freight.Name,
			UID:               types.UID(freight.ID.String()),
			CreationTimestamp: metav1.Time{Time: freight.CreatedAt},
			DeletionTimestamp: deleteTimestamp,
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
			CurrentlyIn: currentlyIn(freight.CurrentStages),
			VerifiedIn:  verifiedIn(freight.VerifiedStages),
			ApprovedFor: approvedFor(freight.ApprovedStages),
			Metadata:    metadata,
		},
	}, nil
}

func currentlyIn(rows []database.FreightCurrentStageRow) map[string]kargoapi.CurrentStage {
	if len(rows) == 0 {
		return nil
	}
	stages := make(map[string]kargoapi.CurrentStage, len(rows))
	for _, row := range rows {
		stages[row.StageName] = kargoapi.CurrentStage{Since: &metav1.Time{Time: row.Since}}
	}
	return stages
}

func verifiedIn(rows []database.FreightVerifiedStageRow) map[string]kargoapi.VerifiedStage {
	if len(rows) == 0 {
		return nil
	}
	stages := make(map[string]kargoapi.VerifiedStage, len(rows))
	for _, row := range rows {
		stage := kargoapi.VerifiedStage{VerifiedAt: &metav1.Time{Time: row.VerifiedAt}}
		if row.LongestSoak != nil {
			stage.LongestCompletedSoak = &metav1.Duration{Duration: *row.LongestSoak}
		}
		stages[row.StageName] = stage
	}
	return stages
}

func approvedFor(rows []database.FreightApprovedStageRow) map[string]kargoapi.ApprovedStage {
	if len(rows) == 0 {
		return nil
	}
	stages := make(map[string]kargoapi.ApprovedStage, len(rows))
	for _, row := range rows {
		stages[row.StageName] = kargoapi.ApprovedStage{ApprovedAt: &metav1.Time{Time: row.ApprovedAt}}
	}
	return stages
}
