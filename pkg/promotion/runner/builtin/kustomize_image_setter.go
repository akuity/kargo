package builtin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xeipuuv/gojsonschema"
	"go.yaml.in/yaml/v3"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/kustomize/api/konfig"
	kustypes "sigs.k8s.io/kustomize/api/types"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/freight"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/runner/builtin"
	intyaml "github.com/akuity/kargo/pkg/yaml"
)

const (
	stepKindKustomizeSetImage = "kustomize-set-image"

	// preserveSeparator is the separator used to preserve values in the
	// Kustomization image field.
	preserveSeparator = "*"
)

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name: stepKindKustomizeSetImage,
			Metadata: promotion.StepRunnerMetadata{
				RequiredCapabilities: []promotion.StepRunnerCapability{
					promotion.StepCapabilityAccessControlPlane,
				},
			},
			Value: newKustomizeImageSetter,
		},
	)
}

// kustomizeImageSetter is an implementation  of the promotion.StepRunner
// interface that sets images in a Kustomization file.
type kustomizeImageSetter struct {
	schemaLoader gojsonschema.JSONLoader
	kargoClient  client.Client
}

// newKustomizeImageSetter returns an implementation  of the promotion.StepRunner
// interface that sets images in a Kustomization file.
func newKustomizeImageSetter(caps promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &kustomizeImageSetter{
		kargoClient:  caps.KargoClient,
		schemaLoader: getConfigSchemaLoader(stepKindKustomizeSetImage),
	}
}

// Run implements the promotion.StepRunner interface.
func (k *kustomizeImageSetter) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := k.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return k.run(ctx, stepCtx, cfg)
}

// convert validates kustomizeImageSetter configuration against a JSON schema
// and converts it into a builtin.KustomizeSetImageConfig struct.
func (k *kustomizeImageSetter) convert(cfg promotion.Config) (builtin.KustomizeSetImageConfig, error) {
	return validateAndConvert[builtin.KustomizeSetImageConfig](k.schemaLoader, cfg, stepKindKustomizeSetImage)
}

func (k *kustomizeImageSetter) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg builtin.KustomizeSetImageConfig,
) (promotion.StepResult, error) {
	// Find the Kustomization file.
	kusPath, err := findKustomization(stepCtx.Root, cfg.Path)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("could not discover kustomization file: %w", err)
	}

	var targetImages map[string]kustypes.Image
	switch {
	case len(cfg.Images) > 0:
		// Discover image origins and collect target images.
		targetImages = k.buildTargetImagesFromConfig(cfg.Images)
	default:
		// Attempt to automatically set target images based on the Freight references.
		targetImages, err = k.buildTargetImagesAutomatically(ctx, stepCtx)
	}
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	// Update the Kustomization file with the new images.
	if err = updateKustomizationFile(stepCtx.Root, kusPath, targetImages); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	result := promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}
	if commitMsg := k.generateCommitMessage(cfg.Path, targetImages); commitMsg != "" {
		result.Output = map[string]any{
			"commitMessage": commitMsg,
		}
	}
	return result, nil
}

func (k *kustomizeImageSetter) buildTargetImagesFromConfig(
	images []builtin.Image,
) map[string]kustypes.Image {
	targetImages := make(map[string]kustypes.Image, len(images))
	for _, img := range images {
		targetImage := kustypes.Image{
			Name:    img.Image,
			NewName: img.NewName,
		}
		if img.Name != "" {
			targetImage.Name = img.Name
		}
		if img.Digest != "" {
			targetImage.Digest = img.Digest
		} else if img.Tag != "" {
			targetImage.NewTag = img.Tag
		}
		targetImages[targetImage.Name] = targetImage
	}
	return targetImages
}

func (k *kustomizeImageSetter) buildTargetImagesAutomatically(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (map[string]kustypes.Image, error) {
	// Check if there are any ambiguous image requests.
	//
	// We do this based on the request because the Freight references may not
	// contain all the images that are requested, which could lead eventually
	// to an ambiguous result.
	if ambiguous, ambErr := freight.HasAmbiguousImageRequest(
		ctx, k.kargoClient, stepCtx.Project, stepCtx.FreightRequests,
	); ambErr != nil || ambiguous {
		err := errors.New("manual configuration required due to ambiguous result")
		if ambErr != nil {
			err = fmt.Errorf("%w: %v", err, ambErr)
		}
		return nil, err
	}

	var images = make(map[string]kustypes.Image)
	for _, freightRef := range stepCtx.Freight.References() {
		if len(freightRef.Images) == 0 {
			continue
		}

		for _, img := range freightRef.Images {
			images[img.RepoURL] = kustypes.Image{
				Name:   img.RepoURL,
				NewTag: img.Tag,
				Digest: img.Digest,
			}
		}
	}
	return images, nil
}

func (k *kustomizeImageSetter) generateCommitMessage(path string, images map[string]kustypes.Image) string {
	if len(images) == 0 {
		return ""
	}

	var commitMsg strings.Builder
	_, _ = commitMsg.WriteString(fmt.Sprintf("Updated %s to use new image", path))
	if len(images) > 1 {
		_, _ = commitMsg.WriteString("s")
	}
	_, _ = commitMsg.WriteString("\n")

	// Sort the images by name, in descending order for consistency.
	imageNames := make([]string, 0, len(images))
	for name := range images {
		imageNames = append(imageNames, name)
	}
	slices.Sort(imageNames)

	// Append each image to the commit message.
	for _, name := range imageNames {
		i := images[name]

		ref := i.Name
		if i.NewName != "" {
			ref = i.NewName
		}
		if i.NewTag != "" {
			ref = fmt.Sprintf("%s:%s", ref, i.NewTag)
		}
		if i.Digest != "" {
			ref = fmt.Sprintf("%s@%s", ref, i.Digest)
		}
		_, _ = commitMsg.WriteString(fmt.Sprintf("\n- %s", ref))
	}

	return commitMsg.String()
}

func updateKustomizationFile(root *os.Root, kusPath string, targetImages map[string]kustypes.Image) error {
	// Read the Kustomization file, and unmarshal it.
	node, err := readKustomizationFile(root, kusPath)
	if err != nil {
		return err
	}

	// Decode the Kustomization file into a typed object to work with.
	currentImages, err := getCurrentImages(node)
	if err != nil {
		return err
	}

	// Merge existing images with new images.
	newImages := mergeImages(currentImages, targetImages)

	// Update the images field in the Kustomization file.
	if err = intyaml.UpdateField(node, "images", newImages); err != nil {
		return fmt.Errorf("could not update images field in Kustomization file: %w", err)
	}

	// Write the updated Kustomization file.
	return writeKustomizationFile(root, kusPath, node)
}

func readKustomizationFile(root *os.Root, kusPath string) (*yaml.Node, error) {
	b, err := root.ReadFile(kusPath)
	if err != nil {
		return nil, fmt.Errorf("could not read Kustomization file: %w", err)
	}
	var node yaml.Node
	if err = yaml.Unmarshal(b, &node); err != nil {
		return nil, fmt.Errorf("could not unmarshal Kustomization file: %w", err)
	}
	return &node, nil
}

func getCurrentImages(node *yaml.Node) ([]kustypes.Image, error) {
	var currentImages []kustypes.Image
	if err := intyaml.DecodeField(node, "images", &currentImages); err != nil {
		var fieldErr intyaml.FieldNotFoundErr
		if !errors.As(err, &fieldErr) {
			return nil, fmt.Errorf("could not decode images field in Kustomization file: %w", err)
		}
	}
	return currentImages, nil
}

func mergeImages(currentImages []kustypes.Image, targetImages map[string]kustypes.Image) []kustypes.Image {
	for _, img := range currentImages {
		if targetImg, ok := targetImages[img.Name]; ok {
			// Reuse the existing new name when asterisk new name is passed
			if targetImg.NewName == preserveSeparator {
				targetImg = replaceNewName(targetImg, img.NewName)
			}

			// Reuse the existing new tag when asterisk new tag is passed
			if targetImg.NewTag == preserveSeparator {
				targetImg = replaceNewTag(targetImg, img.NewTag)
			}

			// Reuse the existing digest when asterisk digest is passed
			if targetImg.Digest == preserveSeparator {
				targetImg = replaceDigest(targetImg, img.Digest)
			}

			targetImages[img.Name] = targetImg

			continue
		}

		targetImages[img.Name] = img
	}

	var newImages []kustypes.Image
	for _, v := range targetImages {
		if v.NewName == preserveSeparator {
			v = replaceNewName(v, "")
		}

		if v.NewTag == preserveSeparator {
			v = replaceNewTag(v, "")
		}

		if v.Digest == preserveSeparator {
			v = replaceDigest(v, "")
		}

		newImages = append(newImages, v)
	}

	// Sort the images by name, in descending order.
	slices.SortFunc(newImages, func(a, b kustypes.Image) int {
		return strings.Compare(a.Name, b.Name)
	})

	return newImages
}

func writeKustomizationFile(root *os.Root, kusPath string, node *yaml.Node) error {
	b, err := kyaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("could not marshal updated Kustomization file: %w", err)
	}
	if err = root.WriteFile(kusPath, b, fs.ModePerm); err != nil {
		return fmt.Errorf("could not write updated Kustomization file: %w", err)
	}
	return nil
}

func findKustomization(root *os.Root, path string) (string, error) {
	dir, err := promotion.WorkspacePath(path)
	if err != nil {
		return "", err
	}

	var candidates []string
	for _, name := range konfig.RecognizedKustomizationFileNames() {
		p := filepath.Join(dir, name)
		fi, err := root.Lstat(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("could not inspect %q: %w", p, err)
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, p)
	}

	switch len(candidates) {
	case 0:
		return "", fmt.Errorf("could not find any Kustomization files in %q", path)
	case 1:
		return candidates[0], nil
	default:
		return "", fmt.Errorf("ambiguous result: found multiple Kustomization files in %q: %v", path, candidates)
	}
}

func replaceNewName(image kustypes.Image, newName string) kustypes.Image {
	return kustypes.Image{
		Name:    image.Name,
		NewName: newName,
		NewTag:  image.NewTag,
		Digest:  image.Digest,
	}
}

func replaceNewTag(image kustypes.Image, newTag string) kustypes.Image {
	return kustypes.Image{
		Name:    image.Name,
		NewName: image.NewName,
		NewTag:  newTag,
		Digest:  image.Digest,
	}
}

func replaceDigest(image kustypes.Image, digest string) kustypes.Image {
	return kustypes.Image{
		Name:    image.Name,
		NewName: image.NewName,
		NewTag:  image.NewTag,
		Digest:  digest,
	}
}
