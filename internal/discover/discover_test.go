package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLatestRef(t *testing.T) {
	tests := []struct {
		name string
		refs []string
		want string
	}{
		{"vazio", nil, ""},
		{"ordenado", []string{"2024-09", "2024-10"}, "2024-10"},
		{"um", []string{"2024-01"}, "2024-01"},
	}
	for _, tc := range tests {
		if got := LatestRef(tc.refs); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestCheckNew(t *testing.T) {
	if !CheckNew("", "2024-10") {
		t.Error("esperava novo quando ultimo vazio")
	}
	if !CheckNew("2024-09", "2024-10") {
		t.Error("esperava novo quando diff")
	}
	if CheckNew("2024-10", "2024-10") {
		t.Error("não esperava novo quando igual")
	}
	if CheckNew("2024-10", "") {
		t.Error("não esperava novo quando latest vazio")
	}
}

func TestListRefs(t *testing.T) {
	html := `<a href="2024-09/">2024-09/</a><a href="2024-10/">2024-10/</a><a href="Cnaes.zip">Cnaes.zip</a>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(html))
	}))
	defer srv.Close()

	refs, err := ListRefs(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("ListRefs: %v", err)
	}
	if len(refs) != 2 || refs[0] != "2024-09" || refs[1] != "2024-10" {
		t.Fatalf("refs inesperado: %v", refs)
	}
}

func TestDiscoverWithFallback(t *testing.T) {
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer fail.Close()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<a href="2024-11/">2024-11/</a>`))
	}))
	defer ok.Close()

	refs, used, err := DiscoverWithFallback(context.Background(), ok.Client(), []string{fail.URL, ok.URL})
	if err != nil {
		t.Fatalf("DiscoverWithFallback: %v", err)
	}
	if used != ok.URL {
		t.Fatalf("used=%q want %q", used, ok.URL)
	}
	if len(refs) != 1 || refs[0] != "2024-11" {
		t.Fatalf("refs=%v", refs)
	}
}
