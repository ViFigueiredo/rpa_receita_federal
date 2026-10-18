package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// State persiste em DATA_DIR/state.json
type State struct {
	UltimoRefProcessado string `json:"ultimo_ref_processado"`
	UltimoCheck         string `json:"ultimo_check"`
}

func Path(dataDir string) string {
	return filepath.Join(dataDir, "state.json")
}

func Load(dataDir string) (State, error) {
	p := Path(dataDir)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, nil
		}
		return State{}, fmt.Errorf("state load %s: %w", p, err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("state parse %s: %w", p, err)
	}
	return s, nil
}

// Save atômico: tmp + rename
func Save(dataDir string, s State) error {
	p := Path(dataDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("state mkdir: %w", err)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("state marshal: %w", err)
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("state write tmp: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("state rename: %w", err)
	}
	return nil
}

// CurrentSymlink = DATA_DIR/current -> silver/ref=AAAA-MM
func CurrentSymlink(dataDir string) string {
	return filepath.Join(dataDir, "current")
}

func SilverRefDir(dataDir, ref string) string {
	return filepath.Join(dataDir, "silver", "ref="+ref)
}

// Promote atualiza symlink current de forma atômica (tmp symlink + rename) com alvo relativo.
func Promote(dataDir, ref string) error {
	target := SilverRefDir(dataDir, ref)
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("promote: silver ref não existe %s: %w", target, err)
	}
	rel, err := filepath.Rel(dataDir, target)
	if err != nil {
		rel = target
	}
	link := CurrentSymlink(dataDir)
	tmp := link + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Symlink(rel, tmp); err != nil {
		return fmt.Errorf("promote symlink tmp: %w", err)
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("promote rename: %w", err)
	}
	return nil
}
