package metrics

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// TestMetricsHandlerPooledGzipOptContract defines all failure modes for the
// bounded GC-surviving gzip writer pool on Registry.Handler() before
// implementation:
//  1. Accept-Encoding: gzip returns Content-Encoding: gzip and Vary: Accept-Encoding,
//     and gunzipping yields valid identical exposition text (tested byte-for-byte
//     on a static registry and semantically on the full New() registry).
//  2. Missing Accept-Encoding or gzip;q=0 returns plain uncompressed text.
//  3. Across forced runtime.GC() cycles, gzip scrapes reuse pooled *gzip.Writer
//     instances instead of allocating a fresh ~800 KiB flate.compressor per scrape.
//  4. Concurrent gzip and plain scrapes pass cleanly under -race.
func TestMetricsHandlerPooledGzipOptContract(t *testing.T) {
	staticProm := prometheus.NewRegistry()
	staticGauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_gzip_pool_static_gauge", Help: "help"})
	staticGauge.Set(99)
	staticProm.MustRegister(staticGauge)
	staticHandler := (&Registry{registry: staticProm}).Handler()

	reg := New(1, "node-1")
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_gzip_pool_gauge", Help: "help"})
	g.Set(42)
	reg.PrometheusRegistry().MustRegister(g)
	handler := reg.Handler()

	// 1. Exact byte-for-byte plain vs gzip parity on static registry.
	plainStaticRec := httptest.NewRecorder()
	staticHandler.ServeHTTP(plainStaticRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	gzStaticRec := httptest.NewRecorder()
	gzStaticReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	gzStaticReq.Header.Set("Accept-Encoding", "gzip")
	staticHandler.ServeHTTP(gzStaticRec, gzStaticReq)
	grStatic, err := gzip.NewReader(gzStaticRec.Body)
	if err != nil {
		t.Fatalf("static gzip.NewReader: %v", err)
	}
	unzippedStatic, err := io.ReadAll(grStatic)
	_ = grStatic.Close()
	if err != nil {
		t.Fatalf("static gunzip: %v", err)
	}
	if string(unzippedStatic) != plainStaticRec.Body.String() {
		t.Fatalf("static gunzipped metrics mismatch:\ngot:\n%s\nwant:\n%s", string(unzippedStatic), plainStaticRec.Body.String())
	}

	// Plain vs gzip on full Registry.
	plainRec := httptest.NewRecorder()
	plainReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	handler.ServeHTTP(plainRec, plainReq)
	if plainRec.Code != http.StatusOK {
		t.Fatalf("plain status = %d, want 200", plainRec.Code)
	}
	if ce := plainRec.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("plain Content-Encoding = %q, want empty", ce)
	}

	// 2. gzip;q=0 must NOT compress.
	q0Rec := httptest.NewRecorder()
	q0Req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	q0Req.Header.Set("Accept-Encoding", "gzip;q=0, identity")
	handler.ServeHTTP(q0Rec, q0Req)
	if ce := q0Rec.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("gzip;q=0 Content-Encoding = %q, want empty", ce)
	}

	// 3. Accept-Encoding: gzip must compress and decode cleanly.
	gzRec := httptest.NewRecorder()
	gzReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	gzReq.Header.Set("Accept-Encoding", "deflate, gzip;q=0.8")
	handler.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK {
		t.Fatalf("gzip status = %d, want 200", gzRec.Code)
	}
	if ce := gzRec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("gzip Content-Encoding = %q, want gzip", ce)
	}
	if vary := gzRec.Header().Get("Vary"); vary == "" {
		t.Fatalf("gzip response missing Vary header")
	}
	gr, err := gzip.NewReader(gzRec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unzipped, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil {
		t.Fatalf("gunzip read: %v", err)
	}
	if !strings.Contains(string(unzipped), "test_gzip_pool_gauge 42") {
		t.Fatalf("gunzipped full metrics missing test_gzip_pool_gauge 42")
	}

	// 4. Concurrent gzip and plain scrapes under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
				if (id+j)%2 == 0 {
					req.Header.Set("Accept-Encoding", "gzip")
				}
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent scrape status = %d", rec.Code)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	// 5. Across forced runtime.GC(), gzip scrape on staticHandler must reuse pooled
	//    *gzip.Writer rather than re-allocating a fresh ~800 KiB flate compressor.
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 4; i++ {
		runtime.GC()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		staticHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("GC scrape %d failed: code=%d ce=%q", i, rec.Code, rec.Header().Get("Content-Encoding"))
		}
	}
	runtime.ReadMemStats(&after)
	allocPerScrape := (after.TotalAlloc - before.TotalAlloc) / 4
	// Without GC-surviving gzip pool, each scrape allocates >= 800 KiB for flate.NewWriter.
	if allocPerScrape > 64*1024 {
		t.Fatalf("gzip scrape allocated %d B/scrape across GC, want <= 65536 (pooled *gzip.Writer)", allocPerScrape)
	}
}
