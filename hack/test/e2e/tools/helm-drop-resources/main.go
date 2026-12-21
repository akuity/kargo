// helm-drop-resources is a Helm post-renderer removing resources from the
// rendered manifests, read from stdin and written to stdout:
//
//	helm-drop-resources [-previous <manifests-file>] <dropped-file> <Kind>/<name>...
//
// The removed resources are written to dropped-file, e.g. to be applied later.
// With -previous, e.g. the output of `helm get manifest`, the removed resources
// found in it are put in their place instead, keeping them unchanged.
// It is installed as a postrenderer/v1 plugin by
// utils.NewDropResourcesPostRenderer.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/akuity/kargo/hack/test/e2e/framework/postrender"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "helm-drop-resources: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("helm-drop-resources", flag.ContinueOnError)
	previousFile := flags.String("previous", "", "manifests to take the dropped resources from")
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	if len(args) < 2 {
		return errors.New("expected a dropped file and at least one <Kind>/<name> reference")
	}
	refs := make([]postrender.ResourceRef, 0, len(args)-1)
	for _, arg := range args[1:] {
		ref, err := postrender.ParseResourceRef(arg)
		if err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	var previous io.Reader
	if *previousFile != "" {
		// The file is chosen by the test installing the plugin
		data, err := os.ReadFile(*previousFile) // #nosec G304
		if err != nil {
			return fmt.Errorf("error reading previous manifests: %w", err)
		}
		previous = bytes.NewReader(data)
	}
	dropped := &bytes.Buffer{}
	if err := postrender.ReplaceResources(os.Stdin, previous, os.Stdout, dropped, refs); err != nil {
		return err
	}
	// The file is chosen by the test installing the plugin
	if err := os.WriteFile(args[0], dropped.Bytes(), 0o600); err != nil { // #nosec G703
		return fmt.Errorf("error writing dropped resources: %w", err)
	}
	return nil
}
