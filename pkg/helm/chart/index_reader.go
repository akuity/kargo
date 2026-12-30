package chart

import (
	"context"
	"io"

	"github.com/akuity/kargo/pkg/kargoyaml"
)

// indexReader reads the versions of one chart from a repository index.
type indexReader interface {
	chartVersions(
		ctx context.Context,
		index io.Reader,
		chart string,
	) ([]string, error)
}

// kargoYAMLIndexReader reads an index with kargo-yaml, which decodes it as a
// stream with bounded memory in a process of its own. An index comes from a
// server that a Project's users choose. See package kargoyaml.
type kargoYAMLIndexReader struct{}

func (kargoYAMLIndexReader) chartVersions(
	ctx context.Context,
	index io.Reader,
	chart string,
) ([]string, error) {
	return kargoyaml.ChartVersions(ctx, index, chart)
}
