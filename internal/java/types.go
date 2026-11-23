package java

import (
	"errors"
	"fmt"
)

const (
	SourceManaged = "managed"
	SourceSystem  = "system"
)

var (
	ErrInstallLocked       = errors.New("another Java runtime installation is in progress")
	ErrManagedSlotConflict = errors.New("managed Java slot has an unsupported layout")
)

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

type ExternalError struct {
	Op  string
	Err error
}

func (e *ExternalError) Error() string { return fmt.Sprintf("%s: %v", e.Op, e.Err) }
func (e *ExternalError) Unwrap() error { return e.Err }

type IntegrityError struct {
	Message string
}

func (e *IntegrityError) Error() string { return e.Message }

type Release struct {
	Major       int    `json:"major"`
	ReleaseName string `json:"releaseName"`
	Version     string `json:"version"`
	PackageName string `json:"packageName,omitempty"`
}

type Descriptor struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"displayName"`
	Vendor           string   `json:"vendor,omitempty"`
	Version          string   `json:"version,omitempty"`
	Major            int      `json:"major,omitempty"`
	Source           string   `json:"source"`
	Executable       string   `json:"executable"`
	Valid            bool     `json:"valid"`
	Error            string   `json:"error,omitempty"`
	Architecture     string   `json:"architecture,omitempty"`
	InstalledRelease *Release `json:"installedRelease,omitempty"`
	AvailableRelease *Release `json:"availableRelease,omitempty"`
}

type Inventory struct {
	Runtimes []Descriptor `json:"runtimes"`
}

type Catalog struct {
	AvailableReleases        []int `json:"availableReleases"`
	AvailableLTSReleases     []int `json:"availableLtsReleases"`
	MostRecentFeatureRelease int   `json:"mostRecentFeatureRelease"`
	MostRecentLTS            int   `json:"mostRecentLts"`
	TipVersion               int   `json:"tipVersion"`
}

type Package struct {
	Release
	Architecture string
	OS           string
	URL          string
	Size         int64
	Checksum     string
}

func ManagedID(major int) string {
	return fmt.Sprintf("managed:temurin-%d", major)
}
