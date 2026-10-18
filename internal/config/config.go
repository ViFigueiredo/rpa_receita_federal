package config

import (
	"os"
	"strconv"
)

type Config struct {
	DataDir      string
	BaseURL      string
	FallbackURL  string
	Parallelism  int
	RetryMax     int
	ForcePromote bool
	LogLevel     string
}

func Load() Config {
	return Config{
		DataDir:      envOr("DATA_DIR", "/data/cnpj"),
		BaseURL:      envOr("CNPJ_BASE_URL", "https://dadosabertos.rfb.gov.br/CNPJ/"),
		FallbackURL:  envOr("CNPJ_FALLBACK_URL", "https://arquivos.receitafederal.gov.br/index.php/s/YggdBLfdninEJX9"),
		Parallelism:  envInt("PARALLELISM", 4),
		RetryMax:     envInt("RETRY_MAX", 5),
		ForcePromote: envOr("FORCE_PROMOTE", "0") == "1",
		LogLevel:     envOr("LOG_LEVEL", "info"),
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return d
}
