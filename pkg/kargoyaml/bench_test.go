package kargoyaml

// The benchmarks in this file compare kargo-yaml with the Go code that ran in
// the controller's process before it, by the size and shape of the input:
//
//   - before: the Go code, which decodes with yaml.v3
//   - after: kargo-yaml, run through this package as the controller runs it
//
// "after" needs a release build of kargo-yaml, named by KARGO_YAML_PATH.
// make bench-kargo-yaml builds one and runs the benchmarks on the host, and
// make hack-bench-kargo-yaml does the same in a Linux container, which is the
// way to get memory figures on any other OS.
//
// Each result has ns/op, the time of one operation, which for "after"
// includes starting kargo-yaml, and MB/s, the input read per second. On
// Linux, it also has the memory that one operation needs:
//
//   - peak-MiB: go-MiB + child-MiB, the headline figure
//   - go-MiB: how far the resident set (RSS) of the Go process rose, at its
//     highest, above what it was before the first operation. This is what the
//     controller's container would have to make room for: the heap, including
//     garbage not collected yet, and the stacks and buffers of the operation.
//   - child-MiB: the highest RSS of a kargo-yaml process, 0 for "before"
//
// For go-MiB, the Go process returns free memory to the OS and resets its
// peak RSS (VmHWM in /proc/self/status) to its current RSS, by writing "5" to
// /proc/self/clear_refs, before the first operation, and reads its peak RSS
// after the last. For child-MiB, the peak RSS of each kargo-yaml process is
// read from /proc/<pid>/status every millisecond while the process runs, and
// the highest across operations is kept. The getrusage figure for the child,
// ru_maxrss, cannot be used: Go starts children with CLONE_VM|CLONE_VFORK, so
// until execve the child shares the Go process's memory, and Linux carries
// the RSS of that memory into the child's ru_maxrss. Sampling misses whatever
// a child adds in the millisecond before it exits, which matters only for the
// smallest inputs, where kargo-yaml's memory is set by starting up anyway.
//
// The two peaks need not be simultaneous, so peak-MiB can overstate what an
// operation needs at any one moment, but not understate it.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	yamlv3 "gopkg.in/yaml.v3"

	"github.com/akuity/kargo/pkg/sjson"
	"github.com/akuity/kargo/pkg/yaml"
)

// benchOp is one operation of an implementation, on an input written to
// files beforehand.
type benchOp func(context.Context) error

// inputShape is the kind of document an input is.
type inputShape int

const (
	// realistic is what a subcommand is written for, such as a Helm chart
	// repository index for chart-versions.
	realistic inputShape = iota
	// junkFlow is a flow sequence of one-letter scalars, "junk: [a,a,...]",
	// which yaml.v3 turns into the most nodes per byte it is given.
	junkFlow
	// junkBlock is the same sequence as block entries, "- a" lines.
	junkBlock
)

type benchInput struct {
	name  string
	shape inputShape
	size  int
	// noBefore, when set, says why "before" is not run on this input.
	noBefore string
}

// benchInputs returns the inputs of every subcommand, with large as the size
// of the large realistic input.
func benchInputs(large int) []benchInput {
	// The Go code would need around 100 times the input, some 10 GB, for these,
	// more than CI runners or the VMs of Docker Desktop have. The 5 MiB inputs
	// show what it costs per byte.
	const tooLargeForBefore = "yaml.v3 would need ~10 GB"
	return []benchInput{
		{name: "small-4KiB", size: 4 << 10},
		{name: "medium-256KiB", size: 256 << 10},
		{name: fmt.Sprintf("large-%dMiB", large>>20), size: large},
		{name: "junk-flow-5MiB", shape: junkFlow, size: 5 << 20},
		{name: "junk-block-5MiB", shape: junkBlock, size: 5 << 20},
		{
			name:     "junk-flow-95MiB",
			shape:    junkFlow,
			size:     95 << 20,
			noBefore: tooLargeForBefore,
		},
		{
			name:     "junk-block-95MiB",
			shape:    junkBlock,
			size:     95 << 20,
			noBefore: tooLargeForBefore,
		},
	}
}

// benchCommand compares the two implementations of one kargo-yaml
// subcommand. To compare another subcommand, add an entry to benchCommands
// whose prepare writes the input files the subcommand reads and returns an
// operation for each implementation that reads them as its callers do.
type benchCommand struct {
	name   string
	inputs []benchInput
	// prepare writes input to files in dir and returns the operations of the
	// two implementations on those files.
	prepare func(b *testing.B, dir string, input benchInput) (before, after benchOp)
}

var benchCommands = []benchCommand{
	{
		name: "chart-versions",
		// bitnami's index, among the largest in use, is 27.7 MB.
		inputs:  benchInputs(25 << 20),
		prepare: prepareChartVersions,
	},
	{
		name:    "update",
		inputs:  benchInputs(8 << 20),
		prepare: prepareUpdate,
	},
}

func BenchmarkKargoYAML(b *testing.B) {
	for _, command := range benchCommands {
		b.Run(command.name, func(b *testing.B) {
			for _, input := range command.inputs {
				b.Run(input.name, func(b *testing.B) {
					dir := b.TempDir()
					before, after := command.prepare(b, dir, input)
					size := dirSize(b, dir)
					if input.noBefore == "" {
						b.Run("before", func(b *testing.B) {
							runBenchOp(b, size, before)
						})
					}
					b.Run("after", func(b *testing.B) {
						if os.Getenv(pathEnvVar) == "" {
							b.Fatalf(
								"%s must be the absolute path of a release build of kargo-yaml: run "+
									"make bench-kargo-yaml, or build it with cargo build --release "+
									"--manifest-path cmd/kargo-yaml/Cargo.toml",
								pathEnvVar,
							)
						}
						runBenchOp(b, size, after)
					})
				})
			}
		})
	}
}

// runBenchOp runs op b.N times and reports its time and, on Linux, memory.
func runBenchOp(b *testing.B, size int64, op benchOp) {
	b.SetBytes(size)
	measure := runtime.GOOS == "linux"
	var child childPeak
	var goBaseline int64
	if measure {
		observeChild = child.observe
		b.Cleanup(func() { observeChild = nil })
		var err error
		if goBaseline, err = resetPeakRSS(); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		if err := op(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	if !measure {
		return
	}
	goPeak, err := readProcStatusKiB("/proc/self/status", "VmHWM")
	if err != nil {
		b.Fatal(err)
	}
	goKiB := max(goPeak-goBaseline, 0)
	childKiB := child.get()
	b.ReportMetric(float64(goKiB+childKiB)/1024, "peak-MiB")
	b.ReportMetric(float64(goKiB)/1024, "go-MiB")
	b.ReportMetric(float64(childKiB)/1024, "child-MiB")
}

// resetPeakRSS returns the memory the Go process does not use to the OS,
// resets the peak RSS of the process to its RSS, and returns its RSS in KiB.
func resetPeakRSS() (int64, error) {
	debug.FreeOSMemory()
	if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0); err != nil {
		return 0, fmt.Errorf("error resetting peak RSS: %w", err)
	}
	return readProcStatusKiB("/proc/self/status", "VmRSS")
}

// readProcStatusKiB returns the value of a field of a /proc/<pid>/status file
// that is given in kB, which are KiB.
func readProcStatusKiB(path, field string) (int64, error) {
	status, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(status)) {
		value, found := strings.CutPrefix(line, field+":")
		if !found {
			continue
		}
		kib, _ := strings.CutSuffix(strings.TrimSpace(value), " kB")
		return strconv.ParseInt(kib, 10, 64)
	}
	return 0, fmt.Errorf("no %s in %s", field, path)
}

// childPeak is the highest peak RSS, in KiB, of the processes it observes.
type childPeak struct {
	mu  sync.Mutex
	kib int64
}

// observe samples the peak RSS of the process pid every millisecond until
// the function it returns is called.
func (c *childPeak) observe(pid int) func() {
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		path := fmt.Sprintf("/proc/%d/status", pid)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			// Once the process exits, its status has no VmHWM, and reading it
			// fails until the process is waited for and this stops.
			if kib, err := readProcStatusKiB(path, "VmHWM"); err == nil {
				c.mu.Lock()
				c.kib = max(c.kib, kib)
				c.mu.Unlock()
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
	}
}

func (c *childPeak) get() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.kib
}

// prepareChartVersions writes a Helm chart repository index. Both
// implementations read it through an io.Reader that is not an *os.File, as
// they read the body of an HTTP response.
func prepareChartVersions(
	b *testing.B,
	dir string,
	input benchInput,
) (before, after benchOp) {
	path := filepath.Join(dir, "index.yaml")
	chart := "demo"
	writeBenchFile(b, path, func(w io.Writer) error {
		if input.shape == realistic {
			chart = "chart-0000"
			return writeIndex(w, input.size)
		}
		if err := writeJunk(w, input.shape, input.size); err != nil {
			return err
		}
		_, err := io.WriteString(w, "entries:\n  demo:\n  - version: 1.0.0\n")
		return err
	})
	read := func(
		ctx context.Context,
		chartVersions func(context.Context, io.Reader, string) ([]string, error),
	) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		versions, err := chartVersions(ctx, struct{ io.Reader }{f}, chart)
		if err != nil {
			return err
		}
		if len(versions) == 0 {
			return errors.New("no versions found")
		}
		return nil
	}
	before = func(ctx context.Context) error {
		return read(ctx, yamlV3ChartVersions)
	}
	after = func(ctx context.Context) error {
		return read(ctx, ChartVersions)
	}
	return before, after
}

// yamlV3ChartVersions reads the versions of chart in an index as the
// controller did before kargo-yaml.
func yamlV3ChartVersions(
	_ context.Context,
	index io.Reader,
	chart string,
) ([]string, error) {
	b, err := io.ReadAll(index)
	if err != nil {
		return nil, err
	}
	var idx struct {
		Entries map[string][]struct {
			Version string `yaml:"version"`
		} `yaml:"entries"`
	}
	if err = yamlv3.Unmarshal(b, &idx); err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(idx.Entries[chart]))
	for _, entry := range idx.Entries[chart] {
		versions = append(versions, entry.Version)
	}
	return versions, nil
}

// prepareUpdate writes a values file. Each operation updates it in place, as
// the yaml-update step does, and sets the values it already has after the
// first, so the file stays the same size.
func prepareUpdate(
	b *testing.B,
	dir string,
	input benchInput,
) (before, after benchOp) {
	path := filepath.Join(dir, "values.yaml")
	var updates []yaml.Update
	writeBenchFile(b, path, func(w io.Writer) error {
		if input.shape == realistic {
			var err error
			updates, err = writeValues(w, input.size)
			return err
		}
		if err := writeJunk(w, input.shape, input.size); err != nil {
			return err
		}
		updates = []yaml.Update{{Key: "image.tag", Value: "v2.0.0"}}
		_, err := io.WriteString(w, "image:\n  tag: v1.0.0\n")
		return err
	})
	before = func(context.Context) error {
		return yaml.SetValuesInFile(path, updates)
	}
	after = func(ctx context.Context) error {
		return updateInPlace(ctx, path, updates)
	}
	return before, after
}

// updateInPlace applies updates to the file at path as the yaml-update step
// does: kargo-yaml writes to a temporary file beside it, which then replaces
// it.
func updateInPlace(
	ctx context.Context,
	path string,
	updates []yaml.Update,
) (err error) {
	kyUpdates := make([]Update, len(updates))
	for i, update := range updates {
		keyPath, splitErr := sjson.SplitKey(update.Key)
		if splitErr != nil {
			return splitErr
		}
		kyUpdates[i] = Update{
			Key:   update.Key,
			Path:  keyPath,
			Value: fmt.Sprintf("%v", yaml.QuoteIfNecessary(update.Value)),
		}
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return replaceFile(path, func(tmp *os.File) error {
		return UpdateFile(ctx, in, tmp, kyUpdates)
	})
}

// replaceFile has write write the new content of the file at path to a
// temporary file beside it, which then replaces it, as the yaml-update step
// does.
func replaceFile(path string, write func(*os.File) error) (err error) {
	tmpPath := filepath.Join(
		filepath.Dir(path),
		"."+filepath.Base(path)+".kargo-yaml-"+rand.Text(),
	)
	tmp, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		_ = tmp.Close()
		if err != nil {
			_ = os.Remove(tmpPath)
		}
	}()
	if err = write(tmp); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// writeBenchFile writes the file at path with write.
func writeBenchFile(b *testing.B, path string, write func(io.Writer) error) {
	b.Helper()
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	if err = write(w); err != nil {
		b.Fatal(err)
	}
	if err = w.Flush(); err != nil {
		b.Fatal(err)
	}
	if err = f.Close(); err != nil {
		b.Fatal(err)
	}
}

// dirSize returns the total size of the files in dir.
func dirSize(b *testing.B, dir string) int64 {
	b.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		b.Fatal(err)
	}
	var size int64
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			b.Fatal(err)
		}
		size += info.Size()
	}
	return size
}

// writeJunk writes a sequence of size bytes of "a" scalars under the key
// junk.
func writeJunk(w io.Writer, shape inputShape, size int) error {
	var head, line, tail string
	switch shape {
	case junkFlow:
		// The sequence is wrapped onto lines, which yaml.SetValuesInBytes and
		// kargo-yaml update limit to 1 MiB, of 1024 scalars each.
		head, line, tail = "junk: [\n", "  "+strings.Repeat("a,", 1024)+"\n", "  a]\n"
	case junkBlock:
		head, line, tail = "junk:\n", strings.Repeat("- a\n", 1024), ""
	default:
		return fmt.Errorf("unknown junk shape %d", shape)
	}
	if _, err := io.WriteString(w, head); err != nil {
		return err
	}
	for n := len(head) + len(tail); n < size; n += len(line) {
		if _, err := io.WriteString(w, line); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, tail)
	return err
}

// indexEntry is a version of a chart in an index, with the metadata of the
// chart that Helm copies into the index, as for charts published by bitnami.
const indexEntry = `  - annotations:
      category: Database
      images: |
        - name: %[1]s
          image: docker.io/example/%[1]s:%[2]s-debian-12-r0
        - name: os-shell
          image: docker.io/example/os-shell:12-debian-12-r51
      licenses: Apache-2.0
      tanzuCategory: service
    apiVersion: v2
    appVersion: %[2]s
    created: "2026-01-02T03:04:05.123456789Z"
    dependencies:
    - condition: metrics.enabled
      name: common
      repository: oci://registry-1.docker.io/examplecharts
      tags:
      - example-common
      version: 2.x.x
    description: |
      %[1]s is a chart written for benchmarks. Its description, like those
      of real charts, is a literal block that runs over several lines and
      says, at some length, what the chart installs and how to configure it.
    digest: %[3]x
    home: https://example.com/charts/%[1]s
    icon: https://example.com/charts/%[1]s/icon.svg
    keywords:
    - %[1]s
    - database
    - example
    maintainers:
    - name: Example, Inc.
      url: https://github.com/example/charts
    name: %[1]s
    sources:
    - https://github.com/example/charts/tree/main/example/%[1]s
    urls:
    - https://charts.example.com/%[1]s-%[2]s.tgz
    version: %[2]s
`

// versionsPerChart is how many versions each chart in an index has, about
// as many as a chart published for a few years has.
const versionsPerChart = 300

// writeIndex writes a Helm chart repository index of at least size bytes,
// filled with versions of charts chart-0000, chart-0001 and so on.
func writeIndex(w io.Writer, size int) error {
	cw := &countingWriter{w: w}
	_, _ = io.WriteString(cw, "apiVersion: v1\nentries:\n")
	for chart := 0; cw.n < size; chart++ {
		name := fmt.Sprintf("chart-%04d", chart)
		_, _ = fmt.Fprintf(cw, "  %s:\n", name)
		for v := 0; v < versionsPerChart && cw.n < size; v++ {
			version := fmt.Sprintf("%d.%d.%d", v/100, v/10%10, v%10)
			digest := sha256.Sum256([]byte(name + version))
			_, _ = fmt.Fprintf(cw, indexEntry, name, version, digest)
		}
	}
	_, _ = io.WriteString(cw, "generated: \"2026-01-02T03:04:05.123456789Z\"\n")
	return cw.err
}

// valuesBlock is the values of one service in a values file.
const valuesBlock = `# Values for %[1]s.
%[1]s:
  # How many Pods to run.
  replicaCount: 2
  image:
    repository: registry.example.com/team/%[1]s
    tag: v1.0.0 # the version that Kargo promotes
    pullPolicy: IfNotPresent
  sidecars:
  - name: proxy
    image: registry.example.com/proxy:v2.3.4
  - name: log-shipper
    image: registry.example.com/log-shipper:v0.9.1
  env:
  - name: LOG_LEVEL
    value: info
  - name: FEATURE_FLAGS
    value: "checkout,search"
  resources:
    limits: {cpu: 500m, memory: 256Mi}
    requests: {cpu: 100m, memory: 128Mi}
  ingress:
    enabled: true
    hosts:
    - host: %[1]s.example.com
      paths: [/]

`

// writeValues writes a values file of at least size bytes, with the values
// of services service-0000, service-0001 and so on, and returns updates to
// image references at its start, middle and end.
func writeValues(w io.Writer, size int) ([]yaml.Update, error) {
	cw := &countingWriter{w: w}
	var services int
	for ; cw.n < size; services++ {
		_, _ = fmt.Fprintf(cw, valuesBlock, fmt.Sprintf("service-%04d", services))
	}
	updates := []yaml.Update{
		{Key: "service-0000.sidecars.0.image", Value: "registry.example.com/proxy:v2.4.0"},
	}
	for _, service := range []int{0, services / 2, services - 1} {
		updates = append(updates, yaml.Update{
			Key:   fmt.Sprintf("service-%04d.image.tag", service),
			Value: "v2.0.0",
		})
	}
	return updates, cw.err
}

// countingWriter counts the bytes written to w, and keeps the first error,
// after which it writes nothing.
type countingWriter struct {
	w   io.Writer
	n   int
	err error
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.w.Write(p)
	c.n += n
	c.err = err
	return n, err
}
