package provider

import (
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBillFen(t *testing.T) {
	for s, want := range map[string]int64{"0.01000": 1, "-0.60": -60, "12": 1200, "0": 0, "-0.00": 0, "1.5": 150, "1.500": 150,
		"92233720368547756.99": 9223372036854775699} {
		if got, err := BillFen(s); err != nil || got != want {
			t.Errorf("BillFen(%q) = %d, %v; want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"", "-", "--1", "0.006", "0.01001", "1e3", "1,000.00", "+1", " 1", "1.", ".5", "NaN", "92233720368547758.08", "1.00.0"} {
		if got, err := BillFen(s); err == nil {
			t.Errorf("BillFen(%q) = %d; want an error", s, got)
		}
	}
}

func TestSum(t *testing.T) {
	var s Sum
	for _, n := range []int64{math.MaxInt64, -math.MaxInt64, -5} {
		if err := s.Add(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Equals("total", "-0.05"); err != nil {
		t.Fatal(err)
	}
	if err := s.Equals("total", "0.05"); !errors.Is(err, ErrInvalidBill) {
		t.Fatalf("another total: %v", err)
	}
	if err := s.Equals("total", "x"); !errors.Is(err, ErrInvalidBill) {
		t.Fatalf("no total: %v", err)
	}
	_ = s.Add(math.MinInt64 + 5)
	if err := s.Add(-1); !errors.Is(err, ErrInvalidBill) {
		t.Fatalf("out of range: %v", err)
	}
	if Count("rows", "2", 2) != nil || Count("rows", "2", 3) == nil || Count("rows", "", 0) == nil {
		t.Fatal("Count")
	}
	if _, err := Columns([]string{"a", "b", "a"}, "b"); !errors.Is(err, ErrInvalidBill) {
		t.Fatalf("a column twice: %v", err)
	}
}

func TestDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			http.Error(w, "gone", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, "0123456789")
	}))
	get := func(url string, limit int64) ([]byte, error) {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return Download(t.Context(), srv.Client(), req, limit)
	}
	if data, err := get(srv.URL+"/?token=s3cret", 10); err != nil || string(data) != "0123456789" {
		t.Fatalf("download: %q %v", data, err)
	}
	if _, err := get(srv.URL+"/", 9); !errors.Is(err, ErrInvalidBill) {
		t.Fatalf("too large: %v", err)
	}
	if _, err := get(srv.URL+"/gone?token=s3cret", 9); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("status: %v", err)
	}
	srv.Close()
	if _, err := get(srv.URL+"/?token=s3cret", 9); err == nil || strings.Contains(err.Error(), "s3cret") || errors.Is(err, ErrInvalidBill) {
		t.Fatalf("unreachable: %v", err)
	}
}
