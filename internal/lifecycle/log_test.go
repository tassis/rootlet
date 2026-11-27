package lifecycle

import (
	"fmt"
	"strconv"
	"sync"
	"testing"
)

func TestLogBufferReturnsIncrementalBatchesAndResetsExpiredCursor(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("first")
	first := buffer.After(0)
	if first.Cursor != 1 || first.Reset || len(first.Lines) != 1 || first.Lines[0] != "first" {
		t.Fatalf("first batch = %+v", first)
	}
	buffer.Append("second")
	second := buffer.After(first.Cursor)
	if second.Cursor != 2 || second.Reset || len(second.Lines) != 1 || second.Lines[0] != "second" {
		t.Fatalf("second batch = %+v", second)
	}
	for range maxLogLines {
		buffer.Append("retained")
	}
	expired := buffer.After(1)
	if !expired.Reset || !expired.HasMore || expired.Cursor != uint64(maxLogBatchLines+2) || len(expired.Lines) != maxLogBatchLines {
		t.Fatalf("expired batch = %+v", expired)
	}
	future := buffer.After(uint64(maxLogLines + 3))
	if !future.Reset || !future.HasMore || len(future.Lines) != maxLogBatchLines {
		t.Fatalf("future batch = %+v", future)
	}
}

func TestLogBufferRetainsBurstWhileClientIsInBackground(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("before background")
	cursor := buffer.After(0).Cursor
	const burstLines = 2000
	for index := range burstLines {
		buffer.Append(fmt.Sprintf("background line %d", index))
	}
	first, second := buffer.After(cursor), buffer.After(cursor+maxLogBatchLines)
	if first.Reset || !first.HasMore || first.Cursor != cursor+maxLogBatchLines || len(first.Lines) != maxLogBatchLines {
		t.Fatalf("first batch = %+v", first)
	}
	if second.Reset || second.HasMore || second.Cursor != cursor+burstLines || len(second.Lines) != maxLogBatchLines {
		t.Fatalf("second batch = %+v", second)
	}
	if first.Lines[0] != "background line 0" || second.Lines[len(second.Lines)-1] != "background line 1999" {
		t.Fatal("log order changed")
	}
}

func TestLogBufferRestoreDoesNotReuseAnObservedCursor(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Append("original history")
	previous := buffer.reset()
	observed := buffer.After(0).Cursor
	buffer.restore(previous)
	buffer.Append("after failed launch")
	batch := buffer.After(observed)
	if !batch.Reset {
		t.Fatalf("cursor from tentative reset must not silently skip restored output: %+v", batch)
	}
	if len(batch.Lines) != 2 || batch.Lines[1] != "after failed launch" {
		t.Fatalf("restored history was lost: %+v", batch)
	}
}

func TestLogBufferRestoreAfterTransientOutputResetsEveryObservedCursor(t *testing.T) {
	buffer := newLogBuffer()
	for index := range maxLogBatchLines + 1 {
		buffer.Append(fmt.Sprintf("retained %d", index))
	}
	previous := buffer.reset()
	buffer.Append("tentative launch output")
	transient := buffer.Snapshot()
	buffer.restore(previous)
	restored := buffer.Snapshot()
	if restored.Cursor <= transient.Cursor || len(restored.Lines) != maxLogBatchLines+1 {
		t.Fatal("restore reused the transient cursor range")
	}
	first := buffer.After(transient.Cursor)
	second := buffer.After(first.Cursor)
	if !first.Reset || !first.HasMore || len(first.Lines) != maxLogBatchLines || second.Reset || second.HasMore || len(second.Lines) != 1 {
		t.Fatal("restored history no longer supports bounded incremental clients")
	}
	if first.Lines[0] != "retained 0" || second.Lines[0] != "retained 1000" {
		t.Fatal("restore mixed transient lines with retained history")
	}
}

func TestLogSnapshotReturnsOnlyRetainedCompleteHistory(t *testing.T) {
	buffer := newLogBuffer()
	updates := newUpdateNotifier()
	buffer.updates = updates
	sub := updates.subscribe()
	defer sub.Close()
	if snapshot := buffer.Snapshot(); snapshot.Lines == nil || len(snapshot.Lines) != 0 || snapshot.Cursor != 0 || !snapshot.Reset || snapshot.HasMore {
		t.Fatalf("empty snapshot = %+v", snapshot)
	}
	buffer.Write([]byte("unfinished"))
	if _, ok := sub.Take(); ok {
		t.Fatal("partial line invalidated complete-line history")
	}
	buffer.Write([]byte(" line\n"))
	if _, ok := sub.Take(); !ok {
		t.Fatal("completed stdout line did not publish")
	}
	for index := range maxLogLines + 1 {
		buffer.Append(fmt.Sprintf("line %d", index))
	}
	sub.Take()
	snapshot := buffer.Snapshot()
	if len(snapshot.Lines) != maxLogLines || snapshot.Lines[0] != "line 1" || snapshot.Lines[maxLogLines-1] != "line 10000" || !snapshot.Reset || snapshot.HasMore {
		t.Fatalf("retained snapshot = cursor%d lines%d", snapshot.Cursor, len(snapshot.Lines))
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("reading snapshot created an invalidation loop")
	}
	snapshot.Lines[0] = "caller mutation"
	if buffer.Snapshot().Lines[0] != "line 1" {
		t.Fatal("snapshot aliases mutable log storage")
	}
	buffer.Append("after snapshot")
	next := buffer.After(snapshot.Cursor)
	if next.Reset || next.HasMore || len(next.Lines) != 1 || next.Lines[0] != "after snapshot" {
		t.Fatalf("snapshot cursor failed to resume incrementally: %+v", next)
	}
	previous := buffer.reset()
	if _, ok := sub.Take(); !ok {
		t.Fatal("log reset did not publish")
	}
	buffer.restore(previous)
	if _, ok := sub.Take(); !ok {
		t.Fatal("log restore did not publish")
	}
}

func TestLogSnapshotConcurrentAppendKeepsLinesAndCursorAtomic(t *testing.T) {
	buffer := newLogBuffer()
	var workers sync.WaitGroup
	workers.Go(func() {
		for index := 1; index <= maxLogLines+1000; index++ {
			buffer.Append(strconv.Itoa(index))
		}
	})
	for range 1000 {
		snapshot := buffer.Snapshot()
		if !snapshot.Reset || snapshot.HasMore || len(snapshot.Lines) > maxLogLines {
			t.Fatal("snapshot violated retained history bounds")
		}
		for index, line := range snapshot.Lines {
			expected := snapshot.Cursor - uint64(len(snapshot.Lines)) + uint64(index) + 1
			if line != strconv.FormatUint(expected, 10) {
				t.Fatalf("lines and cursor came from different instants: cursor%d line%s expected%d", snapshot.Cursor, line, expected)
			}
		}
	}
	workers.Wait()
}
