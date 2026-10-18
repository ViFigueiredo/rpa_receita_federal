package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATA_DIR", "")
	t.Setenv("CNPJ_BASE_URL", "")
	t.Setenv("PARALLELISM", "")
	t.Setenv("RETRY_MAX", "")
	t.Setenv("FORCE_PROMOTE", "")

	c := Load()
	if c.DataDir != "./data/cnpj" {
		t.Fatalf("DataDir=%q want ./data/cnpj", c.DataDir)
	}
	if c.Parallelism != 4 {
		t.Fatalf("Parallelism=%d", c.Parallelism)
	}
	if c.RetryMax != 5 {
		t.Fatalf("RetryMax=%d", c.RetryMax)
	}
	if c.ForcePromote {
		t.Fatal("ForcePromote deveria ser false por default")
	}
}

func TestLoadEnv(t *testing.T) {
	t.Setenv("DATA_DIR", "/tmp/cnpj")
	t.Setenv("PARALLELISM", "6")
	t.Setenv("FORCE_PROMOTE", "1")
	c := Load()
	if c.DataDir != "/tmp/cnpj" {
		t.Fatalf("DataDir=%q", c.DataDir)
	}
	if c.Parallelism != 6 {
		t.Fatalf("Parallelism=%d", c.Parallelism)
	}
	if !c.ForcePromote {
		t.Fatal("ForcePromote deveria ser true")
	}
}
