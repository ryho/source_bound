package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type ArtifactStorage interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	DownloadURL(ctx context.Context, key string) (string, error)
}

type S3Artifacts struct {
	Bucket string
	Client *s3.Client
	signer *s3.PresignClient
}

func OpenS3Artifacts(ctx context.Context, bucket string) (*S3Artifacts, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS configuration: %w", err)
	}
	if cfg.Region == "" {
		return nil, errors.New("SOURCEBOUND_S3_BUCKET requires an AWS region")
	}
	client := s3.NewFromConfig(cfg)
	return &S3Artifacts{Bucket: bucket, Client: client, signer: s3.NewPresignClient(client)}, nil
}

func (store *S3Artifacts) Put(ctx context.Context, key string, data []byte) error {
	_, err := store.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(store.Bucket), Key: aws.String(key),
		Body: bytes.NewReader(data), ContentType: aws.String("application/pdf"),
	})
	return err
}

func (store *S3Artifacts) Get(ctx context.Context, key string) ([]byte, error) {
	object, err := store.Client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(store.Bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	defer object.Body.Close()
	return io.ReadAll(object.Body)
}

func (store *S3Artifacts) DownloadURL(ctx context.Context, key string) (string, error) {
	request, err := store.signer.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(store.Bucket), Key: aws.String(key),
	}, s3.WithPresignExpires(6*time.Hour))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func (store *S3Artifacts) PublicDownloadURL(ctx context.Context, key string) (string, error) {
	request, err := store.signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(store.Bucket), Key: aws.String(key)}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func ArtifactKey(prefix string, number int, name string) string {
	return fmt.Sprintf("%s/volume-%d/%s.pdf", prefix, number, name)
}
