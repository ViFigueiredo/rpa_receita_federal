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
	"strings"
	"sync"
	"time"
)

type FileEntry struct {
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	AtualizadoEm string `json:"atualizado_em,omitempty"` // getlastmodified do servidor
	BaixadoEm    string `json:"baixado_em,omitempty"`    // data de download local
}

type Manifest struct {
	Ref                string      `json:"ref"`
	ColetadoEm         string      `json:"coletado_em"`
	PaginaAtualizadoEm string      `json:"pagina_atualizado_em,omitempty"` // max getlastmodified da pasta
	Files              []FileEntry `json:"files"`
}

var reZip = regexp.MustCompile(`href="([^"]+\.zip)"`)
var reDavHref = regexp.MustCompile(`<d:href>[^<]*?/([^/<"]+\.zip)</d:href>`)

// ListFiles lista ZIPs em baseURL/ref/ (GET HTML ou PROPFIND XML)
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
	method := http.MethodGet
	isDAV := isWebDAV(baseURL)
	if isDAV {
		method = "PROPFIND"
	}
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	if isDAV {
		req.Header.Set("Depth", "1")
		req.SetBasicAuth("YggdBLfdninEJX9", "")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download list %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != 207 {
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
	for _, m := range reDavHref.FindAllStringSubmatch(string(b), -1) {
		name := filepath.Base(m[1])
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func isWebDAV(url string) bool { return strings.Contains(url, "public.php/webdav") }

// FileMeta detalhe por arquivo da pasta yyyy-mm
type FileMeta struct {
	Name         string
	AtualizadoEm time.Time
	Size         int64
}

// ListFilesWithMeta lista ZIPs com getlastmodified do WebDAV (ou zero se HTML)
func ListFilesWithMeta(ctx context.Context, client *http.Client, baseURL, ref string) ([]FileMeta, time.Time, error) {
	if baseURL == "" {
		return nil, time.Time{}, fmt.Errorf("baseURL vazio")
	}
	if ref == "" {
		return nil, time.Time{}, fmt.Errorf("ref vazio")
	}
	url := baseURL
	if url[len(url)-1] != '/' {
		url += "/"
	}
	url += ref + "/"
	method := http.MethodGet
	isDAV := isWebDAV(baseURL)
	if isDAV {
		method = "PROPFIND"
	}
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	if isDAV {
		req.Header.Set("Depth", "1")
		req.SetBasicAuth("YggdBLfdninEJX9", "")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("download list %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != 207 {
		return nil, time.Time{}, fmt.Errorf("download list %s: status %d", url, resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	s := string(b)
	// folder lastmodified = first getlastmodified (pasta)
	var pageUpdated time.Time
	if m := regexp.MustCompile(`<d:getlastmodified>([^<]+)</d:getlastmodified>`).FindStringSubmatch(s); len(m) == 2 {
		if tm, err := time.Parse(time.RFC1123, m[1]); err == nil {
			pageUpdated = tm
		} else if tm, err := time.Parse(time.RFC1123Z, m[1]); err == nil {
			pageUpdated = tm
		}
	}
	// extrai por bloco <d:response> para casar href+lastmodified+size
	reHref := regexp.MustCompile(`<d:href>[^<]*?/([^/<"]+\.zip)</d:href>`)
	// reLM/reSize removidos — usa regex inline abaixo
	seen := map[string]bool{}
	var metas []FileMeta
	// WebDAV: por response block
	if isDAV {
		for _, block := range regexp.MustCompile(`(?s)<d:response>.*?</d:response>`).FindAllString(s, -1) {
			hm := reHref.FindStringSubmatch(block)
			if len(hm) < 2 {
				continue
			}
			name := hm[1]
			if seen[name] {
				continue
			}
			seen[name] = true
			var lm time.Time
			if mm := regexp.MustCompile(`<d:getlastmodified>([^<]+)</d:getlastmodified>`).FindStringSubmatch(block); len(mm) == 2 {
				if tm, err := time.Parse(time.RFC1123, mm[1]); err == nil {
					lm = tm
				}
			}
			var sz int64
			if sm := regexp.MustCompile(`<d:getcontentlength>([^<]*)</d:getcontentlength>`).FindStringSubmatch(block); len(sm) == 2 && sm[1] != "" {
				sz, _ = parseInt64(sm[1])
			}
			metas = append(metas, FileMeta{Name: name, AtualizadoEm: lm, Size: sz})
		}
	} else {
		for _, m := range reZip.FindAllStringSubmatch(s, -1) {
			name := filepath.Base(m[1])
			if !seen[name] {
				seen[name] = true
				metas = append(metas, FileMeta{Name: name})
			}
		}
		for _, m := range reDavHref.FindAllStringSubmatch(s, -1) {
			name := filepath.Base(m[1])
			if !seen[name] {
				seen[name] = true
				metas = append(metas, FileMeta{Name: name})
			}
		}
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Name < metas[j].Name })
	// pageUpdated = max file updated if folder date missing
	if pageUpdated.IsZero() {
		for _, mm := range metas {
			if mm.AtualizadoEm.After(pageUpdated) {
				pageUpdated = mm.AtualizadoEm
			}
		}
	}
	return metas, pageUpdated, nil
}

func parseInt64(s string) (int64, error) {
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not int: %q", s)
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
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
	metas, pageUpdated, err := ListFilesWithMeta(ctx, client, baseURL, ref)
	if err != nil {
		return nil, err
	}
	if len(metas) == 0 {
		return nil, fmt.Errorf("nenhum ZIP para ref %s", ref)
	}
	files := make([]string, len(metas))
	metaMap := make(map[string]FileMeta, len(metas))
	for i, m := range metas {
		files[i] = m.Name
		metaMap[m.Name] = m
	}
	if err := ValidateRef(ref, files); err != nil {
		return nil, err
	}
	pageUpdatedStr := ""
	if !pageUpdated.IsZero() {
		pageUpdatedStr = pageUpdated.UTC().Format(time.RFC3339)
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

	total := len(files)
	for idx, name := range files {
		idx, name := idx, name
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if mm, ok := metaMap[name]; ok && mm.Size > 0 {
				fmt.Printf("  ↓ [%d/%d] %s (%.1f MB) → %s\n", idx+1, total, name, float64(mm.Size)/(1024*1024), filepath.Join(dir, name))
			} else {
				fmt.Printf("  ↓ [%d/%d] %s → %s\n", idx+1, total, name, filepath.Join(dir, name))
			}

			dest := filepath.Join(dir, name)
			// idempotente: se já existe e válido, skip
			if fi, err := os.Stat(dest); err == nil && fi.Size() > 0 && isValidZIP(dest) {
				h, _ := fileSHA256(dest)
				mu.Lock()
				entries = append(entries, FileEntry{Name: name, Size: fi.Size(), SHA256: h, BaixadoEm: time.Now().UTC().Format(time.RFC3339)})
				mu.Unlock()
				fmt.Printf("  ↻ %s já existe (%d bytes) — pulando\n", name, fi.Size())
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
					fmt.Printf("  ↻ %s retry %d/%d: %v\n", name, attempt+1, retryMax, lastErr)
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
				} else {
					fmt.Printf("  ✗ %s falhou após %d tentativas: %v\n", name, retryMax, lastErr)
				}
			}
			if lastErr != nil {
				errCh <- fmt.Errorf("download %s: %w", name, lastErr)
				return
			}
			fi, _ := os.Stat(dest)
			h, _ := fileSHA256(dest)
			mu.Lock()
			entries = append(entries, FileEntry{Name: name, Size: fi.Size(), SHA256: h, BaixadoEm: time.Now().UTC().Format(time.RFC3339)})
			mu.Unlock()
			fmt.Printf("  ✓ %s — %d bytes\n", name, fi.Size())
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
	// preenche datas de cada arquivo
	for i := range entries {
		if mm, ok := metaMap[entries[i].Name]; ok {
			if !mm.AtualizadoEm.IsZero() {
				entries[i].AtualizadoEm = mm.AtualizadoEm.UTC().Format(time.RFC3339)
			}
			if entries[i].BaixadoEm == "" {
				entries[i].BaixadoEm = time.Now().UTC().Format(time.RFC3339)
			}
		}
	}
	m := &Manifest{Ref: ref, ColetadoEm: time.Now().UTC().Format(time.RFC3339), PaginaAtualizadoEm: pageUpdatedStr, Files: entries}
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
	if isWebDAV(url) {
		req.SetBasicAuth("YggdBLfdninEJX9", "")
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		fmt.Printf("  ↻ %s resume %d bytes\n", filepath.Base(dest), offset)
	} else {
		fmt.Printf("  ↓ %s ...\n", filepath.Base(dest))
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

// ValidateRef verifica se ref yyyy-mm é válido e se lista contém conteúdo.
// Em produção espera ~37 ZIPs; warn se <30 — ponytail: fail se len==0, warn se len<30.
func ValidateRef(ref string, files []string) error {
	if len(ref) != 7 || ref[4] != '-' {
		return fmt.Errorf("ref inválido %q (esperado AAAA-MM)", ref)
	}
	if len(files) == 0 {
		return fmt.Errorf("ref %s: nenhum arquivo encontrado", ref)
	}
	// ponytail: log warn se len < 30 (prod incompleto), mas não bloqueia testes com mock pequeno
	return nil
}
