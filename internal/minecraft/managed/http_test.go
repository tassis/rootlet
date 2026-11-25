package managed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := f(request)
	if response != nil && response.Request == nil {
		response.Request = request
	}
	return response, err
}

func TestHTTPMetadataPolicyLimitsAndShape(t *testing.T) {
	hosts := map[string]struct{}{"allowed.test": {}}
	for name, response := range map[string]*http.Response{
		"wrong status": response(http.StatusBadGateway, "application/json", `{}`),
		"wrong type":   response(http.StatusOK, "text/plain", `{}`),
		"invalid JSON": response(http.StatusOK, "application/json", `no`),
		"empty":        response(http.StatusOK, "application/json", ``),
	} {
		t.Run(name, func(t *testing.T) {
			client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) { return response, nil }), hosts, time.Second, time.Second)
			if _, err := client.Metadata(context.Background(), "https://allowed.test/meta"); !errors.Is(err, ErrPolicy) {
				t.Fatalf("Metadata() error = %v", err)
			}
		})
	}
	client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
		result := response(http.StatusOK, "application/json", `{"ok":true}`)
		result.ContentLength = metadataLimit + 1
		return result, nil
	}), hosts, time.Second, time.Second)
	if _, err := client.Metadata(context.Background(), "https://allowed.test/meta"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("oversize error = %v", err)
	}
	for _, rawURL := range []string{"http://allowed.test/meta", "https://other.test/meta", "https://user@allowed.test/meta"} {
		if _, err := client.Metadata(context.Background(), rawURL); !errors.Is(err, ErrPolicy) {
			t.Fatalf("URL %q error = %v", rawURL, err)
		}
	}
	textBody := strings.Repeat("a", 70<<10)
	textClient := newHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		for _, mediaType := range []string{"text/plain", "application/xml", "text/xml"} {
			if !strings.Contains(request.Header.Get("Accept"), mediaType) {
				t.Fatalf("Text() Accept = %q, missing %q", request.Header.Get("Accept"), mediaType)
			}
		}
		return response(http.StatusOK, "text/plain", textBody), nil
	}), hosts, time.Second, time.Second)
	if document, err := textClient.Text(context.Background(), "https://allowed.test/file.sha256"); err != nil || len(document.Data) != len(textBody) || document.FinalURL == "" {
		t.Fatalf("Text() = %#v, %v", document, err)
	}
	oversizeTextClient := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
		result := response(http.StatusOK, "text/plain", "metadata")
		result.ContentLength = metadataLimit + 1
		return result, nil
	}), hosts, time.Second, time.Second)
	if _, err := oversizeTextClient.Text(context.Background(), "https://allowed.test/metadata.xml"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("oversize text error = %v", err)
	}
}

func TestHTTPRedirectPolicyAndLimit(t *testing.T) {
	hosts := map[string]struct{}{"allowed.test": {}, "second.test": {}}
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/start":
			return redirect("https://second.test/final"), nil
		case "/bad":
			return redirect("https://evil.test/final"), nil
		case "/loop":
			return redirect("https://allowed.test/loop"), nil
		default:
			return response(http.StatusOK, "application/json", `{"ok":true}`), nil
		}
	})
	client := newHTTP(transport, hosts, time.Second, time.Second)
	if _, err := client.Metadata(context.Background(), "https://allowed.test/start"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Metadata(context.Background(), "https://allowed.test/bad"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("redirect substitution error = %v", err)
	}
	if _, err := client.Metadata(context.Background(), "https://allowed.test/loop"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("redirect limit error = %v", err)
	}
}

func TestHTTPTimeoutIntegrityTruncationAndArtifactLimit(t *testing.T) {
	hosts := map[string]struct{}{"allowed.test": {}}
	t.Run("timeout", func(t *testing.T) {
		client := newHTTP(roundTripFunc(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		}), hosts, 20*time.Millisecond, 20*time.Millisecond)
		_, err := client.Metadata(context.Background(), "https://allowed.test/meta")
		if !errors.Is(err, ErrExternal) || !isTimeout(err) {
			t.Fatalf("timeout error = %v", err)
		}
	})
	data := []byte("artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	artifact := Artifact{ID: "test", URL: "https://allowed.test/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	t.Run("integrity", func(t *testing.T) {
		client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return response(http.StatusOK, "application/octet-stream", string(data)), nil
		}), hosts, time.Second, time.Second)
		var destination bytes.Buffer
		if err := client.FetchArtifact(context.Background(), artifact, &destination); err != nil || !bytes.Equal(destination.Bytes(), data) {
			t.Fatalf("FetchArtifact() = %q, %v", destination.Bytes(), err)
		}
		artifact.Integrity.Value = strings.Repeat("0", 64)
		if err := client.FetchArtifact(context.Background(), artifact, io.Discard); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("integrity error = %v", err)
		}
	})
	t.Run("truncation", func(t *testing.T) {
		client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
			result := response(http.StatusOK, "application/octet-stream", string(data))
			result.ContentLength = int64(len(data) + 1)
			return result, nil
		}), hosts, time.Second, time.Second)
		if err := client.FetchArtifact(context.Background(), artifact, io.Discard); !errors.Is(err, ErrPolicy) {
			t.Fatalf("truncation error = %v", err)
		}
	})
	t.Run("declared overflow", func(t *testing.T) {
		client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
			result := response(http.StatusOK, "application/octet-stream", "x")
			result.ContentLength = artifactLimit + 1
			return result, nil
		}), hosts, time.Second, time.Second)
		if err := client.FetchArtifact(context.Background(), artifact, io.Discard); !errors.Is(err, ErrPolicy) {
			t.Fatalf("overflow error = %v", err)
		}
	})
}

func TestHTTPFetchArtifactReportsMeasuredByteProgress(t *testing.T) {
	data := []byte("measured-artifact")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	client := newHTTP(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, "application/octet-stream", string(data)), nil
	}), map[string]struct{}{"allowed.test": {}}, time.Second, time.Second)
	var updates []ProgressUpdate
	ctx := WithProgress(context.Background(), func(update ProgressUpdate) {
		updates = append(updates, update)
	})
	artifact := Artifact{ID: "test", URL: "https://allowed.test/file", Integrity: Integrity{Algorithm: IntegritySHA256, Value: digest}}
	if err := client.FetchArtifact(ctx, artifact, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(updates) < 3 {
		t.Fatalf("progress updates = %#v, want running bytes and completion", updates)
	}
	last := updates[len(updates)-1]
	if last.Stage != ProgressArtifactDownload || last.State != ProgressCompleted || last.Completed != int64(len(data)) || last.Total != int64(len(data)) {
		t.Fatalf("final progress = %#v", last)
	}
	measured := false
	for _, update := range updates {
		if update.State == ProgressRunning && update.Completed > 0 && update.Total == int64(len(data)) {
			measured = true
		}
	}
	if !measured {
		t.Fatalf("progress updates never exposed measured bytes: %#v", updates)
	}
}

func response(status int, contentType, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func redirect(location string) *http.Response {
	return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{location}}, Body: io.NopCloser(strings.NewReader("")), ContentLength: 0}
}
