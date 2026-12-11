package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const workspaceS3Marker = ".harbor-workspaces"

var errWorkspaceS3PublicationUnconfirmed = errors.New("could not create or confirm the isolated S3 completion record")
var errWorkspaceS3ReceiptConflict = errors.New("isolated S3 completion record does not match the checkpoint manifest")
var errWorkspaceS3ReceiptMissing = errors.New("isolated S3 completion record does not exist")

func workspaceS3HTTPStatus(err error) int {
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &status) {
		return status.HTTPStatusCode()
	}
	return 0
}

type workspaceCheckpointRef struct {
	InstanceID string `json:"instance_id"`
	SnapshotID string `json:"snapshot_id"`
}

func (r workspaceCheckpointRef) valid() bool {
	return validID(r.InstanceID) && validRestoreSnapshotID(r.SnapshotID)
}

type workspaceS3Target struct {
	endpoint, bucket, prefix string
	logicalID, instanceID    string
}

func parseNativeS3Location(repository string) (workspaceS3Target, error) {
	u, err := url.Parse(strings.TrimPrefix(repository, "s3:"))
	if err != nil || !strings.HasPrefix(repository, "s3:") || u.Hostname() == "" ||
		(u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return workspaceS3Target{}, errors.New("isolated S3 requires s3:https://endpoint/bucket[/prefix]")
	}
	p := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if strings.TrimSpace(u.Path) != u.Path || len(p[0]) < 3 || len(p[0]) > 63 ||
		strings.ContainsAny(p[0], " _\\") {
		return workspaceS3Target{}, errors.New("invalid isolated S3 bucket or prefix")
	}
	for _, part := range p {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\?#\x00\r\n") {
			return workspaceS3Target{}, errors.New("invalid isolated S3 bucket or prefix")
		}
	}
	return workspaceS3Target{endpoint: (&url.URL{Scheme: u.Scheme, Host: u.Host}).String(),
		bucket: p[0], prefix: strings.Join(p[1:], "/")}, nil
}

func parseWorkspaceS3(repository string) (workspaceS3Target, bool, error) {
	if !strings.HasPrefix(repository, "s3:") {
		return workspaceS3Target{}, false, nil
	}
	// Detect percent-encoded aliases too. The strict parser below rejects
	// aliases rather than allowing access to a scoped path as a plain repo.
	path, _ := url.PathUnescape(repository)
	marker := "/" + workspaceS3Marker + "/"
	if !strings.Contains(repository+"/", marker) && !strings.Contains(path+"/", marker) {
		return workspaceS3Target{}, false, nil
	}
	t, err := parseNativeS3Location(repository)
	if err != nil {
		return t, true, err
	}
	prefix, identity, ok := strings.Cut("/"+t.prefix, "/"+workspaceS3Marker+"/")
	parts := strings.Split(identity, "/")
	if !ok || len(parts) != 4 || parts[0] != "v1" || !validID(parts[1]) || !validID(parts[2]) || parts[3] != "repo" {
		return t, true, errors.New("invalid isolated S3 workspace repository path")
	}
	t.prefix, t.logicalID, t.instanceID = strings.TrimPrefix(prefix, "/"), parts[1], parts[2]
	return t, true, nil
}

func (t workspaceS3Target) logicalPrefix() string {
	prefix := t.prefix
	if prefix != "" {
		prefix += "/"
	}
	return prefix + workspaceS3Marker + "/v1/" + t.logicalID + "/"
}

func (t workspaceS3Target) instancePrefix() string {
	return t.logicalPrefix() + t.instanceID + "/"
}

func (t workspaceS3Target) repository() string {
	u, _ := url.Parse(t.endpoint)
	u.Path = "/" + t.bucket + "/" + t.instancePrefix() + "repo"
	return "s3:" + u.String()
}

func scopedS3Repository(base, instance string) (string, error) {
	if !validID(instance) {
		return "", errors.New("invalid isolated S3 workspace instance")
	}
	if target, scoped, err := parseWorkspaceS3(base); scoped {
		if err != nil {
			return "", err
		}
		if target.instanceID != instance {
			return "", errors.New("isolated S3 repository belongs to another workspace instance")
		}
		return target.repository(), nil
	}
	t, err := parseNativeS3Location(base)
	if err != nil {
		return "", err
	}
	t.logicalID, t.instanceID = instance, instance
	return t.repository(), nil
}

type workspaceS3Receipts struct {
	target workspaceS3Target
	client *s3.Client
}

func openWorkspaceS3Receipts(target workspaceS3Target, env []string) (*workspaceS3Receipts, error) {
	region := environmentValue(env, "AWS_DEFAULT_REGION")
	if region == "" {
		return nil, errors.New("isolated S3 requires AWS_DEFAULT_REGION")
	}
	access, secret := environmentValue(env, "AWS_ACCESS_KEY_ID"), environmentValue(env, "AWS_SECRET_ACCESS_KEY")
	if access == "" || secret == "" {
		return nil, errors.New("isolated S3 requires AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	token := environmentValue(env, "AWS_SESSION_TOKEN")
	cfg := aws.Config{
		Region: region,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: access, SecretAccessKey: secret, SessionToken: token}, nil
		}),
		HTTPClient: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		o.BaseEndpoint = aws.String(target.endpoint)
	})
	return &workspaceS3Receipts{target: target, client: client}, nil
}

type workspaceS3Receipt struct {
	Version     int                     `json:"version"`
	LogicalID   string                  `json:"logical_workspace_id"`
	InstanceID  string                  `json:"instance_id"`
	SnapshotID  string                  `json:"snapshot_id"`
	ManifestSHA string                  `json:"manifest_sha256"`
	Parent      *workspaceCheckpointRef `json:"parent,omitempty"`
}

func (r *workspaceS3Receipts) receiptPrefix() string {
	return r.target.instancePrefix() + "completed/"
}

func (r *workspaceS3Receipts) receiptKey(id string) string {
	return r.receiptPrefix() + id + ".json"
}

func (r *workspaceS3Receipts) receipt(id string, m backupManifest, manifestJSON []byte) workspaceS3Receipt {
	digest := sha256.Sum256(manifestJSON)
	return workspaceS3Receipt{Version: 1, LogicalID: r.target.logicalID, InstanceID: r.target.instanceID,
		SnapshotID: id, ManifestSHA: fmt.Sprintf("%x", digest[:]), Parent: m.ParentCheckpoint}
}

func (r *workspaceS3Receipts) publish(ctx context.Context, receipt workspaceS3Receipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	_, putErr := r.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(r.target.bucket), Key: aws.String(r.receiptKey(receipt.SnapshotID)),
		Body: bytes.NewReader(data), ContentType: aws.String("application/json"), IfNoneMatch: aws.String("*"),
	})
	if putErr == nil {
		return nil
	}
	// A retry or a lost response must prove the existing object matches, never replace it.
	verifyErr := r.verify(ctx, receipt)
	if verifyErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(verifyErr, errWorkspaceS3ReceiptConflict) {
		return verifyErr
	}
	switch status := workspaceS3HTTPStatus(putErr); status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return fmt.Errorf("isolated S3 rejected the completion record (HTTP %d)", status)
	}
	return errWorkspaceS3PublicationUnconfirmed
}

func (r *workspaceS3Receipts) verify(ctx context.Context, receipt workspaceS3Receipt) error {
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(r.target.bucket), Key: aws.String(r.receiptKey(receipt.SnapshotID)),
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch status := workspaceS3HTTPStatus(err); status {
		case http.StatusNotFound:
			return errWorkspaceS3ReceiptMissing
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("could not read the isolated S3 completion record (HTTP %d)", status)
		default:
			return errWorkspaceS3PublicationUnconfirmed
		}
	}
	defer out.Body.Close()
	const max = 4096
	data, err := io.ReadAll(io.LimitReader(out.Body, max+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errWorkspaceS3PublicationUnconfirmed
	}
	if len(data) > max {
		return fmt.Errorf("%w: invalid record size", errWorkspaceS3ReceiptConflict)
	}
	var stored workspaceS3Receipt
	if err := json.Unmarshal(data, &stored); err != nil {
		return fmt.Errorf("%w: invalid record JSON", errWorkspaceS3ReceiptConflict)
	}
	actual, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	expected, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return errWorkspaceS3ReceiptConflict
	}
	return nil
}

func (r *workspaceS3Receipts) completed(ctx context.Context) (map[string]bool, error) {
	prefix := r.receiptPrefix()
	pager := s3.NewListObjectsV2Paginator(r.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(r.target.bucket), Prefix: aws.String(prefix),
	})
	ids := map[string]bool{}
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("could not list isolated S3 completion records")
		}
		for _, object := range page.Contents {
			name := aws.ToString(object.Key)
			id, ok := strings.CutPrefix(name, prefix)
			id, suffix := strings.CutSuffix(id, ".json")
			if ok && suffix && validRestoreSnapshotID(id) {
				ids[id] = true
			}
		}
	}
	return ids, nil
}

// workspaceHistory discovers instances under the same logical workspace. It
// returns only receipts that still have a corresponding native restic snapshot.
func (r backupRestic) workspaceHistory(ctx context.Context) ([]resticBackupSnapshot, error) {
	if r.s3Receipts == nil {
		return nil, errors.New("workspace history requires an isolated S3 repository")
	}
	ids, err := r.s3Receipts.instances(ctx)
	if err != nil {
		return nil, err
	}
	history := []resticBackupSnapshot{}
	for _, id := range ids {
		instance := r
		receipts := *r.s3Receipts
		receipts.target.instanceID = id
		instance.s3Receipts = &receipts
		instance.repository = receipts.target.repository()
		instance.s3NeedsInit = false
		snapshots, err := instance.snapshots(ctx, backupListOptions{})
		if isResticMissingRepository(err) {
			published, listErr := receipts.completed(ctx)
			if listErr == nil && len(published) == 0 {
				continue
			}
			if listErr != nil {
				err = listErr
			}
		}
		if err != nil {
			return nil, fmt.Errorf("list checkpoints for workspace instance %s: %w", id, err)
		}
		for _, snapshot := range snapshots {
			snapshot.Repository = instance.repository
			history = append(history, snapshot)
		}
	}
	sortBackupSnapshots(history)
	return history, nil
}

func (r *workspaceS3Receipts) instances(ctx context.Context) ([]string, error) {
	prefix := r.target.logicalPrefix()
	pager := s3.NewListObjectsV2Paginator(r.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(r.target.bucket), Prefix: aws.String(prefix), Delimiter: aws.String("/"),
	})
	var ids []string
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("could not list isolated S3 workspace instances")
		}
		for _, dir := range page.CommonPrefixes {
			value, ok := strings.CutPrefix(aws.ToString(dir.Prefix), prefix)
			id, suffix := strings.CutSuffix(value, "/")
			if ok && suffix && validID(id) {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func isResticMissingRepository(err error) bool {
	var resticErr backupResticError
	return errors.As(err, &resticErr) && resticErr.code == 10
}

func (r backupRestic) initUnpublishedRepository(ctx context.Context) error {
	if r.s3Receipts != nil {
		published, err := r.s3Receipts.completed(ctx)
		if err != nil {
			return err
		}
		if len(published) != 0 {
			return errors.New("isolated S3 repository is missing but its published checkpoints still exist")
		}
	}
	return r.run(ctx, nil, "init")
}

func ensureWorkspaceS3Destination(ctx context.Context, root string, cfg *backupConfig, r *backupRestic) error {
	err := r.run(ctx, nil, "cat", "config")
	if isResticMissingRepository(err) {
		if err := r.initUnpublishedRepository(ctx); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	cfg.S3NeedsInit, r.s3NeedsInit = false, false
	return writeBackupConfig(root, *cfg)
}

func (r backupRestic) verifyWorkspaceS3Manifest(ctx context.Context, id string, m backupManifest) error {
	if r.s3Receipts == nil {
		return nil
	}
	if m.LogicalWorkspaceID != r.s3Receipts.target.logicalID || m.SourceWorkspaceID != r.s3Receipts.target.instanceID {
		return errors.New("isolated S3 checkpoint belongs to a different workspace or instance")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return r.s3Receipts.verify(ctx, r.s3Receipts.receipt(id, m, data))
}
