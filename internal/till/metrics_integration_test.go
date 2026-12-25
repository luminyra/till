//go:build integration

package till_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/cask/casktest"
)

// stall is a way to a server that can stop passing anything on, for connections
// of before and new ones, which it goes on taking.
type stall struct {
	net.Listener

	mu    sync.Mutex
	open  chan struct{} // closed while it passes on.
	conns []net.Conn
}

func newStall(t *testing.T, to string) *stall {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &stall{Listener: l, open: make(chan struct{})}
	close(s.open)
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := new(net.Dialer).DialContext(context.Background(), "tcp", to)
			if err != nil {
				_ = in.Close()
				continue
			}
			s.mu.Lock()
			s.conns = append(s.conns, in, out)
			s.mu.Unlock()
			go s.pass(in, out)
			go s.pass(out, in)
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.conns {
			_ = c.Close()
		}
	})
	return s
}

func (s *stall) pass(from, to net.Conn) {
	defer func() { _, _ = from.Close(), to.Close() }()
	b := make([]byte, 32<<10)
	for {
		n, err := from.Read(b)
		s.mu.Lock()
		open := s.open
		s.mu.Unlock()
		<-open
		if n > 0 {
			if _, err := to.Write(b[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *stall) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open = make(chan struct{})
}

func (s *stall) resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.open)
}

// A database that takes connections and does not answer holds up no scrape: it
// is without the gauges that are read from it, and has all else.
func TestMetricsWithoutAnswers(t *testing.T) {
	u, err := url.Parse(casktest.URL(t, "TILL_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	way := newStall(t, u.Host)
	u.Host = way.Addr().String()
	a := start(t, map[string]string{"TILL_DATABASE_URL": u.String()})
	scrape := func() (string, time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		begin := time.Now()
		resp, err := http.DefaultClient.Do(must(http.NewRequestWithContext(ctx, http.MethodGet, a.internal+"/metrics", nil)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%d, %v", resp.StatusCode, err)
		}
		return string(b), time.Since(begin)
	}
	read := []string{"till_closures_review", "till_disputes_due", "till_refunds_due", "till_provider_key_refused"}
	expect := func(when, body string, there bool) {
		t.Helper()
		for _, name := range read {
			if strings.Contains(body, "\n"+name) != there {
				t.Errorf("%s: %s there: %v, want %v", when, name, !there, there)
			}
		}
		for _, name := range []string{"tick_runs_total", "http_client_request_duration_seconds_count"} {
			if !strings.Contains(body, "\n"+name) {
				t.Errorf("%s: %s is not there", when, name)
			}
		}
	}
	time.Sleep(time.Second) // for the jobs to have run, which are counted too.
	body, _ := scrape()
	expect("before", body, true)

	way.stop()
	resume := sync.OnceFunc(way.resume)
	defer resume()
	for range 2 { // with the connections of before, and with a new one.
		body, took := scrape()
		expect("without answers", body, false)
		if took > 4*time.Second {
			t.Errorf("a scrape took %s", took)
		}
	}
	if n := strings.Count(a.logs(), `"level":"WARN","msg":"the metrics of what waits for a person cannot be read`); n != 2 {
		t.Errorf("%d warnings", n)
	}

	resume()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if body, _ = scrape(); strings.Contains(body, "\n"+read[0]) || time.Now().After(deadline) {
			break
		}
	}
	expect("after", body, true)
}
