package discover

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

var reRef = regexp.MustCompile(`20\d{2}-(0[1-9]|1[0-2])`)

// ListRefs busca HTML em baseURL e extrai refs YYYY-MM únicas ordenadas
func ListRefs(ctx context.Context, client *http.Client, baseURL string) ([]string, error) {
	method := http.MethodGet
	if strings.Contains(baseURL, "public.php/webdav") {
		method = "PROPFIND"
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("discover new request: %w", err)
	}
	if method == "PROPFIND" {
		req.Header.Set("Depth", "1")
		req.SetBasicAuth("YggdBLfdninEJX9", "")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("discover %s %s: %w", method, baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != 207 {
		return nil, fmt.Errorf("discover %s %s: status %d", method, baseURL, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("discover read body: %w", err)
	}
	seen := map[string]bool{}
	var refs []string
	for _, m := range reRef.FindAllString(string(b), -1) {
		if !seen[m] {
			seen[m] = true
			refs = append(refs, m)
		}
	}
	sort.Strings(refs)
	return refs, nil
}

func LatestRef(refs []string) string {
	if len(refs) == 0 {
		return ""
	}
	return refs[len(refs)-1]
}

// CheckNew compara latest vs state.UltimoRefProcessado
func CheckNew(ultimoRef, latest string) bool {
	if latest == "" {
		return false
	}
	return ultimoRef != latest
}

// DiscoverWithFallback tenta cada URL em ordem até obter refs não-vazias.
// Falhas de todas as fontes são agregadas: a causa da primária nunca fica
// escondida atrás do erro do último fallback.
func DiscoverWithFallback(ctx context.Context, client *http.Client, urls []string) ([]string, string, error) {
	if len(urls) == 0 {
		return nil, "", fmt.Errorf("discover: nenhuma URL fornecida")
	}
	errs := make([]error, 0, len(urls))
	for _, u := range urls {
		refs, err := ListRefs(ctx, client, u)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(refs) == 0 {
			errs = append(errs, fmt.Errorf("discover %s: nenhum ref encontrado", u))
			continue
		}
		return refs, u, nil
	}
	return nil, "", fmt.Errorf("discover: todas as fontes falharam: %w", errors.Join(errs...))
}
