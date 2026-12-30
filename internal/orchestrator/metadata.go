package orchestrator

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/duc256/infraforge/internal/report"
)

const (
	metadataFile = "run.json"
	ComposeFile  = "compose.json"
	ResultFile   = "result.json"

	projectPrefix = "infraforge-"
)

var runIDPattern = regexp.MustCompile(`^\d{8}t\d{6}z-[0-9a-f]{8}$`)

// Metadata is persisted before any resource exists so that an interrupted run
// can be recovered by "infraforge cleanup".
type Metadata struct {
	Format    int       `json:"format"`
	RunID     string    `json:"run_id"`
	Project   string    `json:"project"`
	DaemonID  string    `json:"daemon_id"`
	CreatedAt time.Time `json:"created_at"`
	// CleanedAt is set once no project resources remain.
	CleanedAt *time.Time `json:"cleaned_at"`
}

// NewRunID returns a sortable unique identifier.
func NewRunID(now time.Time) string {
	var b [4]byte
	rand.Read(b[:]) // never fails; the runtime aborts if the system has no entropy
	return now.UTC().Format("20060102t150405z") + "-" + hex.EncodeToString(b[:])
}

func newMetadata(now time.Time, daemonID string) Metadata {
	id := NewRunID(now)
	return Metadata{Format: 1, RunID: id, Project: projectPrefix + id, DaemonID: daemonID, CreatedAt: now.UTC()}
}

func (m Metadata) save(dir string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return report.WriteFile(filepath.Join(dir, metadataFile), append(data, '\n'))
}

// loadMetadata refuses anything that does not name an InfraForge project, so a
// damaged or edited file can never direct cleanup at other resources.
func loadMetadata(dir string) (Metadata, error) {
	var m Metadata
	data, err := os.ReadFile(filepath.Join(dir, metadataFile))
	if errors.Is(err, os.ErrNotExist) {
		return m, fmt.Errorf("no %s found; pass a run directory created by \"infraforge run\"", metadataFile)
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s is damaged: %w", metadataFile, err)
	}
	if m.Format != 1 || !runIDPattern.MatchString(m.RunID) || m.Project != projectPrefix+m.RunID || m.DaemonID == "" {
		return m, fmt.Errorf("%s does not describe an InfraForge run; refusing to clean up", metadataFile)
	}
	return m, nil
}
