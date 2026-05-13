package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	platformstorage "model-test-platform/server/internal/platform/storage"
)

type PlatformStore struct {
	Store platformstorage.Store
}

func NewPlatformStore(store platformstorage.Store) PlatformStore {
	return PlatformStore{Store: store}
}

func (s PlatformStore) Put(ctx context.Context, req PutRequest) (PutResult, error) {
	if s.Store == nil {
		return PutResult{}, fmt.Errorf("platform storage store is nil")
	}
	body := req.Body
	if body == nil {
		body = bytes.NewReader(nil)
	}
	hasher := sha256.New()
	counter := &countingReader{reader: io.TeeReader(body, hasher)}
	key := strings.TrimLeft(filepath.ToSlash(filepath.Clean(req.Key)), "/")
	if key == "." || key == "" {
		return PutResult{}, fmt.Errorf("artifact key is required")
	}
	if err := s.Store.Put(ctx, key, counter, platformstorage.PutOptions{ContentType: req.ContentType}); err != nil {
		return PutResult{}, err
	}
	objectURI, err := s.Store.URL(ctx, key)
	if err != nil {
		return PutResult{}, err
	}
	return PutResult{
		ObjectURI: objectURI,
		SizeBytes: counter.count,
		Checksum:  hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

func (s PlatformStore) Get(ctx context.Context, objectURI string) (io.ReadCloser, error) {
	if s.Store == nil {
		return nil, fmt.Errorf("platform storage store is nil")
	}
	object, err := s.Store.Get(ctx, objectURI)
	if err != nil {
		return nil, err
	}
	return object.Reader, nil
}

type countingReader struct {
	reader io.Reader
	count  int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.count += int64(n)
	return n, err
}
