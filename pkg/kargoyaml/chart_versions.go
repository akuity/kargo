package kargoyaml

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// maxChartVersionsOutput bounds the JSON read back: at most 100,000 versions,
// which are short.
const maxChartVersionsOutput = 16 << 20

// ChartVersions returns the versions of chart listed in a Helm chart
// repository index.
func ChartVersions(
	ctx context.Context,
	index io.Reader,
	chart string,
) ([]string, error) {
	in := &errRecordingReader{r: index}
	out := &limitedBuffer{limit: maxChartVersionsOutput}
	err := run(ctx, in, out, "chart-versions", chart)
	// When reading the index fails, kargo-yaml sees its input end early, and
	// may even succeed on what it got. The read error is the one to report.
	if in.err != nil {
		return nil, in.err
	}
	if out.err != nil {
		return nil, out.err
	}
	if exitErr := (*exitError)(nil); errors.As(err, &exitErr) {
		return nil, fmt.Errorf("error decoding index: %w", err)
	}
	if err != nil {
		return nil, err
	}
	var res struct {
		Versions []string `json:"versions"`
	}
	if err = json.Unmarshal(out.Bytes(), &res); err != nil {
		return nil, fmt.Errorf("error decoding output of kargo-yaml: %w", err)
	}
	return res.Versions, nil
}
