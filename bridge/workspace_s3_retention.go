package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

func (r backupRestic) pruneWorkspaceS3(ctx context.Context, retention backupRetention, workspace string, dryRun bool) (backupPruneResult, error) {
	result := backupPruneResult{DryRun: dryRun, RemovedIDs: []string{}}
	if workspace != r.s3Receipts.target.instanceID {
		return result, errors.New("isolated S3 repository belongs to another workspace instance")
	}
	if retention == (backupRetention{}) {
		return result, errors.New("set at least one backup retention count before pruning")
	}
	snapshots, err := r.snapshots(ctx, backupListOptions{})
	if err != nil {
		return result, err
	}
	remove := expiredWorkspaceCheckpoints(snapshots, retention, time.Now())
	if !dryRun && len(remove) != 0 {
		// Pass full IDs selected from the publication catalog. A newer
		// unpublished upload cannot displace a completed recovery point.
		if err := r.run(ctx, nil, "forget", append([]string{"--prune"}, remove...)...); err != nil {
			return result, err
		}
	}
	result.RemovedIDs, result.RemovedCount = remove, len(remove)
	return result, nil
}

// snapshots is sorted newest first. Each distinct tag set gets an independent
// retention schedule, using UTC calendar periods for repeatable decisions.
func expiredWorkspaceCheckpoints(snapshots []resticBackupSnapshot, retention backupRetention, now time.Time) []string {
	type periodCounts struct {
		last int
		seen [3]map[string]bool
	}
	limits := [3]int{retention.KeepHourly, retention.KeepDaily, retention.KeepWeekly}
	groups := map[string]*periodCounts{}
	remove := []string{}
	for _, snapshot := range snapshots {
		if !snapshot.Complete || snapshot.Time.IsZero() || snapshot.Time.After(now) {
			continue
		}
		tags := slices.Clone(snapshot.Tags)
		slices.Sort(tags)
		tagKey, _ := json.Marshal(slices.Compact(tags))
		schedule := groups[string(tagKey)]
		if schedule == nil {
			schedule = &periodCounts{}
			groups[string(tagKey)] = schedule
		}
		keep := schedule.last < retention.KeepLast
		schedule.last++
		t := snapshot.Time.UTC()
		year, week := t.ISOWeek()
		periods := [3]string{t.Format("2006-01-02T15"), t.Format("2006-01-02"),
			fmt.Sprintf("%d-W%02d", year, week)}
		for i, limit := range limits {
			if len(schedule.seen[i]) >= limit || schedule.seen[i][periods[i]] {
				continue
			}
			if schedule.seen[i] == nil {
				schedule.seen[i] = map[string]bool{}
			}
			schedule.seen[i][periods[i]] = true
			keep = true
		}
		if !keep {
			remove = append(remove, snapshot.ID)
		}
	}
	return remove
}
