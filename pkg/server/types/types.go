package types

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// We define a metadata type here to prevent apiserver from converting it into map[string]any
// FreightMetadata is a piece of Freight's status metadata, keyed by name.
type FreightMetadata = map[string]apiextensionsv1.JSON // @name FreightMetadata
