package objectstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"frametide/internal/apperr"
	"frametide/internal/media"
)

type RustFS struct {
	client *s3.Client
	signer *s3.PresignClient
	bucket string
	limits media.Limits
}

func New(ctx context.Context, limits media.Limits, endpoint, bucket, key, secret string) (*RustFS, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || key == "" || secret == "" || bucket == "" {
		return nil, errors.New("invalid object storage configuration")
	}
	client := s3.New(s3.Options{BaseEndpoint: &endpoint, Region: "us-east-1", UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(key, secret, ""), RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired})
	if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &bucket}); err != nil {
		if _, createErr := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket}); createErr != nil {
			if _, err = client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &bucket}); err != nil {
				return nil, errors.New("cannot access private RustFS bucket")
			}
		}
	}
	return &RustFS{client, s3.NewPresignClient(client), bucket, limits}, nil
}

func (s *RustFS) Bucket() string { return s.bucket }

func (s *RustFS) PutURL(ctx context.Context, a media.Asset) (string, error) {
	// Round down the lifetime so retries cannot extend the deadline persisted in Postgres.
	ttl := time.Until(a.PutExpiresAt).Truncate(time.Second) - time.Second
	if ttl <= 0 {
		return "", apperr.UploadExpired
	}
	req, err := s.signer.PresignPutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey, IfNoneMatch: aws.String("*"), ContentType: aws.String("video/mp4"), ContentLength: &a.DeclaredBytes}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil {
		return "", apperr.Unavailable
	}
	u, err := url.Parse(req.URL)
	if err != nil || req.SignedHeader.Get("If-None-Match") != "*" {
		return "", apperr.Internal
	}
	signed := ";" + u.Query().Get("X-Amz-SignedHeaders") + ";"
	if !strings.Contains(signed, ";if-none-match;") || !strings.Contains(signed, ";content-length;") {
		return "", apperr.Internal
	}
	return req.URL, nil
}

func (s *RustFS) Head(ctx context.Context, a media.Asset) (int64, string, error) {
	obj, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey})
	if err != nil {
		var ae smithy.APIError
		if errors.As(err, &ae) && (ae.ErrorCode() == "NotFound" || ae.ErrorCode() == "NoSuchKey") {
			return 0, "", apperr.ObjectMissing
		}
		return 0, "", apperr.Unavailable
	}
	return aws.ToInt64(obj.ContentLength), aws.ToString(obj.ETag), nil
}

func (s *RustFS) Open(ctx context.Context, a media.Asset) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey, IfMatch: &a.ETag})
	if err != nil {
		return nil, apperr.Unavailable
	}
	if aws.ToInt64(obj.ContentLength) != a.Bytes || aws.ToString(obj.ETag) != a.ETag {
		obj.Body.Close()
		return nil, apperr.UploadConflict
	}
	return obj.Body, nil
}

func (s *RustFS) Delete(ctx context.Context, a media.Asset) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey})
	if err != nil {
		return apperr.Unavailable
	}
	return nil
}

func (s *RustFS) GetURL(ctx context.Context, a media.Asset) (string, error) {
	ttl, mime := time.Duration(s.limits.PlaybackSeconds)*time.Second, "video/mp4"
	if a.Kind != media.Source {
		ttl, mime = time.Duration(s.limits.CoverSeconds)*time.Second, "image/jpeg"
	}
	req, err := s.signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey,
		ResponseContentType: aws.String(mime), ResponseCacheControl: aws.String("private, no-store")}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil {
		return "", apperr.Unavailable
	}
	return req.URL, nil
}

func (s *RustFS) WriteCover(ctx context.Context, a media.Asset, data []byte) (string, error) {
	out, err := s.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey, Body: bytes.NewReader(data), ContentType: aws.String("image/jpeg"), IfNoneMatch: aws.String("*")})
	if err != nil {
		return "", apperr.Unavailable
	}
	return aws.ToString(out.ETag), nil
}

func (s *RustFS) WriteSource(ctx context.Context, a media.Asset, data io.ReadSeeker) (string, error) {
	out, err := s.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &a.ObjectKey, ContentLength: &a.Bytes, ContentType: aws.String("video/mp4"), IfNoneMatch: aws.String("*"), Body: data})
	if err != nil {
		return "", apperr.Unavailable
	}
	return aws.ToString(out.ETag), nil
}
