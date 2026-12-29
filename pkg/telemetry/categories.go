package telemetry

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akuity/kargo/pkg/telemetry/internal/state"
)

// Category names a group of spans TRACING_CATEGORIES selects.
type Category string

const (
	// CategoryDatabase covers database query and batch spans.
	CategoryDatabase Category = "database"
	// CategoryDiscovery covers artifact discovery, container registry request
	// and Freight creation spans.
	CategoryDiscovery Category = "discovery"
	// CategoryK8s covers Kubernetes API request spans.
	CategoryK8s Category = "k8s"
	// CategoryStage covers Stage sub-reconciler and auto-promotion spans.
	CategoryStage Category = "stage"
	// CategoryRefresh covers refresh request spans.
	CategoryRefresh Category = "refresh"
	// CategoryAPI covers API server request spans.
	CategoryAPI Category = "api"
	// CategoryWebhooks covers external webhook request spans.
	CategoryWebhooks Category = "webhooks"
	// CategoryPatch covers status patch spans.
	CategoryPatch Category = "patch"
	// CategoryAdmission covers admission review spans.
	CategoryAdmission Category = "admission"
)

// categories maps every Category to whether it is on by default.
var categories = map[Category]bool{
	CategoryDatabase:  true,
	CategoryDiscovery: false,
	CategoryK8s:       false,
	CategoryStage:     false,
	CategoryRefresh:   false,
	CategoryAPI:       true,
	CategoryWebhooks:  true,
	CategoryPatch:     false,
	CategoryAdmission: false,
}

// CategoryEnabled returns whether tracing is on and c is selected by
// TRACING_CATEGORIES.
func CategoryEnabled(c Category) bool {
	return Enabled() && state.Selected.Load().Has(string(c), categories[c])
}

// parseCategories parses TRACING_CATEGORIES entries. An unknown name is an
// error.
func parseCategories(entries []string) (*state.Categories, error) {
	s, err := state.ParseCategories(entries)
	if err != nil {
		return nil, fmt.Errorf("invalid TRACING_CATEGORIES: %w", err)
	}
	for _, name := range s.Names() {
		if _, ok := categories[Category(name)]; !ok {
			known := make([]string, 0, len(categories))
			for c := range categories {
				known = append(known, string(c))
			}
			slices.Sort(known)
			return nil, fmt.Errorf(
				"unknown tracing category %q in TRACING_CATEGORIES; "+
					"known categories: %s; keywords: %s, %s, %s",
				name,
				strings.Join(known, ", "),
				state.DefaultCategories,
				state.AllCategories,
				state.NoCategories,
			)
		}
	}
	return s, nil
}
