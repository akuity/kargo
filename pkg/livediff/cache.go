package livediff

import (
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// manifestCacheSize is how many sets of manifests are cached.
const manifestCacheSize = 32

// manifestCache caches the manifests loaded from a source, so that comparing
// the same Stage again (e.g. from the Stage view and then the Promote drawer)
// does not clone again. Only manifests read at a commit ID are cached, since
// what a branch or tag holds can change.
type manifestCache struct {
	mu      sync.Mutex
	size    int
	entries map[string][]*unstructured.Unstructured
	// order holds the keys of entries, oldest first.
	order []string
}

func newManifestCache(size int) *manifestCache {
	return &manifestCache{
		size:    size,
		entries: make(map[string][]*unstructured.Unstructured, size),
	}
}

func cacheKey(src SourceRef) (string, bool) {
	if !commitIDRegex.MatchString(src.Revision) {
		return "", false
	}
	return src.RepoURL + "\x00" + src.Revision + "\x00" + src.Path, true
}

// get returns copies of the manifests cached for src, which callers may
// modify.
func (c *manifestCache) get(src SourceRef) ([]*unstructured.Unstructured, bool) {
	key, ok := cacheKey(src)
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	objs, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	return deepCopyAll(objs), true
}

// put caches copies of objs for src, evicting the oldest entry if the cache
// is full.
func (c *manifestCache) put(src SourceRef, objs []*unstructured.Unstructured) {
	key, ok := cacheKey(src)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		return
	}
	if len(c.order) >= c.size {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
	c.entries[key] = deepCopyAll(objs)
	c.order = append(c.order, key)
}

func deepCopyAll(objs []*unstructured.Unstructured) []*unstructured.Unstructured {
	out := make([]*unstructured.Unstructured, len(objs))
	for i, obj := range objs {
		out[i] = obj.DeepCopy()
	}
	return out
}
