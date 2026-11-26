package java

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAdoptiumURL = "https://api.adoptium.net"
	maxMetadataBytes   = 4 << 20
	maxPackageBytes    = 1 << 30
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type CatalogProvider interface {
	Catalog(context.Context) (Catalog, error)
	Latest(context.Context, int) (Package, error)
}

type AdoptiumClient struct {
	HTTPClient HTTPDoer
	BaseURL    string
	UserAgent  string
	GOOS       string
	GOARCH     string
}

func NewAdoptiumClient(client HTTPDoer, userAgent string) *AdoptiumClient {
	if client == nil {
		client = secureHTTPClient()
	}
	return &AdoptiumClient{
		HTTPClient: client,
		BaseURL:    defaultAdoptiumURL,
		UserAgent:  userAgent,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
	}
}

func secureHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	transport.TLSHandshakeTimeout = 15 * time.Second
	return &http.Client{
		Transport: transport,
		Timeout:   15 * time.Minute,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if request.URL.Scheme != "https" {
				return errors.New("download redirect must use HTTPS")
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

func (c *AdoptiumClient) Catalog(ctx context.Context) (Catalog, error) {
	request, err := c.request(ctx, "/v3/info/available_releases", nil)
	if err != nil {
		return Catalog{}, err
	}
	response, err := c.do(request)
	if err != nil {
		return Catalog{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Catalog{}, &ExternalError{Op: "query available Java releases", Err: fmt.Errorf("unexpected HTTP status %d", response.StatusCode)}
	}
	var payload struct {
		AvailableReleases        []int `json:"available_releases"`
		AvailableLTSReleases     []int `json:"available_lts_releases"`
		MostRecentFeatureRelease int   `json:"most_recent_feature_release"`
		MostRecentLTS            int   `json:"most_recent_lts"`
		TipVersion               int   `json:"tip_version"`
	}
	if err := decodeLimitedJSON(response.Body, &payload); err != nil {
		return Catalog{}, &ExternalError{Op: "decode available Java releases", Err: err}
	}
	available, err := validateReleaseList("available releases", payload.AvailableReleases)
	if err != nil {
		return Catalog{}, &ExternalError{Op: "validate available Java releases", Err: err}
	}
	lts, err := validateReleaseList("available LTS releases", payload.AvailableLTSReleases)
	if err != nil {
		return Catalog{}, &ExternalError{Op: "validate available Java releases", Err: err}
	}
	availableSet := make(map[int]bool, len(available))
	for _, release := range available {
		availableSet[release] = true
	}
	for _, release := range lts {
		if !availableSet[release] {
			return Catalog{}, &ExternalError{Op: "validate available Java releases", Err: errors.New("LTS release is absent from available releases")}
		}
	}
	if !availableSet[payload.MostRecentFeatureRelease] || !containsRelease(lts, payload.MostRecentLTS) || payload.TipVersion < payload.MostRecentFeatureRelease {
		return Catalog{}, &ExternalError{Op: "validate available Java releases", Err: errors.New("release summary fields are inconsistent")}
	}
	return Catalog{
		AvailableReleases:        available,
		AvailableLTSReleases:     lts,
		MostRecentFeatureRelease: payload.MostRecentFeatureRelease,
		MostRecentLTS:            payload.MostRecentLTS,
		TipVersion:               payload.TipVersion,
	}, nil
}

func (c *AdoptiumClient) Latest(ctx context.Context, major int) (Package, error) {
	if major <= 0 {
		return Package{}, &ValidationError{Message: "Java major version must be positive"}
	}
	architecture, err := adoptiumArchitecture(c.goarch())
	if err != nil {
		return Package{}, err
	}
	osName, err := adoptiumOS(c.goos())
	if err != nil {
		return Package{}, err
	}
	query := url.Values{
		"architecture": {architecture},
		"image_type":   {"jre"},
		"os":           {osName},
		"vendor":       {"eclipse"},
	}
	request, err := c.request(ctx, "/v3/assets/latest/"+strconv.Itoa(major)+"/hotspot", query)
	if err != nil {
		return Package{}, err
	}
	response, err := c.do(request)
	if err != nil {
		return Package{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Package{}, &ExternalError{Op: "query latest Java runtime", Err: fmt.Errorf("unexpected HTTP status %d", response.StatusCode)}
	}
	var payload []struct {
		Binary struct {
			Architecture string `json:"architecture"`
			OS           string `json:"os"`
			Package      struct {
				Checksum string `json:"checksum"`
				Link     string `json:"link"`
				Name     string `json:"name"`
				Size     int64  `json:"size"`
			} `json:"package"`
		} `json:"binary"`
		ReleaseName string `json:"release_name"`
		Version     struct {
			Major  int    `json:"major"`
			Semver string `json:"semver"`
		} `json:"version"`
	}
	if err := decodeLimitedJSON(response.Body, &payload); err != nil {
		return Package{}, &ExternalError{Op: "decode latest Java runtime", Err: err}
	}
	if len(payload) == 0 {
		return Package{}, &ValidationError{Message: fmt.Sprintf("Java %d is not available for this platform", major)}
	}
	matches := make([]int, 0, 1)
	for index := range payload {
		if payload[index].Binary.Architecture == architecture && payload[index].Binary.OS == osName {
			matches = append(matches, index)
		}
	}
	if len(matches) != 1 {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("provider returned an ambiguous or mismatched platform asset")}
	}
	asset := payload[matches[0]]
	packageURL, err := url.Parse(asset.Binary.Package.Link)
	if err != nil || packageURL.Scheme != "https" || packageURL.Host == "" {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package URL must use HTTPS")}
	}
	checksum := strings.ToLower(strings.TrimSpace(asset.Binary.Package.Checksum))
	if !isSHA256(checksum) {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package checksum is not SHA-256")}
	}
	if asset.Binary.Package.Size <= 0 || asset.Binary.Package.Size > maxPackageBytes {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package size is outside the allowed range")}
	}
	assetMajor := asset.Version.Major
	if assetMajor == 0 {
		assetMajor = major
	}
	if assetMajor != major {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package major version does not match the request")}
	}
	version := asset.Version.Semver
	if version == "" {
		version = asset.ReleaseName
	}
	if asset.ReleaseName == "" || version == "" || asset.Binary.Package.Name == "" {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: errors.New("package release metadata is incomplete")}
	}
	if err := validatePackageArchiveName(asset.Binary.Package.Name, c.goos()); err != nil {
		return Package{}, &ExternalError{Op: "validate Java runtime metadata", Err: err}
	}
	return Package{
		Release: Release{
			Major:       major,
			ReleaseName: asset.ReleaseName,
			Version:     version,
			PackageName: asset.Binary.Package.Name,
		},
		Architecture: asset.Binary.Architecture,
		OS:           asset.Binary.OS,
		URL:          packageURL.String(),
		Size:         asset.Binary.Package.Size,
		Checksum:     checksum,
	}, nil
}

func validateReleaseList(name string, releases []int) ([]int, error) {
	if len(releases) == 0 {
		return nil, fmt.Errorf("%s is empty", name)
	}
	seen := make(map[int]bool, len(releases))
	validated := append([]int(nil), releases...)
	for _, release := range validated {
		if release <= 0 {
			return nil, fmt.Errorf("%s contains a non-positive version", name)
		}
		if seen[release] {
			return nil, fmt.Errorf("%s contains a duplicate version", name)
		}
		seen[release] = true
	}
	sort.Ints(validated)
	return validated, nil
}

func containsRelease(releases []int, target int) bool {
	index := sort.SearchInts(releases, target)
	return index < len(releases) && releases[index] == target
}

func validatePackageArchiveName(name, goos string) error {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	if goos == "windows" {
		if !strings.HasSuffix(lowerName, ".zip") {
			return errors.New("Windows Java runtime package must be a zip archive")
		}
		return nil
	}
	if !strings.HasSuffix(lowerName, ".tar.gz") && !strings.HasSuffix(lowerName, ".tgz") {
		return errors.New("Java runtime package must be a tar.gz archive on this platform")
	}
	return nil
}

func (c *AdoptiumClient) request(ctx context.Context, endpoint string, query url.Values) (*http.Request, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	parsed, err := url.Parse(base + endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, &ValidationError{Message: "Adoptium API URL must use HTTPS"}
	}
	parsed.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	userAgent := strings.TrimSpace(c.UserAgent)
	if userAgent == "" {
		userAgent = "Rootlet/dev"
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "application/json")
	return request, nil
}

func (c *AdoptiumClient) do(request *http.Request) (*http.Response, error) {
	client := c.HTTPClient
	if client == nil {
		client = secureHTTPClient()
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, &ExternalError{Op: "contact Adoptium", Err: err}
	}
	if response.Request == nil || response.Request.URL == nil || response.Request.URL.Scheme != "https" {
		response.Body.Close()
		return nil, &ExternalError{Op: "contact Adoptium", Err: errors.New("response URL must use HTTPS")}
	}
	return response, nil
}

func decodeLimitedJSON(reader io.Reader, value any) error {
	data, err := io.ReadAll(io.LimitReader(reader, maxMetadataBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxMetadataBytes {
		return errors.New("response exceeds the size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("response contains multiple JSON values")
	}
	return nil
}

func adoptiumArchitecture(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "x64", nil
	case "386":
		return "x32", nil
	case "arm64":
		return "aarch64", nil
	case "arm":
		return "arm", nil
	case "ppc64le":
		return "ppc64le", nil
	case "s390x":
		return "s390x", nil
	default:
		return "", &ValidationError{Message: fmt.Sprintf("Java installation is not supported on architecture %s", goarch)}
	}
}

func adoptiumOS(goos string) (string, error) {
	switch goos {
	case "linux", "windows", "aix", "solaris":
		return goos, nil
	case "darwin":
		return "mac", nil
	default:
		return "", &ValidationError{Message: fmt.Sprintf("Java installation is not supported on %s", goos)}
	}
}

func (c *AdoptiumClient) goos() string {
	if c.GOOS == "" {
		return runtime.GOOS
	}
	return c.GOOS
}

func (c *AdoptiumClient) goarch() string {
	if c.GOARCH == "" {
		return runtime.GOARCH
	}
	return c.GOARCH
}
