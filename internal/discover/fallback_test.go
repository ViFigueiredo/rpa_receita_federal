package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Regressão: a falha da URL primária não pode ficar escondida atrás do erro do último fallback.
func TestDiscoverWithFallbackReportaTodasAsFalhas(t *testing.T) {
	primaria := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer primaria.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer fallback.Close()

	_, _, err := DiscoverWithFallback(context.Background(), primaria.Client(), []string{primaria.URL, fallback.URL})
	if err == nil {
		t.Fatal("esperava erro")
	}
	for _, want := range []string{primaria.URL, "504", fallback.URL, "401"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("erro %q não contém %q", err, want)
		}
	}
}
