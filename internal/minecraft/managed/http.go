package managed

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	rootletinstance "github.com/tassis/rootlet/internal/instance"
)

const (
	metadataLimit = int64(2 << 20)
	artifactLimit = int64(512 << 20)
)

var defaultAllowedHosts = rootletinstance.AllowedProviderHosts

type HTTP struct {
	metadata *http.Client
	artifact *http.Client
	hosts    map[string]struct{}
}

type Document struct {
	Data     []byte
	FinalURL string
}

func NewHTTP(transport http.RoundTripper) *HTTP {
	return newHTTP(transport, defaultAllowedHosts, 15*time.Second, 10*time.Minute)
}

func newHTTP(transport http.RoundTripper, hosts map[string]struct{}, metadataTimeout, artifactTimeout time.Duration) *HTTP {
	if transport == nil {
		transport = http.DefaultTransport
	}
	copyHosts := make(map[string]struct{}, len(hosts))
	for host := range hosts {
		copyHosts[strings.ToLower(host)] = struct{}{}
	}
	client := func(timeout time.Duration) *http.Client {
		result := &http.Client{Transport: transport, Timeout: timeout}
		result.CheckRedirect = func(request *http.Request, via []*http.Request) error {
			if len(via) > 3 {
				return &PolicyError{Message: "provider redirect limit exceeded"}
			}
			return validateProviderURL(request.URL, copyHosts)
		}
		return result
	}
	return &HTTP{metadata: client(metadataTimeout), artifact: client(artifactTimeout), hosts: copyHosts}
}

func (h *HTTP) Metadata(ctx context.Context, rawURL string) ([]byte, error) {
	document, err := h.JSON(ctx, rawURL)
	return document.Data, err
}

func (h *HTTP) JSON(ctx context.Context, rawURL string) (Document, error) {
	document, err := h.fetchDocument(ctx, rawURL, metadataLimit, []string{"application/json"})
	if err != nil {
		return Document{}, err
	}
	if !json.Valid(document.Data) {
		return Document{}, &PolicyError{Message: "provider metadata body is not valid JSON"}
	}
	return document, nil
}

func (h *HTTP) Text(ctx context.Context, rawURL string) (Document, error) {
	return h.fetchDocument(ctx, rawURL, metadataLimit, []string{"text/plain", "application/octet-stream", "application/xml", "text/xml"})
}

func (h *HTTP) fetchDocument(ctx context.Context, rawURL string, limit int64, mediaTypes []string) (Document, error) {
	request, err := h.request(ctx, rawURL)
	if err != nil {
		return Document{}, err
	}
	response, err := h.metadata.Do(request)
	if err != nil {
		return Document{}, &ExternalError{Operation: "fetch provider metadata", Err: err}
	}
	defer response.Body.Close()
	if err := validateResponse(response, limit, mediaTypes); err != nil {
		return Document{}, err
	}
	data, err := readBounded(response.Body, response.ContentLength, limit)
	if err != nil {
		return Document{}, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return Document{}, &PolicyError{Message: "provider metadata body is empty"}
	}
	finalURL := rawURL
	if response.Request != nil {
		finalURL = response.Request.URL.String()
	}
	return Document{Data: data, FinalURL: finalURL}, nil
}

func (h *HTTP) FetchArtifact(ctx context.Context, artifact Artifact, destination io.Writer) error {
	if err := validateIntegrity(artifact.Integrity); err != nil {
		return err
	}
	request, err := h.request(ctx, artifact.URL)
	if err != nil {
		return err
	}
	response, err := h.artifact.Do(request)
	if err != nil {
		return &ExternalError{Operation: "fetch provider artifact", Err: err}
	}
	defer response.Body.Close()
	if response.Request == nil || response.Request.URL.String() != artifact.URL {
		observed := ""
		if response.Request != nil {
			observed = response.Request.URL.String()
		}
		candidate := artifact
		candidate.URL = observed
		return &ConflictError{Locked: artifact, Candidate: candidate}
	}
	if err := validateResponse(response, artifactLimit, []string{"application/octet-stream", "application/java-archive", "application/zip"}); err != nil {
		return err
	}
	hasher, err := integrityHasher(artifact.Integrity.Algorithm)
	if err != nil {
		return err
	}
	limited := &io.LimitedReader{R: response.Body, N: artifactLimit + 1}
	total := response.ContentLength
	if total < 0 {
		total = 0
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactDownload, State: ProgressRunning, Action: "Downloading provider artifact", Total: total})
	progress := &managedProgressWriter{ctx: ctx, writer: io.MultiWriter(destination, hasher), total: total}
	written, copyErr := io.Copy(progress, limited)
	if copyErr != nil {
		return &ExternalError{Operation: "read provider artifact", Err: copyErr}
	}
	if written > artifactLimit {
		return &PolicyError{Message: "provider artifact exceeds the 512 MiB limit"}
	}
	if written == 0 {
		return &PolicyError{Message: "provider artifact body is empty"}
	}
	if response.ContentLength >= 0 && written != response.ContentLength {
		return &PolicyError{Message: "provider artifact body was truncated"}
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != artifact.Integrity.Value {
		return &IntegrityError{Expected: artifact.Integrity.Value, Actual: actual}
	}
	reportProgress(ctx, ProgressUpdate{Stage: ProgressArtifactDownload, State: ProgressCompleted, Action: "Provider artifact downloaded", Completed: written, Total: total})
	return nil
}

type managedProgressWriter struct {
	ctx       context.Context
	writer    io.Writer
	completed int64
	total     int64
}

func (w *managedProgressWriter) Write(data []byte) (int, error) {
	written, err := w.writer.Write(data)
	w.completed += int64(written)
	reportProgress(w.ctx, ProgressUpdate{
		Stage: ProgressArtifactDownload, State: ProgressRunning, Action: "Downloading provider artifact", Completed: w.completed, Total: w.total,
	})
	return written, err
}

func (h *HTTP) ResolveArtifact(ctx context.Context, candidate Artifact) (Artifact, error) {
	if err := validateIntegrity(candidate.Integrity); err != nil {
		return Artifact{}, err
	}
	parsed, err := url.Parse(candidate.URL)
	if err != nil {
		return Artifact{}, &PolicyError{Message: "provider artifact URL is invalid"}
	}
	if err := validateProviderURL(parsed, h.hosts); err != nil {
		return Artifact{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, parsed.String(), nil)
	if err != nil {
		return Artifact{}, err
	}
	response, err := h.artifact.Do(request)
	if err != nil {
		return Artifact{}, &ExternalError{Operation: "resolve final provider artifact URL", Err: err}
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return Artifact{}, &PolicyError{Message: fmt.Sprintf("provider returned HTTP %d while resolving artifact", response.StatusCode)}
	}
	if response.ContentLength > artifactLimit {
		return Artifact{}, &PolicyError{Message: "provider artifact exceeds the 512 MiB limit"}
	}
	if response.Request == nil {
		return Artifact{}, &PolicyError{Message: "provider artifact response has no final URL"}
	}
	candidate.URL = response.Request.URL.String()
	finalURL, err := url.Parse(candidate.URL)
	if err != nil {
		return Artifact{}, &PolicyError{Message: "provider artifact final URL is invalid"}
	}
	if err := validateProviderURL(finalURL, h.hosts); err != nil {
		return Artifact{}, err
	}
	if strings.TrimSpace(candidate.ID) == "" {
		return Artifact{}, &PolicyError{Message: "provider artifact id is empty"}
	}
	return candidate, nil
}

func (h *HTTP) request(ctx context.Context, rawURL string) (*http.Request, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, &PolicyError{Message: "provider URL is invalid"}
	}
	if err := validateProviderURL(parsed, h.hosts); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json, text/plain, application/xml, text/xml, application/octet-stream, application/java-archive, application/zip")
	return request, nil
}

func validateProviderURL(value *url.URL, hosts map[string]struct{}) error {
	if value == nil || value.Scheme != "https" || value.Hostname() == "" || value.User != nil || value.Fragment != "" || (value.Port() != "" && value.Port() != "443") {
		return &PolicyError{Message: "provider URL must be an absolute credential-free HTTPS URL"}
	}
	if _, allowed := hosts[strings.ToLower(value.Hostname())]; !allowed {
		return &PolicyError{Message: fmt.Sprintf("provider host %q is not allowlisted", value.Hostname())}
	}
	return nil
}

func validateResponse(response *http.Response, limit int64, mediaTypes []string) error {
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &PolicyError{Message: fmt.Sprintf("provider returned HTTP %d", response.StatusCode)}
	}
	if response.ContentLength > limit {
		return &PolicyError{Message: "provider response exceeds the configured size limit"}
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return &PolicyError{Message: "provider response Content-Type is invalid"}
	}
	for _, allowed := range mediaTypes {
		if mediaType == allowed {
			return nil
		}
	}
	return &PolicyError{Message: fmt.Sprintf("provider response media type %q is not accepted", mediaType)}
}

func readBounded(reader io.Reader, declared, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, &ExternalError{Operation: "read provider metadata", Err: err}
	}
	if int64(len(data)) > limit {
		return nil, &PolicyError{Message: "provider metadata exceeds the 2 MiB limit"}
	}
	if declared >= 0 && int64(len(data)) != declared {
		return nil, &PolicyError{Message: "provider metadata body was truncated"}
	}
	return data, nil
}

func integrityHasher(algorithm string) (hash.Hash, error) {
	switch algorithm {
	case IntegritySHA1:
		return sha1.New(), nil
	case IntegritySHA256:
		return sha256.New(), nil
	default:
		return nil, &PolicyError{Message: fmt.Sprintf("integrity algorithm %q is not supported", algorithm)}
	}
}

func isTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}
