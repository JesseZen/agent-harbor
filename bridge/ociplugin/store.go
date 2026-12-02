package ociplugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	imageManifest = "application/vnd.oci.image.manifest.v1+json"
	imageIndex    = "application/vnd.oci.image.index.v1+json"
	emptyMedia    = "application/vnd.oci.empty.v1+json"
	indexArtifact = "application/vnd.agent-harbor.restic.index.v1+json"
	rootArtifact  = "application/vnd.agent-harbor.restic.root.v1+json"
	shardArtifact = "application/vnd.agent-harbor.restic.shard.v1+json"
	catalogMedia  = "application/vnd.agent-harbor.restic.catalog.v1+json"
	blobMedia     = "application/vnd.agent-harbor.restic.blob.v1"

	shardSize       = 500
	maxUpload       = 512 << 20
	maxManifestSize = 16 << 20
	maxCatalogSize  = 128 << 20
	maxBatch        = 64
	batchWindow     = 10 * time.Millisecond
)

var (
	hexID       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	emptyConfig = descriptor{
		MediaType: emptyMedia,
		Digest:    "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a",
		Size:      2,
	}
	errNotFound        = errors.New("OCI object not found")
	errConflict        = errors.New("OCI repository changed since it was opened")
	errUncertain       = errors.New("could not confirm whether the OCI root was committed")
	errUninitialized   = errors.New("OCI repository has not been initialized")
	errInvalidManifest = errors.New("invalid OCI backup manifest")
	errInvalidCatalog  = errors.New("invalid OCI backup catalog")
)

type fileRecord struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type catalog struct {
	Version  int                   `json:"version"`
	Revision uint64                `json:"revision"`
	Files    map[string]fileRecord `json:"files"`
}

type descriptor struct {
	MediaType    string `json:"mediaType"`
	Digest       string `json:"digest"`
	Size         int64  `json:"size"`
	ArtifactType string `json:"artifactType,omitempty"`
}

func describe(data []byte, media string) descriptor {
	sum := sha256.Sum256(data)
	return descriptor{MediaType: media, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

func (d descriptor) matches(actual descriptor) bool {
	return d.MediaType == actual.MediaType && d.Digest == actual.Digest && d.Size == actual.Size
}

type image struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	ArtifactType  string       `json:"artifactType"`
	Config        *descriptor  `json:"config,omitempty"`
	Layers        []descriptor `json:"layers,omitempty"`
	Manifests     []descriptor `json:"manifests,omitempty"`
}

func manifest(artifact string, layers []descriptor) image {
	return image{SchemaVersion: 2, MediaType: imageManifest, ArtifactType: artifact, Config: &emptyConfig, Layers: layers}
}

func decodeImage(data []byte, d descriptor) (image, error) {
	var img image
	if err := json.Unmarshal(data, &img); err != nil || img.SchemaVersion != 2 || img.MediaType != d.MediaType {
		return image{}, errInvalidManifest
	}
	switch img.MediaType {
	case imageManifest:
		if img.Config == nil || *img.Config != emptyConfig || img.Layers == nil || img.Manifests != nil {
			return image{}, errInvalidManifest
		}
	case imageIndex:
		if img.Config != nil || img.Layers != nil || img.Manifests == nil {
			return image{}, errInvalidManifest
		}
	default:
		return image{}, errInvalidManifest
	}
	return img, nil
}

func validDigest(digest string) bool {
	return strings.HasPrefix(digest, "sha256:") && hexID.MatchString(digest[len("sha256:"):])
}

func activeLayers(files map[string]fileRecord) ([]descriptor, error) {
	unique := make(map[string]int64)
	for path, f := range files {
		_, _, kind := resticPath("/" + path)
		if kind != pathFile || !validDigest(f.Digest) || f.Size < 0 || f.Size > maxUpload {
			return nil, errInvalidCatalog
		}
		if size, exists := unique[f.Digest]; exists && size != f.Size {
			return nil, errInvalidCatalog
		}
		unique[f.Digest] = f.Size
	}
	layers := make([]descriptor, 0, len(unique))
	for _, digest := range slices.Sorted(maps.Keys(unique)) {
		layers = append(layers, descriptor{MediaType: blobMedia, Digest: digest, Size: unique[digest]})
	}
	return layers, nil
}

type committedState struct {
	catalog catalog
	root    string
	shards  map[string]struct{}
}

type store struct {
	registry *registry
	loadOnce sync.Once
	loadErr  error
	state    atomic.Pointer[committedState]

	writes     chan mutation
	done       chan struct{}
	unresolved atomic.Bool
}

type mutation struct {
	key    string
	file   fileRecord
	remove bool
	create bool
	result chan error
}

func newStore(r *registry) *store {
	s := &store{registry: r, writes: make(chan mutation, maxBatch), done: make(chan struct{})}
	go s.run()
	return s
}

// close follows HTTP shutdown, after all handlers have finished submitting.
func (s *store) close() error {
	close(s.writes)
	<-s.done
	if s.unresolved.Load() {
		return errUncertain
	}
	return nil
}

func (s *store) snapshot() (*committedState, error) {
	s.loadOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), registryTimeout)
		defer cancel()
		state, err := s.load(ctx)
		s.loadErr = err
		if err == nil {
			s.state.Store(state)
		}
	})
	return s.state.Load(), s.loadErr
}

func (s *store) load(ctx context.Context) (*committedState, error) {
	r := s.registry
	body, root, err := r.getManifest(ctx, r.tag)
	if errors.Is(err, errNotFound) {
		return &committedState{catalog: catalog{Version: 1}}, nil
	}
	if err != nil {
		return nil, err
	}
	img, err := decodeImage(body, root)
	if err != nil {
		return nil, err
	}
	state := &committedState{root: root.Digest}
	var catalogBlob descriptor
	var layers []descriptor
	switch {
	case img.MediaType == imageManifest && img.ArtifactType == indexArtifact:
		if len(img.Layers) == 0 || len(img.Layers) > shardSize+1 {
			return nil, errInvalidManifest
		}
		catalogBlob, layers = img.Layers[0], img.Layers[1:]
	case img.MediaType == imageIndex && img.ArtifactType == rootArtifact:
		catalogBlob, layers, state.shards, err = s.loadIndex(ctx, img)
		if err != nil {
			return nil, err
		}
	default:
		return nil, errInvalidManifest
	}
	state.catalog, err = s.loadCatalog(ctx, catalogBlob, layers)
	if err != nil {
		return nil, err
	}
	if f, ok := state.catalog.Files["config"]; ok {
		if err := s.verifyConfig(ctx, f); err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("OCI backup catalog is missing restic config")
	}
	return state, nil
}

func (s *store) loadIndex(ctx context.Context, img image) (descriptor, []descriptor, map[string]struct{}, error) {
	shards := make(map[string]struct{})
	var catalogBlob descriptor
	var layers []descriptor
	previousShardSize := shardSize
	for _, child := range img.Manifests {
		if child.MediaType != imageManifest || !validDigest(child.Digest) || child.Size <= 0 || child.Size > maxManifestSize {
			return descriptor{}, nil, nil, errInvalidManifest
		}
		body, actual, err := s.registry.getManifest(ctx, child.Digest)
		if err != nil {
			return descriptor{}, nil, nil, err
		}
		sub, err := decodeImage(body, actual)
		if err != nil || !child.matches(actual) || (child.ArtifactType != "" && child.ArtifactType != sub.ArtifactType) {
			return descriptor{}, nil, nil, errInvalidManifest
		}
		switch sub.ArtifactType {
		case catalogMedia:
			if catalogBlob.Digest != "" || len(sub.Layers) != 1 {
				return descriptor{}, nil, nil, errInvalidManifest
			}
			catalogBlob = sub.Layers[0]
		case shardArtifact:
			if previousShardSize != shardSize || len(sub.Layers) == 0 || len(sub.Layers) > shardSize {
				return descriptor{}, nil, nil, errInvalidManifest
			}
			previousShardSize = len(sub.Layers)
			shards[child.Digest] = struct{}{}
			layers = append(layers, sub.Layers...)
		default:
			return descriptor{}, nil, nil, errInvalidManifest
		}
	}
	if len(layers) <= shardSize {
		return descriptor{}, nil, nil, errInvalidManifest
	}
	return catalogBlob, layers, shards, nil
}

func (s *store) loadCatalog(ctx context.Context, d descriptor, layers []descriptor) (catalog, error) {
	if d.MediaType != catalogMedia || !validDigest(d.Digest) || d.Size <= 0 || d.Size > maxCatalogSize {
		return catalog{}, errInvalidCatalog
	}
	resp, err := s.registry.blob(ctx, http.MethodGet, d.Digest, "")
	if err != nil {
		return catalog{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return catalog{}, statusError("read OCI backup catalog", resp)
	}
	body, err := readLimited(resp.Body, d.Size)
	if err != nil || !d.matches(describe(body, catalogMedia)) || checkBlobHeaders(resp, d.Digest, d.Size) != nil {
		return catalog{}, errInvalidCatalog
	}
	var cat catalog
	if err := json.Unmarshal(body, &cat); err != nil || cat.Version != 1 || cat.Revision == 0 || cat.Files == nil {
		return catalog{}, errInvalidCatalog
	}
	active, err := activeLayers(cat.Files)
	if err != nil || !slices.Equal(active, layers) {
		return catalog{}, errInvalidCatalog
	}
	return cat, nil
}

func (s *store) verifyConfig(ctx context.Context, f fileRecord) error {
	resp, err := s.registry.blob(ctx, http.MethodGet, f.Digest, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError("read restic config blob", resp)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(resp.Body, f.Size+1))
	if err != nil || n != f.Size || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != f.Digest ||
		checkBlobHeaders(resp, f.Digest, f.Size) != nil {
		return errors.New("invalid restic config blob")
	}
	return nil
}

func (s *store) submit(m mutation) error {
	if _, err := s.snapshot(); err != nil {
		return err
	}
	m.result = make(chan error, 1)
	s.writes <- m
	return <-m.result
}

func (s *store) run() {
	defer close(s.done)
	for first := range s.writes {
		batch := []mutation{first}
		timer := time.NewTimer(batchWindow)
	collect:
		for len(batch) < maxBatch {
			select {
			case next, ok := <-s.writes:
				if !ok {
					break collect
				}
				batch = append(batch, next)
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()

		err := errUncertain
		if !s.unresolved.Load() {
			err = s.commit(batch)
			if errors.Is(err, errUncertain) {
				s.unresolved.Store(true)
			}
		}
		for _, m := range batch {
			m.result <- err
		}
	}
}

func (s *store) commit(batch []mutation) error {
	current := s.state.Load()
	next := &committedState{catalog: current.catalog}
	next.catalog.Files = maps.Clone(current.catalog.Files)
	onlyCreate := true
	for _, m := range batch {
		onlyCreate = onlyCreate && m.create
		switch {
		case m.create:
			if next.catalog.Files == nil {
				next.catalog.Files = make(map[string]fileRecord)
			}
		case next.catalog.Files == nil:
			return errUninitialized
		case m.remove && m.key == "config":
			return errors.New("removing restic config is unsupported")
		case m.remove:
			delete(next.catalog.Files, m.key)
		default:
			next.catalog.Files[m.key] = m.file
		}
	}
	if current.root != "" && onlyCreate {
		return nil
	}
	if _, haveConfig := next.catalog.Files["config"]; !haveConfig {
		// Restic creates the repository and saves its keys before config.
		// Keep those records local until the first complete root can be published.
		s.state.Store(next)
		return nil
	}
	if next.catalog.Revision == math.MaxUint64 {
		return errors.New("OCI backup catalog revision exhausted")
	}
	next.catalog.Revision++

	ctx, cancel := context.WithTimeout(context.Background(), registryTimeout)
	defer cancel()
	r := s.registry
	if current.root == "" {
		if err := r.ensureBlob(ctx, emptyConfig.Digest, byteBody([]byte("{}"))); err != nil {
			return err
		}
	}
	body, d, err := s.prepareRoot(ctx, current, next)
	if err != nil {
		return err
	}
	// Standard OCI manifest PUT has no guaranteed compare-and-swap. This
	// check narrows the race window under Harbor's single-writer policy.
	remote, err := r.headManifestDigest(ctx, r.tag)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	if remote != current.root {
		return errConflict
	}
	if err := r.putManifest(ctx, r.tag, d, body); err != nil {
		if !errors.Is(err, errRegistryTransport) {
			return err
		}
		confirmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, confirmed, confirmErr := r.getManifest(confirmCtx, r.tag)
		// Even a valid old digest or 404 cannot rule out an in-flight PUT.
		if confirmErr != nil || confirmed.Digest != d.Digest {
			return errUncertain
		}
	}
	next.root = d.Digest
	s.state.Store(next)
	return nil
}

func (s *store) prepareRoot(ctx context.Context, current, next *committedState) ([]byte, descriptor, error) {
	layers, err := activeLayers(next.catalog.Files)
	if err != nil {
		return nil, descriptor{}, err
	}
	cat, err := json.Marshal(next.catalog)
	if err != nil || len(cat) > maxCatalogSize {
		return nil, descriptor{}, errInvalidCatalog
	}
	catBlob := describe(cat, catalogMedia)
	if err := s.registry.ensureBlob(ctx, catBlob.Digest, byteBody(cat)); err != nil {
		return nil, descriptor{}, err
	}
	if len(layers) <= shardSize {
		return encodeImage(manifest(indexArtifact, append([]descriptor{catBlob}, layers...)))
	}
	catalogManifest, err := s.putChild(ctx, manifest(catalogMedia, []descriptor{catBlob}), nil)
	if err != nil {
		return nil, descriptor{}, err
	}
	children := []descriptor{catalogManifest}
	next.shards = make(map[string]struct{})
	for shard := range slices.Chunk(layers, shardSize) {
		child, err := s.putChild(ctx, manifest(shardArtifact, shard), current.shards)
		if err != nil {
			return nil, descriptor{}, err
		}
		next.shards[child.Digest] = struct{}{}
		children = append(children, child)
	}
	return encodeImage(image{SchemaVersion: 2, MediaType: imageIndex, ArtifactType: rootArtifact, Manifests: children})
}

func (s *store) putChild(ctx context.Context, img image, cached map[string]struct{}) (descriptor, error) {
	body, d, err := encodeImage(img)
	if err != nil {
		return descriptor{}, err
	}
	if _, ok := cached[d.Digest]; !ok {
		if err := s.registry.putManifest(ctx, d.Digest, d, body); err != nil {
			return descriptor{}, err
		}
	}
	d.ArtifactType = img.ArtifactType
	return d, nil
}

func encodeImage(img image) ([]byte, descriptor, error) {
	body, err := json.Marshal(img)
	if err != nil || len(body) > maxManifestSize {
		return nil, descriptor{}, errInvalidManifest
	}
	return body, describe(body, img.MediaType), nil
}
