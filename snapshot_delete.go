package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const snapshotDeleting = "deleting"

func (jobs *repositoryJobs) deleteSnapshotHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reviewURL := "/admin/licenses/" + id
	if !validOrderCredential(id) {
		http.NotFound(w, r)
		return
	}
	if !jobs.parseAdminReviewForm(w, r, reviewURL+"/delete") {
		return
	}
	if r.PostForm.Get("confirm_delete") != "yes" {
		http.Error(w, "Confirm that you want to delete the run and its PDFs.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err := jobs.store.update(ctx, "snapshot", id, func(snapshot *storedRecord) error {
		if snapshot.Status != "ready" && snapshot.Status != snapshotDeleting {
			return errConflict
		}
		snapshot.Status = snapshotDeleting
		return nil
	})
	if err != nil {
		writeJobError(w, err)
		return
	}
	// The version check in putOrder prevents new linked orders once deletion
	// has started. Use a consistent read to include orders created before it.
	quotes, hasOrders, err := jobs.store.snapshotOrders(ctx, id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if hasOrders {
		err := jobs.store.update(ctx, "snapshot", id, func(snapshot *storedRecord) error {
			if snapshot.Status != snapshotDeleting {
				return errConflict
			}
			snapshot.Status = "ready"
			return nil
		})
		if err != nil {
			writeJobError(w, err)
			return
		}
		http.Error(w, "This run has a checkout or order and cannot be deleted.", http.StatusConflict)
		return
	}
	if err := jobs.deleteSnapshotArtifacts(ctx, "snapshots/"+id); err != nil {
		writeJobError(w, err)
		return
	}

	for _, quote := range quotes {
		if _, err := jobs.store.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: &jobs.store.table, Key: recordKey("order", quote),
		}); err != nil {
			writeJobError(w, err)
			return
		}
	}

	err = jobs.store.update(ctx, "site", "featured", func(site *storedRecord) error {
		site.FeaturedIDs = slices.DeleteFunc(site.FeaturedIDs, func(featured string) bool { return featured == id })
		delete(site.FeaturedItemCopy, id)
		return nil
	})
	if err != nil && !errors.Is(err, errNotFound) {
		writeJobError(w, err)
		return
	}
	_, err = jobs.store.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: &jobs.store.table, Key: recordKey("snapshot", id),
	})
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses", http.StatusSeeOther)
}

func (s *dynamoStore) snapshotOrders(ctx context.Context, id string) (quotes []string, hasOrders bool, err error) {
	pages := dynamodb.NewScanPaginator(s.client, &dynamodb.ScanInput{
		TableName: &s.table, ConsistentRead: aws.Bool(true), ProjectionExpression: aws.String("#data"),
		FilterExpression:          aws.String("#kind = :order"),
		ExpressionAttributeNames:  map[string]string{"#data": "data", "#kind": "kind"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":order": &types.AttributeValueMemberS{Value: "order"}},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, false, err
		}
		for _, item := range page.Items {
			order, err := decodeRecord(item)
			if err != nil {
				return nil, false, err
			}
			if order.Snapshot != id {
				continue
			}
			if order.QuoteExpires == 0 || order.SessionExpires != 0 || order.Session != "" || order.Paid != 0 {
				return nil, true, nil
			}
			quotes = append(quotes, order.ID)
		}
	}
	return quotes, false, nil
}

func (jobs *repositoryJobs) deleteSnapshotArtifacts(ctx context.Context, prefix string) error {
	switch store := jobs.artifacts.(type) {
	case *localArtifacts:
		dir, err := store.path(prefix)
		if err != nil {
			return err
		}
		return os.RemoveAll(dir)
	case *s3Artifacts:
		for {
			page, err := store.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
				Bucket: aws.String(store.bucket), Prefix: aws.String(prefix + "/"),
			})
			if err != nil || len(page.Contents) == 0 {
				return err
			}
			keys := make([]s3types.ObjectIdentifier, 0, len(page.Contents))
			for _, object := range page.Contents {
				keys = append(keys, s3types.ObjectIdentifier{Key: object.Key})
			}
			result, err := store.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(store.bucket), Delete: &s3types.Delete{Objects: keys, Quiet: aws.Bool(true)},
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
