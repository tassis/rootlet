package managed

import (
	"context"
	"io"
)

type ProgressStage string

const (
	ProgressProviderMetadata ProgressStage = "provider-metadata"
	ProgressArtifactCache    ProgressStage = "artifact-cache"
	ProgressArtifactDownload ProgressStage = "artifact-download"
	ProgressArtifactVerify   ProgressStage = "artifact-verify"
	ProgressInstallerExecute ProgressStage = "installer-execute"
	ProgressLaunchDiscovery  ProgressStage = "launch-discovery"
)

type ProgressState string

const (
	ProgressRunning   ProgressState = "running"
	ProgressCompleted ProgressState = "completed"
	ProgressSkipped   ProgressState = "skipped"
)

type ProgressUpdate struct {
	Stage     ProgressStage
	State     ProgressState
	Action    string
	Completed int64
	Total     int64
}

type ProgressSink func(ProgressUpdate)

type progressSinkKey struct{}

func WithProgress(ctx context.Context, sink ProgressSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, progressSinkKey{}, sink)
}

func reportProgress(ctx context.Context, update ProgressUpdate) {
	sink, _ := ctx.Value(progressSinkKey{}).(ProgressSink)
	if sink != nil {
		sink(update)
	}
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
