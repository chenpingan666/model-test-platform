package artifacts

import (
	"context"
	"io"
)

type PutRequest struct {
	Key         string
	Body        io.Reader
	ContentType string
	Metadata    map[string]string
}

type PutResult struct {
	ObjectURI string
	SizeBytes int64
	Checksum  string
}

type Store interface {
	Put(ctx context.Context, req PutRequest) (PutResult, error)
	Get(ctx context.Context, objectURI string) (io.ReadCloser, error)
}
