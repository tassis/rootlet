package lifecycle

import (
	"fmt"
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
