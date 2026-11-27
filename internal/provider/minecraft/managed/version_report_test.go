package managed

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func reportFixture(t *testing.T, fail string) (*HTTP, map[string]int) {
	t.Helper()
	var mu sync.Mutex
	calls := map[string]int{}
	maven := func(versions string) string {
		return "<metadata><versioning><versions>" + versions + "</versions></versioning></metadata>"
	}
	client := NewHTTP(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		calls[req.URL.String()]++
		mu.Unlock()
		if req.URL.String() == fail {
			return response(503, "application/json", `{}`), nil
		}
		body, kind := "", "application/json"
		switch req.URL.String() {
		case MojangVersionManifestURL:
			body = `{"latest":{"release":"26.3"},"versions":[{"id":"26.3","type":"release"},{"id":"1.21.1","type":"release"},{"id":"1.20.1","type":"release"},{"id":"26.4-pre-1","type":"snapshot"}]}`
		case fabricGameCatalogURL:
			body = `[{"version":"26.3","stable":true},{"version":"1.21.1","stable":true},{"version":"1.21.1","stable":true},{"version":"1.14 Pre-Release 1","stable":false}]`
		case fabricLoaderCatalogURL + "26.3", fabricLoaderCatalogURL + "1.21.1":
			body = `[{"loader":{"version":"0.16.9","stable":true},"launcherMeta":{"min_java_version":8}},{"loader":{"version":"0.16.10","stable":true},"launcherMeta":{"min_java_version":8}},{"loader":{"version":"0.16.10","stable":true},"launcherMeta":{"min_java_version":8}},{"loader":{"version":"0.17.0-beta.1","stable":false},"launcherMeta":{"min_java_version":8}},{"loader":{"version":"9.0.0","stable":true},"launcherMeta":{}}]`
		case forgeCatalogURL:
			kind = "text/xml"
			body = maven(`<version>1.21.1-52.1.9</version><version>1.21.1-52.1.10</version><version>26.3-66.1.9</version>`)
		case neoCatalogURL:
			kind = "text/xml"
			body = maven(`<version>21.1.9</version><version>21.1.10</version><version>21.1.11-beta</version><version>26.3.0.1</version>`)
		case neoLegacyCatalogURL:
			kind = "text/xml"
			body = maven(`<version>1.20.1-47.1.106</version>`)
		default:
			t.Errorf("unexpected request %s", req.URL)
			return response(404, "application/json", `{}`), nil
		}
		return response(200, kind, body), nil
	}))
	return client, calls
}

func TestVersionReportMappingAndDeterminism(t *testing.T) {
	clock := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	h, calls := reportFixture(t, "")
	r, err := CollectVersionReport(context.Background(), h, nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	if r.LatestRelease != "26.3" || slices.Contains(r.Minecraft, "26.4-pre-1") {
		t.Fatal("incorrect Mojang releases")
	}
	for platform, want := range map[string][]string{"fabric": {"0.16.10", "0.16.9"}, "forge": {"1.21.1-52.1.10", "1.21.1-52.1.9"}, "neoforge": {"21.1.10", "21.1.9"}} {
		if !reflect.DeepEqual(r.Platforms[platform]["1.21.1"], want) {
			t.Fatalf("%s: %v", platform, r.Platforms[platform])
		}
	}
	if !slices.Contains(r.Previews["neoforge"]["1.21.1"], "21.1.11-beta") || r.Platforms["neoforge"]["1.20.1"][0] != "1.20.1-47.1.106" || !slices.Contains(r.Unmapped["forge"], "26.3-66.1.9") || !slices.Contains(r.Unmapped["neoforge"], "26.3.0.1") {
		t.Fatal("missing preview/legacy/unmapped information")
	}
	for url, count := range calls {
		if count != 1 {
			t.Fatalf("%s fetched %d times", url, count)
		}
	}
	data, _ := json.Marshal(r)
	if _, err := ParseVersionReport(data, true); err != nil {
		t.Fatal(err)
	}
	h, _ = reportFixture(t, "")
	again, err := CollectVersionReport(context.Background(), h, nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	data2, _ := json.Marshal(again)
	if string(data) != string(data2) {
		t.Fatal("non-deterministic catalog")
	}
}

func TestVersionReportRejectsFailurePartialAndInvalidMapping(t *testing.T) {
	for _, source := range []string{MojangVersionManifestURL, forgeCatalogURL, neoCatalogURL, neoLegacyCatalogURL, fabricGameCatalogURL, fabricLoaderCatalogURL + "1.21.1"} {
		h, _ := reportFixture(t, source)
		if _, err := CollectVersionReport(context.Background(), h, nil, time.Now()); err == nil {
			t.Fatalf("accepted failed %s", source)
		}
	}
	h, _ := reportFixture(t, "")
	r, err := CollectVersionReport(context.Background(), h, []string{"1.21.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.Validate(true) == nil {
		t.Fatal("accepted partial report")
	}
	r.Partial = false
	r.Platforms["forge"]["26.3"] = []string{"26.3-66.1.9"}
	if r.Validate(true) == nil {
		t.Fatal("accepted unsupported adapter mapping")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h, _ = reportFixture(t, "")
	if _, err := CollectVersionReport(ctx, h, nil, time.Now()); err == nil {
		t.Fatal("cancelled generation succeeded")
	}
}

func TestVersionReportRetainsExactChoices(t *testing.T) {
	h, _ := reportFixture(t, "")
	old, err := CollectVersionReport(context.Background(), h, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(old)
	for _, change := range []struct {
		name      string
		change    func(*VersionReport)
		wantError bool
	}{
		{"unchanged", func(*VersionReport) {}, false},
		{"stable to nonrecommended", func(r *VersionReport) {
			r.Platforms["fabric"]["1.21.1"] = []string{"0.16.10"}
			r.Previews["fabric"]["1.21.1"] = append(r.Previews["fabric"]["1.21.1"], "0.16.9")
		}, false},
		{"lost game", func(r *VersionReport) { r.Minecraft = []string{"26.3", "1.21.1"} }, true},
		{"lost loader", func(r *VersionReport) { delete(r.Platforms["fabric"], "1.21.1") }, true},
	} {
		t.Run(change.name, func(t *testing.T) {
			next, err := ParseVersionReport(data, true)
			if err != nil {
				t.Fatal(err)
			}
			change.change(&next)
			if (next.CheckRetainedVersions(old) != nil) != change.wantError {
				t.Fatal("retention result differs")
			}
		})
	}
}
