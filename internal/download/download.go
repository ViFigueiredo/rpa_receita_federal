package download

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

type FileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Ref        string      `json:"ref"`
	ColetadoEm string      `json:"coletado_em"`
	Files      []FileEntry `json:"files"`
}

var reZip = regexp.MustCompile(`href="([^"]+\.zip)"`)

// ListFiles lista ZIPs em baseURL/ref/
func ListFiles(ctx context.Context, client *http.Client, baseURL, ref string) ([]string, error) {
	if baseURL == "" {
		return nil, fmt.Errorf("baseURL vazio")
	}
	if ref == "" {
		return nil, fmt.Errorf("ref vazio")
	}
	url := baseURL
	if url[len(url)-1] != '/' {
		url += "/"
	}
	url += ref + "/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download list %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download list %s: status %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range reZip.FindAllStringSubmatch(string(b), -1) {
		name := filepath.Base(m[1])
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func rawRefDir(dataDir, ref string) string {
	return filepath.Join(dataDir, "raw", "ref="+ref)
}

func isValidZIP(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return false
	}
	if hdr[0] != 'P' || hdr[1] != 'K' {
		return false
	}
	// archive/zip check
	r, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	_ = r.Close()
	return true
}

// DownloadAll baixa todos ZIPs do ref para raw/ref=.../ com paralelismo, resume e retry.
func DownloadAll(ctx context.Context, client *http.Client, baseURL, ref, dataDir string, parallelism, retryMax int) (*Manifest, error) {
	if parallelism < 1 {
		parallelism = 1
	}
	if retryMax < 1 {
		retryMax = 1
	}
	files, err := ListFiles(ctx, client, baseURL, ref)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("nenhum ZIP para ref %s", ref)
	}
	dir := rawRefDir(dataDir, ref)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	base := baseURL
	if base[len(base)-1] != '/' {
		base += "/"
	}
	base += ref + "/"

	sem := make(chan struct{}, parallelism)
	var mu sync.Mutex
	var entries []FileEntry
	var wg sync.WaitGroup
	errCh := make(chan error, len(files))

	for _, name := range files {
		name := name
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			dest := filepath.Join(dir, name)
			// idempotente: se já existe e válido, skip
			if fi, err := os.Stat(dest); err == nil && fi.Size() > 0 && isValidZIP(dest) {
				h, _ := fileSHA256(dest)
				mu.Lock()
				entries = append(entries, FileEntry{Name: name, Size: fi.Size(), SHA256: h})
				mu.Unlock()
				return
			}
			url := base + name
			var lastErr error
			for attempt := range retryMax {
				if ctx.Err() != nil {
					errCh <- ctx.Err()
					return
				}
				lastErr = downloadOne(ctx, client, url, dest)
				if lastErr == nil {
					break
				}
				if attempt+1 < retryMax {
					backoff := time.Duration(1<<attempt) * time.Second
					if backoff > 8*time.Second {
						backoff = 8 * time.Second
					}
					jitter := time.Duration(rand.Int64N(int64(backoff / 2)))
					select {
					case <-time.After(backoff + jitter):
					case <-ctx.Done():
						errCh <- ctx.Err()
						return
					}
				}
			}
			if lastErr != nil {
				errCh <- fmt.Errorf("download %s: %w", name, lastErr)
				return
			}
			fi, _ := os.Stat(dest)
			h, _ := fileSHA256(dest)
			mu.Lock()
			entries = append(entries, FileEntry{Name: name, Size: fi.Size(), SHA256: h})
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		if e != nil {
			return nil, e
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	m := &Manifest{Ref: ref, ColetadoEm: time.Now().UTC().Format(time.RFC3339), Files: entries}
	if err := writeManifest(dir, m); err != nil {
		return nil, err
	}
	return m, nil
}

func downloadOne(ctx context.Context, client *http.Client, url, dest string) error {
	tmp := dest + ".part"
	var offset int64
	if fi, err := os.Stat(tmp); err == nil {
		offset = fi.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	// Se servidor ignorou Range e retornou 200 com offset, recomeçar
	if offset > 0 && resp.StatusCode == http.StatusOK {
		_ = os.Remove(tmp)
		offset = 0
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(tmp, flags, 0o644)
	if err != nil {
		return err
	}
	// magic check on first chunk
	// copiamos e validamos depois
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	f.Close()
	// valida magic antes de promover
	f2, err := os.Open(tmp)
	if err != nil {
		return err
	}
	hdr := make([]byte, 4)
	n, _ := io.ReadFull(f2, hdr)
	f2.Close()
	if n < 4 || hdr[0] != 'P' || hdr[1] != 'K' {
		return fmt.Errorf("conteúdo não é ZIP (magic inválido)")
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	if !isValidZIP(dest) {
		return fmt.Errorf("ZIP inválido após download")
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeManifest(dir string, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "_manifest.json.tmp")
	final := filepath.Join(dir, "_manifest.json")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}
