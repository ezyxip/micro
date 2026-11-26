// Package s3scans streams answer-sheet scans to a private S3 bucket.
package s3scans

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const MaxSize int64 = 20 << 20
const partSize = 5 << 20

var ErrTooLarge = errors.New("scan exceeds size limit")

type Storage struct {
	client *minio.Core
	bucket string
}

func New(endpoint, bucket, region, accessKey, secretKey string) (*Storage, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") || bucket == "" || region == "" || accessKey == "" || secretKey == "" {
		return nil, errors.New("invalid S3 scan storage settings")
	}
	core, err := minio.NewCore(u.Host, &minio.Options{
		Creds: credentials.NewStaticV4(accessKey, secretKey, ""), Secure: u.Scheme == "https", Region: region, BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, err
	}
	return &Storage{client: core, bucket: bucket}, nil
}

func (s *Storage) Put(ctx context.Context, key, contentType string, src io.Reader) (size int64, err error) {
	upload, err := s.client.NewMultipartUpload(ctx, s.bucket, key, minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		return 0, err
	}
	complete := false
	defer func() {
		if !complete {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			err = errors.Join(err, s.client.AbortMultipartUpload(cleanup, s.bucket, key, upload))
		}
	}()
	buffer := make([]byte, partSize)
	limited := io.LimitReader(src, MaxSize+1)
	var parts []minio.CompletePart
	for {
		n, readErr := io.ReadFull(limited, buffer)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return 0, readErr
		}
		size += int64(n)
		if size > MaxSize {
			return 0, ErrTooLarge
		}
		if n == 0 {
			break
		}
		number := len(parts) + 1
		part, err := s.client.PutObjectPart(ctx, s.bucket, key, upload, number, bytes.NewReader(buffer[:n]), int64(n), minio.PutObjectPartOptions{})
		if err != nil {
			return 0, err
		}
		parts = append(parts, minio.CompletePart{PartNumber: number, ETag: part.ETag})
		if readErr == io.ErrUnexpectedEOF {
			break
		}
	}
	if size == 0 {
		return 0, errors.New("empty scan")
	}
	if _, err := s.client.CompleteMultipartUpload(ctx, s.bucket, key, upload, parts, minio.PutObjectOptions{}); err != nil {
		return 0, err
	}
	complete = true
	return size, nil
}

func (s *Storage) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, _, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	return body, err
}

func (s *Storage) Delete(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}
