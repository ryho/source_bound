package main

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

type artifactStorage interface {
	put(ctx context.Context, key string, data []byte) error
	get(ctx context.Context, key string) ([]byte, error)
	downloadURL(ctx context.Context, key string) (string, error)
}

type s3Artifacts struct {
	bucket string
	client *s3.Client
	signer *s3.PresignClient
}

func openS3Artifacts(ctx context.Context, bucket string) (*s3Artifacts, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS configuration: %w", err)
	}
	if cfg.Region == "" {
		return nil, errors.New("SOURCEBOUND_S3_BUCKET requires an AWS region")
	}
	client := s3.NewFromConfig(cfg)
	return &s3Artifacts{bucket: bucket, client: client, signer: s3.NewPresignClient(client)}, nil
}

func (store *s3Artifacts) put(ctx context.Context, key string, data []byte) error {
	_, err := store.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(store.bucket), Key: aws.String(key),
		Body: bytes.NewReader(data), ContentType: aws.String("application/pdf"),
	})
	return err
}

func (store *s3Artifacts) get(ctx context.Context, key string) ([]byte, error) {
	object, err := store.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	defer object.Body.Close()
	return io.ReadAll(object.Body)
}

func (store *s3Artifacts) downloadURL(ctx context.Context, key string) (string, error) {
	request, err := store.signer.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(store.bucket), Key: aws.String(key),
	}, s3.WithPresignExpires(6*time.Hour))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func (store *s3Artifacts) publicDownloadURL(ctx context.Context, key string) (string, error) {
	request, err := store.signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(key)}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func artifactKey(prefix string, number int, name string) string {
	return fmt.Sprintf("%s/volume-%d/%s.pdf", prefix, number, name)
}

func (jobs *repositoryJobs) uploadArtifacts(ctx context.Context, prefix string, volumes []repositoryVolume) error {
	for i, volume := range volumes {
		for _, file := range []struct {
			name string
			data []byte
		}{{"download", volume.pdf}, {"interior", volume.printInterior}, {"cover", volume.printCover}} {
			if err := jobs.artifacts.put(ctx, artifactKey(prefix, i+1, file.name), file.data); err != nil {
				return fmt.Errorf("upload volume %d %s: %w", i+1, file.name, err)
			}
		}
	}
	return nil
}

func (jobs *repositoryJobs) readArtifact(ctx context.Context, prefix string, number int, name string, inline []byte) ([]byte, error) {
	if prefix == "" {
		return inline, nil
	}
	if jobs.artifacts == nil {
		return nil, errors.New("S3 storage must be configured to open this PDF")
	}
	return jobs.artifacts.get(ctx, artifactKey(prefix, number, name))
}
