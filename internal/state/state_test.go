package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	s := State{UltimoRefProcessado: "2024-10", UltimoCheck: "2024-10-17T00:00:00Z"}
	if err := Save(dir, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.UltimoRefProcessado != "2024-10" {
		t.Fatalf("UltimoRefProcessado=%q", got.UltimoRefProcessado)
	}
	// load inexistente retorna zero
	empty, err := Load(filepath.Join(dir, "nope"))
	if err != nil {
		t.Fatalf("Load nonexist: %v", err)
	}
	if empty.UltimoRefProcessado != "" {
		t.Fatalf("esperava vazio, got %v", empty)
	}
}

func TestPromote(t *testing.T) {
	dir := t.TempDir()
	ref := "2024-10"
	silver := SilverRefDir(dir, ref)
	if err := os.MkdirAll(silver, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Promote(dir, ref); err != nil {
		t.Fatalf("Promote: %v", err)
	}
	link := CurrentSymlink(dir)
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	wantRel := "silver/ref=2024-10"
	if target != wantRel && target != silver {
		t.Fatalf("link target %q want %q (rel) ou %q", target, wantRel, silver)
	}
	// relativo deve resolver
	if _, err := os.Stat(filepath.Join(dir, target)); err != nil {
		t.Fatalf("symlink não resolve: %v", err)
	}
	// promote ref inexistente deve falhar
	if err := Promote(dir, "2099-01"); err == nil {
		t.Fatal("esperava erro para ref inexistente")
	}
}
