package minecraft

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (m *Manager) AcceptEULA() error {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()

	path := filepath.Join(m.root, "eula.txt")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = nil
	} else if err != nil {
		return fmt.Errorf("read eula.txt: %w", err)
	}
	updated := updateOrderedProperties(string(data), map[string]string{"eula": "true"}, []string{"eula"})
	if err := writeFileAtomically(path, []byte(updated)); err != nil {
		return fmt.Errorf("accept Minecraft EULA: %w", err)
	}
	return nil
}
