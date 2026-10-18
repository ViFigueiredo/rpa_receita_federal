package discover

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
)

var reRef = regexp.MustCompile(`20\d{2}-(0[1-9]|1[0-2])`)

// ListRefs busca HTML em baseURL e extrai refs YYYY-MM únicas ordenadas
func ListRefs(ctx context.Context, client *http.Client, baseURL string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("discover new request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("discover GET %s: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discover GET %s: status %d", baseURL, resp.StatusCode)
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

// DiscoverWithFallback tenta cada URL em ordem até obter refs não-vazias
func DiscoverWithFallback(ctx context.Context, client *http.Client, urls []string) ([]string, string, error) {
	var lastErr error
	for _, u := range urls {
		refs, err := ListRefs(ctx, client, u)
		if err != nil {
			lastErr = err
			continue
		}
		if len(refs) > 0 {
			return refs, u, nil
		}
		lastErr = fmt.Errorf("discover %s: nenhum ref encontrado", u)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("discover: nenhuma URL fornecida")
	}
	return nil, "", lastErr
}
