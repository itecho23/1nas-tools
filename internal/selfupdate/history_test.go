package selfupdate

import (
	"fmt"
	"testing"
	"testing/quick"
	"time"
)

type recordSpec struct {
	ID    string
	Start int64
	Phase string
}

// Feature: docker-and-native-linux-install, Property 13: 更新记录有界且有序
//
// Feeding any sequence of records into a history with a fixed limit keeps the
// newest records, never exceeds the limit, and orders the result by StartedAt
// descending. When the limit is not reached every record survives.
func TestProperty13HistoryBoundedAndOrdered(t *testing.T) {
	check := func(specs []recordSpec, limit uint8) bool {
		records := make([]UpdateRecord, len(specs))
		for i, spec := range specs {
			id := fmt.Sprintf("id-%d-%s", i, spec.ID)
			started := time.Unix(0, spec.Start)
			records[i] = UpdateRecord{
				ID:         id,
				StartedAt:  started,
				FinishedAt: started.Add(time.Second),
				Result:     PhaseSucceeded,
			}
		}

		history := []UpdateRecord{}
		for _, record := range records {
			history = mergeHistory(history, record, int(limit))
		}

		if len(history) > int(limit) {
			return false
		}
		for i := 1; i < len(history); i++ {
			if history[i].StartedAt.After(history[i-1].StartedAt) {
				return false
			}
		}
		seen := make(map[string]struct{}, len(history))
		for _, record := range history {
			if _, ok := seen[record.ID]; ok {
				return false
			}
			seen[record.ID] = struct{}{}
		}
		if limit == 0 {
			return len(history) == 0
		}
		if len(records) <= int(limit) {
			return len(history) == len(records)
		}

		kept := make(map[string]bool, len(history))
		for _, record := range history {
			kept[record.ID] = true
		}
		newest := records[0]
		for _, record := range records[1:] {
			if record.StartedAt.After(newest.StartedAt) {
				newest = record
			}
		}
		if !kept[newest.ID] {
			return false
		}
		// Every kept record must be at least as new as every dropped one.
		for _, record := range records {
			if kept[record.ID] {
				continue
			}
			for _, retained := range history {
				if retained.StartedAt.Before(record.StartedAt) {
					return false
				}
			}
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}
