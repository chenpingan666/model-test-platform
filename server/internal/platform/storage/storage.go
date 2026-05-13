package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"model-test-platform/server/internal/config"
)

var ErrNotFound = errors.New("object not found")

type Object struct {
	Key         string
	ContentType string
	Size        int64
	Reader      io.ReadCloser
}

type PutOptions struct {
	ContentType string
}

type Store interface {
	Put(ctx context.Context, key string, body io.Reader, opts PutOptions) error
	Get(ctx context.Context, key string) (Object, error)
	Delete(ctx context.Context, key string) error
	URL(ctx context.Context, key string) (string, error)
}

func New(cfg config.StorageConfig) (Store, error) {
	switch cfg.Driver {
	case "local":
		return NewLocalStore(cfg.LocalRoot, cfg.PublicBaseURL)
	case "s3":
		return nil, fmt.Errorf("s3 storage driver is configured but not implemented in this skeleton")
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", cfg.Driver)
	}
}

type LocalStore struct {
	root        string
	publicBase  string
	contentType map[string]string
}

func NewLocalStore(root, publicBase string) (*LocalStore, error) {
	if root == "" {
		return nil, fmt.Errorf("local storage root is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve local storage root: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create local storage root: %w", err)
	}
	return &LocalStore{
		root:        absRoot,
		publicBase:  strings.TrimRight(publicBase, "/"),
		contentType: map[string]string{},
	}, nil
}

func (s *LocalStore) Put(_ context.Context, key string, body io.Reader, opts PutOptions) error {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create object parent: %w", err)
	}
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create object: %w", err)
	}
	defer file.Close()
	if _, err := io.Copy(file, body); err != nil {
		return fmt.Errorf("write object: %w", err)
	}
	if opts.ContentType != "" {
		s.contentType[key] = opts.ContentType
	}
	return nil
}

func (s *LocalStore) Get(_ context.Context, key string) (Object, error) {
	normalizedKey, err := s.keyFromURI(key)
	if err != nil {
		return Object{}, err
	}
	path, err := s.pathFor(normalizedKey)
	if err != nil {
		return Object{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, fmt.Errorf("open object: %w", err)
	}
	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return Object{}, fmt.Errorf("stat object: %w", err)
	}
	return Object{
		Key:         normalizedKey,
		ContentType: s.contentType[normalizedKey],
		Size:        stat.Size(),
		Reader:      file,
	}, nil
}

func (s *LocalStore) Delete(_ context.Context, key string) error {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("delete object: %w", err)
	}
	delete(s.contentType, key)
	return nil
}

func (s *LocalStore) URL(_ context.Context, key string) (string, error) {
	if _, err := s.pathFor(key); err != nil {
		return "", err
	}
	if s.publicBase == "" {
		return "file://" + filepath.ToSlash(filepath.Join(s.root, filepath.Clean(key))), nil
	}
	return s.publicBase + "/" + strings.TrimLeft(filepath.ToSlash(filepath.Clean(key)), "/"), nil
}

func (s *LocalStore) pathFor(key string) (string, error) {
	cleanKey := filepath.Clean(strings.TrimLeft(key, "/"))
	if cleanKey == "." || strings.HasPrefix(cleanKey, "..") || filepath.IsAbs(cleanKey) {
		return "", fmt.Errorf("invalid object key %q", key)
	}
	path := filepath.Join(s.root, cleanKey)
	if !strings.HasPrefix(path, s.root+string(os.PathSeparator)) && path != s.root {
		return "", fmt.Errorf("object key escapes storage root")
	}
	return path, nil
}

func (s *LocalStore) keyFromURI(value string) (string, error) {
	if s.publicBase != "" {
		prefix := strings.TrimRight(s.publicBase, "/") + "/"
		if strings.HasPrefix(value, prefix) {
			return strings.TrimPrefix(value, prefix), nil
		}
	}
	if parsed, err := url.Parse(value); err == nil && parsed.Scheme == "file" {
		path := filepath.Clean(parsed.Path)
		rel, err := filepath.Rel(s.root, path)
		if err != nil {
			return "", fmt.Errorf("resolve local object URI: %w", err)
		}
		return rel, nil
	}
	return value, nil
}
