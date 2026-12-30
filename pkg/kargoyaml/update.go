package kargoyaml

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// maxUpdatesBytes bounds the size of the updates, which are passed to
// kargo-yaml as a single argument. Linux limits one argument to 128 KiB,
// including its terminating NUL.
const maxUpdatesBytes = 128<<10 - 1

// Update sets the value of one scalar in a YAML document.
type Update struct {
	// Key is the path to the scalar as the user wrote it. It is only used in
	// error messages.
	Key string `json:"key"`
	// Path is the path to the scalar from the root of the document, one
	// mapping key or sequence index per step.
	Path []string `json:"path"`
	// Value is the text that replaces the scalar, rendered and quoted as it
	// is to appear in the document.
	Value string `json:"value"`
}

// UpdateFile writes the YAML document in the file in to the file out with
// updates applied. Each update replaces the whole of its scalar's old value,
// including its anchor or tag and, for a value that spans several lines, the
// lines after its first. Everything else, comments and formatting included,
// is kept, such as a comment that follows the old value on its line.
//
// in must be a regular file, positioned at the start of the document. Files
// are passed to kargo-yaml as they are, so kargo-yaml never opens a path of
// its own, and nothing is copied through this process. On failure, what was
// written to out is incomplete, and should be discarded.
func UpdateFile(
	ctx context.Context,
	in *os.File,
	out *os.File,
	updates []Update,
) error {
	if updates == nil {
		updates = []Update{}
	}
	req, err := json.Marshal(struct {
		Updates []Update `json:"updates"`
	}{Updates: updates})
	if err != nil {
		return fmt.Errorf("error encoding updates: %w", err)
	}
	if len(req) > maxUpdatesBytes {
		return fmt.Errorf(
			"updates are %d bytes, more than the limit of %d",
			len(req), maxUpdatesBytes,
		)
	}
	return run(ctx, in, out, "update", string(req))
}
