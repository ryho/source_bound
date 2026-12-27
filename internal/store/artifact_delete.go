package store

import (
	"context"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"os"
)

func DeleteSnapshotArtifacts(ctx context.Context, artifacts ArtifactStorage, prefix string) error {
	switch store := artifacts.(type) {
	case *LocalArtifacts:
		dir, err := store.Path(prefix)
		if err != nil {
			return err
		}
		return os.RemoveAll(dir)
	case *S3Artifacts:
		for {
			page, err := store.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
				Bucket: aws.String(store.Bucket), Prefix: aws.String(prefix + "/"),
			})
			if err != nil || len(page.Contents) == 0 {
				return err
			}
			keys := make([]s3types.ObjectIdentifier, 0, len(page.Contents))
			for _, object := range page.Contents {
				keys = append(keys, s3types.ObjectIdentifier{Key: object.Key})
			}
			result, err := store.Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(store.Bucket), Delete: &s3types.Delete{Objects: keys, Quiet: aws.Bool(true)},
			})
			if err != nil {
				return err
			}
			if len(result.Errors) > 0 {
				return fmt.Errorf("delete snapshot PDFs: %s", aws.ToString(result.Errors[0].Message))
			}
		}
	default:
		return errors.New("snapshot artifact storage is not configured")
	}
}
