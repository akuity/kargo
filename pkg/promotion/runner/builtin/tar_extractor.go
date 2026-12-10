package builtin

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/xeipuuv/gojsonschema"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

const (
	stepKindUntar = "untar"

	// Size limits to prevent decompression bombs

	// maxDecompressedTarSize is the maximum size of all files extracted from a
	// tar archive.
	maxDecompressedTarSize int64 = 100 * 1024 * 1024
	// maxDecompressedFileSize is the maximum size of a single file extracted
	// from a tar archive.
	maxDecompressedFileSize int64 = 50 * 1024 * 1024

	// gzipID1 is the first byte of the gzip magic number
	gzipID1 = 0x1F
	// gzipID2 is the second byte of the gzip magic number
	gzipID2 = 0x8B

	// defaultDirPermissions is the default permissions for directories created
	// by the tar extractor.
	defaultDirPermissions = 0o750
)

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:  stepKindUntar,
			Value: newTarExtractor,
		},
	)
}

// tarExtractor is an implementation of the promotion.StepRunner interface that
// extracts a tar file to a specified directory.
type tarExtractor struct {
	schemaLoader gojsonschema.JSONLoader
}

// newTarExtractor returns an implementation of the promotion.StepRunner
// interface that extracts a tar file.
func newTarExtractor(promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &tarExtractor{schemaLoader: getConfigSchemaLoader(stepKindUntar)}
}

// Run implements the promotion.StepRunner interface.
func (t *tarExtractor) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := t.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return t.run(ctx, stepCtx, cfg)
}

// convert validates the configuration against a JSON schema and converts it
// into a stepconfig.UntarConfig struct.
func (t *tarExtractor) convert(cfg promotion.Config) (stepconfig.UntarConfig, error) {
	return validateAndConvert[stepconfig.UntarConfig](t.schemaLoader, cfg, stepKindUntar)
}

func (t *tarExtractor) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.UntarConfig,
) (promotion.StepResult, error) {
	logger := logging.LoggerFromContext(ctx)

	inPath, err := promotion.WorkspacePath(cfg.InPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}
	outPath, err := promotion.WorkspacePath(cfg.OutPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	// Create a temporary directory to atomically extract the tar file
	tempDir, err := mkdirTemp(stepCtx.Root, ".", "."+stepKindUntar+"-*")
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to create temporary directory for extraction: %w", err)
	}

	// Ensure the temporary directory is cleaned up after extraction
	defer func() {
		if err = stepCtx.Root.RemoveAll(tempDir); err != nil {
			logger.Error(err, "failed to remove temporary directory after extraction")
		}
	}()

	// Extract the tar file to the temporary directory
	result, err := t.extractToDir(ctx, cfg, stepCtx.Root, inPath, tempDir)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to extract tar file %q: %w", cfg.InPath, err)
	}

	// Move the extracted files from the temporary directory to the final output
	// path atomically, creating any necessary parent directories.
	if err = stepCtx.Root.MkdirAll(outPath, defaultDirPermissions); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to create directory %q: %w", cfg.OutPath, err)
	}

	if err = replace(stepCtx.Root, tempDir, outPath); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	// Return the result of the extraction
	return result, nil
}

// extractToDir extracts the tar file at inPath into the directory at outPath,
// creating it if necessary. Both paths are relative to root.
func (t *tarExtractor) extractToDir(
	ctx context.Context,
	cfg stepconfig.UntarConfig,
	root *os.Root,
	inPath, outPath string,
) (promotion.StepResult, error) {
	// Load the ignore rules.
	matcher := t.loadIgnoreRules(cfg.Ignore)

	// Open the tar file
	file, err := root.Open(inPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to open tar file %q: %w", cfg.InPath, err)
	}
	defer file.Close()

	// Everything is written through a Root on the output directory, so no
	// entry can land outside it.
	if err = root.MkdirAll(outPath, defaultDirPermissions); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to create directory %s: %w", outPath, err)
	}
	outRoot, err := root.OpenRoot(outPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to open directory %s: %w", outPath, err)
	}
	defer outRoot.Close()

	logger := logging.LoggerFromContext(ctx)
	var tarReader *tar.Reader

	// Read the first few bytes to check magic numbers
	header := make([]byte, 2)
	if _, err = file.Read(header); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to read file header: %w", err)
	}

	// Reset to the beginning of the file
	if _, err = file.Seek(0, 0); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to seek in tar file: %w", err)
	}

	// Check for gzip magic numbers
	// nolint:gosec
	// False positive likely related to https://github.com/securego/gosec/issues/1406
	if header[0] == gzipID1 && header[1] == gzipID2 {
		// File is gzipped
		gzr, err := gzip.NewReader(file)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("failed to create gzip reader: %w", err)
		}
		defer gzr.Close()
		tarReader = tar.NewReader(gzr)
		logger.Trace("treating file as gzipped tar based on magic numbers")
	} else {
		// File is not gzipped
		tarReader = tar.NewReader(file)
		logger.Trace("treating file as regular tar")
	}

	// Extract the tar file
	stripComponents := int64(0)
	if cfg.StripComponents != nil {
		stripComponents = *cfg.StripComponents
		if stripComponents > 0 {
			logger.Trace("stripping path components", "count", stripComponents)
		}
	}

	// Track the total size extracted
	var totalExtractedSize int64

	// Track directories created to avoid duplicates
	madeDir := make(map[string]bool)

	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break // End of archive
		}
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("error reading tar: %w", err)
		}

		// Skip if this is not a regular file, symlink, or directory
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeSymlink {
			logger.Trace("skipping non-regular file", "path", header.Name, "type", header.Typeflag)
			continue
		}

		// Handle stripping components if specified
		targetName := header.Name
		if stripComponents > 0 {
			// Get parts of the path
			parts := strings.Split(header.Name, "/")
			// Only strip if we have enough components
			if len(parts) <= int(stripComponents) {
				// Skip this file if we don't have enough components
				logger.Trace("skipping file with insufficient path components for stripping",
					"path", header.Name, "components", len(parts), "stripComponents", stripComponents)
				continue
			}
			targetName = strings.Join(parts[stripComponents:], "/")
		}

		// Skip any empty targetName which can happen if we're processing a directory entry
		if targetName == "" || targetName == "/" {
			continue
		}

		// Validate the target path to prevent directory traversal
		if !t.validRelPath(targetName) {
			logger.Trace("skipping file with unsafe path", "path", targetName)
			continue
		}

		// Check the path against the ignore rules
		isDir := header.Typeflag == tar.TypeDir
		pathParts := strings.Split(targetName, "/")
		if t.inIgnoredDir(matcher, pathParts) ||
			matcher.Match(pathParts, isDir) {
			logger.Trace("ignoring path based on pattern", "path", targetName)
			continue
		}

		// The entry's path within the output directory.
		targetPath := filepath.Clean(filepath.FromSlash(targetName))

		destDir := filepath.Dir(targetPath)
		if err = outRoot.MkdirAll(destDir, defaultDirPermissions); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("failed to create directory %s: %w", destDir, err)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			// Create directory
			if err = outRoot.MkdirAll(targetPath, defaultDirPermissions); err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("failed to create directory %s: %w", targetPath, err)
			}
			madeDir[targetPath] = true

		case tar.TypeSymlink:
			// Validate the symlink target to prevent symlink attacks
			if !t.validRelPath(header.Linkname) {
				logger.Trace("skipping symlink with unsafe target", "path", targetName, "target", header.Linkname)
				continue
			}
			// Create symlink
			if err = outRoot.Symlink(header.Linkname, targetPath); err != nil && !os.IsExist(err) {
				logger.Error(err, "failed to create symlink", "path", targetPath, "target", header.Linkname)
			}
		case tar.TypeReg:
			// Check if single file exceeds max size limit
			logger.Trace("checking file size", "path", targetName, "size", header.Size)
			if header.Size > maxDecompressedFileSize {
				logger.Trace("aborting extraction due to exceeding file size limit",
					"path", targetName,
					"size", header.Size,
					"limit", maxDecompressedFileSize)
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("extraction aborted: file %s exceeds size limit of %d bytes", targetName, maxDecompressedFileSize)
			}

			// Check if total extracted size would exceed limit
			if totalExtractedSize+header.Size > maxDecompressedTarSize {
				logger.Trace("aborting extraction due to exceeding total size limit",
					"totalSize", totalExtractedSize,
					"fileSize", header.Size,
					"limit", maxDecompressedTarSize)
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("extraction aborted: total size would exceed limit of %d bytes", maxDecompressedTarSize)
			}

			dir := filepath.Dir(targetPath)
			// Create the directory if it doesn't exist
			if !madeDir[dir] {
				if err = outRoot.MkdirAll(dir, defaultDirPermissions); err != nil {
					return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
						fmt.Errorf("failed to create directory %s: %w", dir, err)
				}
				madeDir[dir] = true
			}

			// Create a file
			mode := header.Mode & 0o777
			if mode > 0o777 || mode < 0 {
				mode = 0o600 // Default to 0o600 if mode is invalid
			}
			safeMode := fs.FileMode(mode) // nolint:gosec
			outFile, err := outRoot.OpenFile(targetPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, safeMode)
			if err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("failed to create file %s: %w", targetPath, err)
			}

			// Limit copying to the declared size
			written, err := io.CopyN(outFile, tarReader, header.Size)
			if closeErr := outFile.Close(); closeErr != nil {
				logger.Error(closeErr, fmt.Sprintf("failed to close file %s", targetPath))
			}
			if err != nil && err != io.EOF {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("failed to write to file %s: %w", targetPath, err)
			}

			// Update total size counter
			totalExtractedSize += written

			// Change mod time
			if !header.ModTime.IsZero() {
				if err := outRoot.Chtimes(targetPath, header.ModTime, header.ModTime); err != nil {
					return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
						fmt.Errorf("failed to change mod time for %s: %w", targetPath, err)
				}
			}
		}
	}

	return promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, nil
}

// validRelPath checks if the path is safe to extract (no path traversal, etc.)
// It is applied to entry names and to symlink targets alike. A symlink target
// that passes has no ".." element and is not absolute, so it can only resolve
// at or below the directory the link is created in, no matter how many such
// links are chained.
func (t *tarExtractor) validRelPath(p string) bool {
	if p == "" ||
		strings.Contains(p, `\`) ||
		strings.HasPrefix(p, "/") ||
		strings.HasPrefix(p, "./") {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// loadIgnoreRules loads the ignore rules from the given string. The rules are
// separated by newlines, and comments are allowed with the '#' character.
// Rules are matched against paths relative to the output directory, after any
// stripped components. A rule that ignores any .git entry always comes first,
// so user-supplied rules, which are evaluated after it, may re-include .git
// with a negation. It returns a gitignore.Matcher that can be used to match
// paths against the rules.
func (t *tarExtractor) loadIgnoreRules(rules string) gitignore.Matcher {
	ps := []gitignore.Pattern{gitignore.ParsePattern(".git", nil)}

	scanner := bufio.NewScanner(strings.NewReader(rules))
	for scanner.Scan() {
		s := scanner.Text()
		if !strings.HasPrefix(s, "#") && len(strings.TrimSpace(s)) > 0 {
			ps = append(ps, gitignore.ParsePattern(s, nil))
		}
	}

	return gitignore.NewMatcher(ps)
}

// inIgnoredDir reports whether matcher ignores any directory containing the
// entry whose path is made of pathParts. As in a .gitignore file, no rule can
// re-include an entry inside an ignored directory.
func (t *tarExtractor) inIgnoredDir(
	matcher gitignore.Matcher,
	pathParts []string,
) bool {
	for i := 1; i < len(pathParts); i++ {
		if matcher.Match(pathParts[:i], true) {
			return true
		}
	}
	return false
}
