package managed

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	fabricGameCatalogURL = "https://meta.fabricmc.net/v2/versions/game"
	forgeCatalogURL      = forgeMavenRoot + "maven-metadata.xml"
	neoCatalogURL        = neoForgeMavenRoot + "neoforge/maven-metadata.xml"
	neoLegacyCatalogURL  = neoForgeMavenRoot + "forge/maven-metadata.xml"
)

// VersionReport is the single build-time snapshot. Platforms contains only
// exact adapter-compatible release candidates, never installer authority.
type VersionReport struct {
	Schema        int                            `json:"schema"`
	GeneratedAt   string                         `json:"generatedAt,omitempty"`
	Sources       []string                       `json:"sources,omitempty"`
	LatestRelease string                         `json:"latestRelease"`
	Minecraft     []string                       `json:"minecraft"`
	Platforms     map[string]map[string][]string `json:"platforms"`
	Previews      map[string]map[string][]string `json:"previews"`
	Unmapped      map[string][]string            `json:"unmapped"`
	Partial       bool                           `json:"partial,omitempty"`
}

func sortVersions(values []string) []string {
	sort.Slice(values, func(i, j int) bool {
		c := compareReportVersions(values[i], values[j])
		if c == 0 {
			return values[i] > values[j]
		}
		return c > 0
	})
	return slices.Compact(values)
}

func compareReportVersions(a, b string) int {
	parts := func(v string) []string {
		return strings.FieldsFunc(v, func(c rune) bool { return strings.ContainsRune(".-+", c) })
	}
	x, y := parts(a), parts(b)
	for i := 0; i < min(len(x), len(y)); i++ {
		n, e := strconv.Atoi(x[i])
		m, f := strconv.Atoi(y[i])
		if e == nil && f == nil {
			if n < m {
				return -1
			}
			if n > m {
				return 1
			}
			continue
		}
		if e == nil {
			return 1
		}
		if f == nil {
			return -1
		}
		if c := strings.Compare(x[i], y[i]); c != 0 {
			return c
		}
	}
	return len(x) - len(y)
}

// ParseVersionReport is used for both the generator's build input and runtime.
// Reject extra fields and trailing documents so a malformed file cannot silently
// become a different catalog.
func ParseVersionReport(data []byte, release bool) (VersionReport, error) {
	var r VersionReport
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return r, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return r, fmt.Errorf("trailing catalog data")
	}
	return r, r.Validate(release)
}

// CheckRetainedVersions prevents a refresh from silently dropping maintained
// choices. Missing releases need operator review rather than guessed entries.
func (r VersionReport) CheckRetainedVersions(old VersionReport) error {
	for _, v := range old.Minecraft {
		if !slices.Contains(r.Minecraft, v) {
			return fmt.Errorf("missing maintained Minecraft version %s", v)
		}
	}
	for platform, byGame := range old.Platforms {
		for game, versions := range byGame {
			for _, v := range versions {
				if !slices.Contains(r.Platforms[platform][game], v) && !slices.Contains(r.Previews[platform][game], v) {
					return fmt.Errorf("missing maintained %s %s/%s", platform, game, v)
				}
			}
		}
	}
	for platform, byGame := range old.Previews {
		for game, versions := range byGame {
			for _, v := range versions {
				if !slices.Contains(r.Platforms[platform][game], v) && !slices.Contains(r.Previews[platform][game], v) {
					return fmt.Errorf("missing maintained %s %s/%s", platform, game, v)
				}
			}
		}
	}
	return nil
}

func sourceURLs() []string {
	return []string{MojangVersionManifestURL, fabricGameCatalogURL, fabricLoaderCatalogURL + "{minecraft}", neoCatalogURL, neoLegacyCatalogURL, forgeCatalogURL}
}

// CollectVersionReport fetches a complete snapshot unless targets explicitly
// request a diagnostic subset. A source failure never produces a release file.
func CollectVersionReport(ctx context.Context, h *HTTP, targets []string, now time.Time) (VersionReport, error) {
	mc, err := (Mojang{HTTP: h}).ReleaseCatalog(ctx)
	if err != nil {
		return VersionReport{}, fmt.Errorf("Mojang: %w", err)
	}
	r := VersionReport{Schema: 1, GeneratedAt: now.UTC().Format(time.RFC3339), Sources: sourceURLs(), LatestRelease: mc.LatestRelease, Minecraft: mc.Versions, Platforms: map[string]map[string][]string{}, Previews: map[string]map[string][]string{}, Unmapped: map[string][]string{}, Partial: len(targets) > 0}
	for _, platform := range []string{"fabric", "neoforge", "forge"} {
		r.Platforms[platform] = map[string][]string{}
		r.Previews[platform] = map[string][]string{}
	}
	selected := map[string]bool{}
	for _, version := range targets {
		if !slices.Contains(mc.Versions, version) {
			return VersionReport{}, fmt.Errorf("not an official Minecraft release: %s", version)
		}
		selected[version] = true
	}
	wanted := func(v string) bool { return len(selected) == 0 || selected[v] }
	// Maven lists have no per-version stable bit. Unqualified numeric versions
	// are release candidates. NeoForge qualifiers are separate; qualified Forge
	// coordinates are unmapped because the existing adapter rejects them.
	for _, source := range []struct {
		platform, url string
		legacy        bool
	}{{"forge", forgeCatalogURL, false}, {"neoforge", neoCatalogURL, false}, {"neoforge", neoLegacyCatalogURL, true}} {
		body, err := h.Text(ctx, source.url)
		if err != nil {
			return VersionReport{}, fmt.Errorf("%s: %w", source.url, err)
		}
		versions, err := readMavenVersions(body.Data)
		if err != nil {
			return VersionReport{}, fmt.Errorf("%s: %w", source.url, err)
		}
		for _, version := range versions {
			mapped := ""
			preview := false
			for _, game := range mc.Versions {
				if source.platform == "forge" {
					if strings.HasPrefix(version, game+"-") {
						mapped = game
						_, err = forgeCoordinateFor(game, version)
						if err != nil {
							mapped = ""
						}
						break
					}
				} else {
					if source.legacy != (game == "1.20.1") {
						continue
					}
					if _, e := neoForgeCoordinateFor(game, version); e == nil {
						mapped = game
						core := version
						if source.legacy {
							core = strings.TrimPrefix(core, game+"-")
						}
						preview = !validNumericForgeBuild(core)
						break
					}
				}
			}
			if mapped == "" {
				r.Unmapped[source.platform] = append(r.Unmapped[source.platform], version)
				continue
			}
			if !wanted(mapped) {
				continue
			}
			dest := r.Platforms
			if preview {
				dest = r.Previews
			}
			dest[source.platform][mapped] = append(dest[source.platform][mapped], version)
		}
	}
	body, err := h.JSON(ctx, fabricGameCatalogURL)
	if err != nil {
		return VersionReport{}, fmt.Errorf("Fabric games: %w", err)
	}
	var games []struct {
		Version string `json:"version"`
		Stable  *bool  `json:"stable"`
	}
	if err = json.Unmarshal(body.Data, &games); err != nil || len(games) == 0 {
		return VersionReport{}, fmt.Errorf("invalid Fabric game list")
	}
	var queue []string
	seen := map[string]bool{}
	for _, g := range games {
		if g.Stable == nil || g.Version == "" {
			return VersionReport{}, fmt.Errorf("invalid Fabric game entry")
		}
		if *g.Stable && slices.Contains(mc.Versions, g.Version) && wanted(g.Version) && !seen[g.Version] {
			if !validProviderVersion(g.Version) {
				return VersionReport{}, fmt.Errorf("invalid Fabric release identifier")
			}
			seen[g.Version] = true
			queue = append(queue, g.Version)
		}
	}
	if len(queue) > 256 {
		return VersionReport{}, fmt.Errorf("Fabric query count exceeds 256 releases")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var first error
	// Fixed concurrency and shared cancellation keep release network work bounded.
	workers := min(4, len(queue))
	for i := 0; i < workers; i++ {
		wg.Go(func() {
			for {
				mu.Lock()
				if first != nil || len(queue) == 0 {
					mu.Unlock()
					return
				}
				game := queue[0]
				queue = queue[1:]
				mu.Unlock()
				stable, previews, err := fabricReportVersions(ctx, h, game)
				mu.Lock()
				if err != nil && first == nil {
					first = fmt.Errorf("Fabric %s: %w", game, err)
					cancel()
				}
				if err == nil {
					if len(stable) > 0 {
						r.Platforms["fabric"][game] = stable
					}
					if len(previews) > 0 {
						r.Previews["fabric"][game] = previews
					}
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if first != nil {
		return VersionReport{}, first
	}
	if err := ctx.Err(); err != nil {
		return VersionReport{}, err
	}
	for _, groups := range []map[string]map[string][]string{r.Platforms, r.Previews} {
		for _, byGame := range groups {
			for game, versions := range byGame {
				byGame[game] = sortVersions(versions)
			}
		}
	}
	for k, v := range r.Unmapped {
		r.Unmapped[k] = sortVersions(v)
	}
	return r, r.Validate(false)
}

func readMavenVersions(data []byte) ([]string, error) {
	var m struct {
		XMLName  xml.Name `xml:"metadata"`
		Versions []string `xml:"versioning>versions>version"`
	}
	if err := xml.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if len(m.Versions) == 0 {
		return nil, fmt.Errorf("empty Maven versions")
	}
	for _, v := range m.Versions {
		if !validProviderVersion(v) {
			return nil, fmt.Errorf("invalid Maven version")
		}
	}
	return m.Versions, nil
}

func fabricReportVersions(ctx context.Context, h *HTTP, game string) (stable, preview []string, err error) {
	if !validProviderVersion(game) {
		return nil, nil, fmt.Errorf("invalid game version")
	}
	doc, err := h.JSON(ctx, fabricLoaderCatalogURL+game)
	if err != nil {
		return nil, nil, err
	}
	var entries []struct {
		Loader struct {
			Version string `json:"version"`
			Stable  *bool  `json:"stable"`
		} `json:"loader"`
		Launcher struct {
			MinimumJava int `json:"min_java_version"`
		} `json:"launcherMeta"`
	}
	if err = json.Unmarshal(doc.Data, &entries); err != nil {
		return nil, nil, err
	}
	if entries == nil {
		return nil, nil, fmt.Errorf("missing loader list")
	}
	for _, v := range entries {
		if !validProviderVersion(v.Loader.Version) || v.Loader.Stable == nil {
			return nil, nil, fmt.Errorf("invalid loader metadata")
		}
		if v.Launcher.MinimumJava <= 0 {
			continue
		}
		if *v.Loader.Stable {
			stable = append(stable, v.Loader.Version)
		} else {
			preview = append(preview, v.Loader.Version)
		}
	}
	return stable, preview, nil
}

// Validate rejects invalid or partial release inputs; a checked-in historical
// default may lack provenance but never masquerades as a fetched release.
func (r VersionReport) Validate(release bool) error {
	if r.Schema != 1 || len(r.Minecraft) == 0 || r.Minecraft[0] != r.LatestRelease {
		return fmt.Errorf("invalid catalog schema/latest release")
	}
	if r.GeneratedAt != "" {
		if _, err := time.Parse(time.RFC3339, r.GeneratedAt); err != nil || !slices.Equal(r.Sources, sourceURLs()) {
			return fmt.Errorf("invalid catalog provenance")
		}
	} else if release || len(r.Sources) != 0 {
		return fmt.Errorf("missing release provenance")
	}
	if release && r.Partial {
		return fmt.Errorf("partial catalog cannot be injected")
	}
	seen := map[string]bool{}
	for _, v := range r.Minecraft {
		if !validProviderVersion(v) || v == "." || v == ".." || seen[v] {
			return fmt.Errorf("invalid/duplicate game version")
		}
		seen[v] = true
	}
	for _, groups := range []map[string]map[string][]string{r.Platforms, r.Previews} {
		for platform, byGame := range groups {
			if platform != "fabric" && platform != "neoforge" && platform != "forge" {
				return fmt.Errorf("unknown platform %s", platform)
			}
			for game, versions := range byGame {
				if !seen[game] || len(versions) == 0 {
					return fmt.Errorf("invalid %s game group", platform)
				}
				if !slices.Equal(versions, sortVersions(slices.Clone(versions))) {
					return fmt.Errorf("unsorted/duplicate %s versions", platform)
				}
				local := map[string]bool{}
				for _, v := range versions {
					if !validProviderVersion(v) || local[v] {
						return fmt.Errorf("invalid/duplicate loader version")
					}
					local[v] = true
					switch platform {
					case "forge":
						if _, err := forgeCoordinateFor(game, v); err != nil {
							return err
						}
					case "neoforge":
						if _, err := neoForgeCoordinateFor(game, v); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	for _, platform := range []string{"fabric", "neoforge", "forge"} {
		if r.Platforms[platform] == nil || r.Previews[platform] == nil {
			return fmt.Errorf("missing %s catalog", platform)
		}
		for game, versions := range r.Platforms[platform] {
			for _, v := range versions {
				if slices.Contains(r.Previews[platform][game], v) {
					return fmt.Errorf("version appears in both release and preview")
				}
				if platform == "neoforge" {
					core := v
					if game == "1.20.1" {
						core = strings.TrimPrefix(v, game+"-")
					}
					if !validNumericForgeBuild(core) {
						return fmt.Errorf("qualified NeoForge release")
					}
				}
			}
		}
	}
	for platform, versions := range r.Unmapped {
		if platform != "fabric" && platform != "forge" && platform != "neoforge" {
			return fmt.Errorf("unknown unmapped platform %s", platform)
		}
		if !slices.Equal(versions, sortVersions(slices.Clone(versions))) {
			return fmt.Errorf("unsorted/duplicate unmapped versions")
		}
		for _, v := range versions {
			if !validProviderVersion(v) {
				return fmt.Errorf("invalid unmapped version")
			}
		}
	}
	return nil
}
