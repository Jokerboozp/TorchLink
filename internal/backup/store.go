package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type storedObjectInfo struct {
	Size        int64
	ContentType string
	SHA256      string
}

type storedObject interface {
	io.ReadCloser
	Stat() (storedObjectInfo, error)
}

type objectStore interface {
	Ready(ctx context.Context) error
	EnsureBucket(ctx context.Context, bucket string) error
	PutFile(ctx context.Context, bucket, key, path, contentType, sha256Hex string) error
	GetObject(ctx context.Context, bucket, key string) (storedObject, error)
	StatObject(ctx context.Context, bucket, key string) (storedObjectInfo, error)
	DeletePrefix(ctx context.Context, bucket, prefix string) error
}

type minioObjectStore struct {
	client *minio.Client
}

type minioStoredObject struct {
	*minio.Object
}

func (o *minioStoredObject) Stat() (storedObjectInfo, error) {
	info, err := o.Object.Stat()
	if err != nil {
		return storedObjectInfo{}, err
	}
	return storedObjectInfo{Size: info.Size, ContentType: info.ContentType}, nil
}

func newMinioObjectStore(endpoint, accessKey, secretKey string, useTLS bool) (*minioObjectStore, error) {
	return newMinioObjectStoreWithRegion(endpoint, accessKey, secretKey, useTLS, "")
}

func newMinioObjectStoreWithRegion(endpoint, accessKey, secretKey string, useTLS bool, region string) (*minioObjectStore, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useTLS,
		Region: region,
	})
	if err != nil {
		return nil, err
	}
	return &minioObjectStore{client: client}, nil
}

func (m *minioObjectStore) Ready(ctx context.Context) error {
	_, err := m.client.ListBuckets(ctx)
	return err
}

func (m *minioObjectStore) EnsureBucket(ctx context.Context, bucket string) error {
	exists, err := m.client.BucketExists(ctx, bucket)
	if err != nil {
		return err
	}
	if !exists {
		return m.client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{})
	}
	return nil
}

func (m *minioObjectStore) PutFile(ctx context.Context, bucket, key, path, contentType, sha256Hex string) error {
	opts := minio.PutObjectOptions{ContentType: contentType}
	if sha256Hex != "" {
		opts.UserMetadata = map[string]string{"sha256": sha256Hex}
	}
	_, err := m.client.FPutObject(ctx, bucket, key, path, opts)
	return err
}

func (m *minioObjectStore) GetObject(ctx context.Context, bucket, key string) (storedObject, error) {
	obj, err := m.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	return &minioStoredObject{Object: obj}, nil
}

func (m *minioObjectStore) StatObject(ctx context.Context, bucket, key string) (storedObjectInfo, error) {
	info, err := m.client.StatObject(ctx, bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return storedObjectInfo{}, err
	}
	return storedObjectInfo{Size: info.Size, ContentType: info.ContentType, SHA256: info.UserMetadata["Sha256"]}, nil
}

func (m *minioObjectStore) DeletePrefix(ctx context.Context, bucket, prefix string) error {
	for object := range m.client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if object.Err != nil {
			return object.Err
		}
		if err := m.client.RemoveObject(ctx, bucket, object.Key, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
	}
	return nil
}

type localObjectStore struct {
	root     string
	readOnly bool
}

type localStoredObject struct {
	*os.File
}

func (o *localStoredObject) Stat() (storedObjectInfo, error) {
	info, err := o.File.Stat()
	if err != nil {
		return storedObjectInfo{}, err
	}
	return storedObjectInfo{Size: info.Size()}, nil
}

func newLocalObjectStore(root string) (*localObjectStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("local object store directory is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0o750); err != nil {
		return nil, err
	}
	return &localObjectStore{root: abs}, nil
}

func newReadOnlyLocalObjectStore(root string) (*localObjectStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("local object store directory is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &localObjectStore{root: abs, readOnly: true}, nil
}

func safeBucketName(v string) string {
	v = strings.ReplaceAll(v, "..", "_")
	v = strings.ReplaceAll(v, "/", "_")
	v = strings.ReplaceAll(v, "\\", "_")
	return v
}

func (l *localObjectStore) bucketRoot(bucket string) (string, error) {
	b := strings.TrimSpace(bucket)
	if b == "" || b == "." || b == ".." {
		return "", errors.New("invalid object bucket")
	}
	return filepath.Abs(filepath.Join(l.root, safeBucketName(b)))
}

func (l *localObjectStore) objectPath(bucket, key string) (string, error) {
	base, err := l.bucketRoot(bucket)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) {
		return "", errors.New("invalid object key")
	}
	target, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(key)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid object key")
	}
	return target, nil
}

func (l *localObjectStore) Ready(_ context.Context) error {
	info, err := os.Stat(l.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("local backup store path is not a directory")
	}
	return nil
}

func (l *localObjectStore) EnsureBucket(_ context.Context, bucket string) error {
	if l.readOnly {
		return errors.New("local object store is read-only")
	}
	base, err := l.bucketRoot(bucket)
	if err != nil {
		return err
	}
	return os.MkdirAll(base, 0o750)
}

func (l *localObjectStore) PutFile(_ context.Context, bucket, key, path, _, _ string) error {
	if l.readOnly {
		return errors.New("local object store is read-only")
	}
	target, err := l.objectPath(bucket, key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".put-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, copyErr := io.Copy(tmp, src)
	chmodErr := tmp.Chmod(0o640)
	closeErr := tmp.Close()
	if copyErr != nil || chmodErr != nil || closeErr != nil {
		_ = os.Remove(tmpName)
		return errors.Join(copyErr, chmodErr, closeErr)
	}
	if err = os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (l *localObjectStore) GetObject(_ context.Context, bucket, key string) (storedObject, error) {
	target, err := l.objectPath(bucket, key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	return &localStoredObject{File: f}, nil
}

func (l *localObjectStore) StatObject(_ context.Context, bucket, key string) (storedObjectInfo, error) {
	target, err := l.objectPath(bucket, key)
	if err != nil {
		return storedObjectInfo{}, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return storedObjectInfo{}, err
	}
	return storedObjectInfo{Size: info.Size()}, nil
}

func (l *localObjectStore) DeletePrefix(ctx context.Context, bucket, prefix string) error {
	if l.readOnly {
		return errors.New("local object store is read-only")
	}
	base, err := l.bucketRoot(bucket)
	if err != nil {
		return err
	}
	if _, err = os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	cleanPrefix := strings.TrimLeft(filepath.ToSlash(prefix), "/")
	if cleanPrefix == "" {
		return errors.New("refusing empty delete prefix")
	}
	var dirs []string
	err = filepath.WalkDir(base, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(base, p)
		if relErr != nil {
			return relErr
		}
		if strings.HasPrefix(filepath.ToSlash(rel), cleanPrefix) {
			if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			dirs = append(dirs, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		for dir != base && strings.HasPrefix(dir, base+string(filepath.Separator)) {
			if os.Remove(dir) != nil {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return nil
}
