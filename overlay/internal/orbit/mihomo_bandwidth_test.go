package orbit

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMihomoConnectionQueryValidation(t *testing.T) {
	for _, raw := range []string{
		"query=a&query=b", "query=%ZZ", "query=%ff", "query=a%00b", "query=" + url.QueryEscape(strings.Repeat("长", 257)),
		"order=bad", "limit=0", "limit=501", "limit=-1", "limit=+1", "limit=1.0", "limit=10123456", "offset=-1",
		"limit=50&limit=50",
	} {
		q, _, err := parseMihomoConnectionQuery(raw)
		if err == nil {
			t.Errorf("%q accepted: %+v", raw, q)
		}
	}
	for raw, want := range map[string]mihomoConnectionQuery{
		"query=%20Docker%20":              {Search: "Docker", Order: "start", Limit: 50},
		"limit=20&offset=80&order=upload": {Order: "upload", Limit: 20, Offset: 80},
		"query=":                          {Order: "start", Limit: 50},
	} {
		q, paged, err := parseMihomoConnectionQuery(raw)
		if err != nil || !paged || q != want {
			t.Errorf("%q: %+v %v %v", raw, q, paged, err)
		}
	}
	if q, paged, err := parseMihomoConnectionQuery("source=valid&fresh=0"); err != nil || paged || q != (mihomoConnectionQuery{}) {
		t.Fatal("legacy query changed", q, paged, err)
	}
}

func TestMihomoConnectionsProjectionAndWindow(t *testing.T) {
	const id = "00000000-0000-0000-0000-%012d"
	ov := mihomoOverview{Count: 125}
	for i := 124; i >= 0; i-- {
		ov.Connections = append(ov.Connections, mihomoConnection{
			ID: fmt.Sprintf(id, i), Host: fmt.Sprintf("site-%03d.test", i), Process: []string{"Code.exe", "chrome.exe", "sync"}[i%3],
			Rule: "DomainSuffix", Network: "tcp", Port: 443, Chains: []string{"东京", "开发工具", fmt.Sprintf("line-%03d", i)},
			Start: time.Unix(int64(i), 0), Download: uint64(i % 5), Upload: uint64(i % 7),
		})
	}
	if got := projectMihomoConnections(ov, mihomoConnectionQuery{Search: "docker", Order: "start", Limit: 50}); len(got.Connections) != 0 {
		t.Fatal("empty match leak")
	}
	page := projectMihomoConnections(ov, mihomoConnectionQuery{Order: "start", Limit: 50})
	if len(page.Connections) != 50 || page.Matched != 125 || page.Retained != 125 || !page.HasMore || page.Connections[0].ID != fmt.Sprintf(id, 124) || page.Connections[49].ID != fmt.Sprintf(id, 75) {
		t.Fatalf("bad first page: %+v", page)
	}
	last := projectMihomoConnections(ov, mihomoConnectionQuery{Order: "start", Limit: 50, Offset: 100})
	if len(last.Connections) != 25 || last.HasMore || last.Connections[0].ID != fmt.Sprintf(id, 24) || last.Connections[24].ID != fmt.Sprintf(id, 0) {
		t.Fatalf("bad last page: %+v", last)
	}
	if out := projectMihomoConnections(ov, mihomoConnectionQuery{Order: "start", Limit: 50, Offset: 500}); out.Connections == nil || len(out.Connections) != 0 || out.HasMore {
		t.Fatalf("empty last page: %+v", out)
	}
	for order, want := range map[string]uint64{"download": 4, "upload": 6} {
		page := projectMihomoConnections(ov, mihomoConnectionQuery{Order: order, Limit: 50})
		row := page.Connections[0]
		value := row.Upload
		if order == "download" {
			value = row.Download
		}
		if value != want || ov.Connections[0].ID != fmt.Sprintf(id, 124) {
			t.Fatalf("invalid or mutating sort %s", order)
		}
	}
	for search, count := range map[string]int{"DOCKER": 0, "code.exe": 42, "東京 CHROME.EXE": 0, "sync PROCESS": 0, "开发工具 chrome.exe": 0, "443": 125, "TOKYO": 0} {
		got := projectMihomoConnections(ov, mihomoConnectionQuery{Search: strings.ToLower(search), Order: "start", Limit: 50})
		if got.Matched != count {
			t.Errorf("search %q got %d want %d", search, got.Matched, count)
		}
	}
}

func TestMihomoConnectionsAPIReusesWindowAndLegacy(t *testing.T) {
	var reads atomic.Int32
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/connections" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		reads.Add(1)
		makeRows := func() []byte {
			type metadata struct {
				Host            string `json:"host"`
				Process         string `json:"process"`
				Network         string `json:"network"`
				DestinationPort int    `json:"destinationPort"`
			}
			type row struct {
				ID       string    `json:"id"`
				Metadata metadata  `json:"metadata"`
				Chains   []string  `json:"chains"`
				Start    time.Time `json:"start"`
				Download uint64    `json:"download"`
			}
			rows := make([]row, 125)
			for i := range rows {
				rows[i] = row{
					ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", i),
					Metadata: metadata{
						Host: fmt.Sprintf("site-%03d.test", i), Process: "Code.exe", Network: "tcp", DestinationPort: 443,
					},
					Chains: []string{"开发工具"}, Start: time.Unix(int64(i), 0), Download: uint64(i),
				}
			}
			b, _ := json.Marshal(rows)
			return b
		}
		fmt.Fprintf(w, `{"uploadTotal":8,"downloadTotal":9000,"memory":1024,"connections":%s}`, makeRows())
	})
	read := func(query string) []byte {
		t.Helper()
		w := f.request("GET", "/connections?source="+url.QueryEscape(f.source)+"&"+query, "", true)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s response %d %s", query, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	raw := read("order=download&limit=50")
	var page mihomoConnectionPage
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Connections) != 50 || page.Matched != 125 || !page.HasMore || page.Connections[0].Download != 124 || page.Connections[49].Download != 75 {
		t.Fatalf("bad server page %v %+v", err, page)
	}
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || containsSensitive(raw) || reads.Load() != 1 {
		t.Fatal("bad wire response", reads.Load())
	}
	low := read("order=download&limit=20&offset=80")
	var tail mihomoConnectionPage
	if err := json.Unmarshal(low, &tail); err != nil || len(tail.Connections) != 20 || !tail.HasMore || tail.Connections[19].Download != 25 || reads.Load() != 1 {
		t.Fatalf("cached window read twice or wrong: %d %+v %v", reads.Load(), tail, err)
	}
	filtered := read("query=site-124&order=start&limit=50")
	var filteredPage mihomoConnectionPage
	if err := json.Unmarshal(filtered, &filteredPage); err != nil || filteredPage.Matched != 1 || len(filteredPage.Connections) != 1 || filteredPage.Connections[0].ID != fmt.Sprintf("00000000-0000-0000-0000-%012d", 124) || reads.Load() != 1 {
		t.Fatalf("filter bad or new upstream read: %+v", filteredPage)
	}
	legacy := read("")
	var old mihomoOverview
	if err := json.Unmarshal(legacy, &old); err != nil || old.Count != 125 || len(old.Connections) != 125 || strings.Contains(string(legacy), "matched") {
		t.Fatalf("legacy page not backward compatible %+v", old)
	}
	brief := read("query=not-there&limit=50")
	if !bytes.Contains(brief, []byte(`"connections":[]`)) {
		t.Fatalf("empty list ambiguous %s", brief)
	}
	for _, q := range []string{"query=bad%ZZ", "order=nope", "limit=501", "limit=-1"} {
		w := f.request("GET", "/connections?source="+url.QueryEscape(f.source)+"&"+q, "", true)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted: %d", q, w.Code)
		}
	}
	w := f.request("GET", "/connections?source="+url.QueryEscape(f.source)+"&query=code", "", false)
	if w.Code != 403 {
		t.Fatal("authorization weakened", w.Code)
	}
}

func TestMihomoConnectionsAPICompressionSingleFlight(t *testing.T) {
	var reads atomic.Int32
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		type metadata struct {
			Host            string `json:"host"`
			Process         string `json:"process"`
			Network         string `json:"network"`
			DestinationPort int    `json:"destinationPort"`
		}
		type row struct {
			ID       string    `json:"id"`
			Metadata metadata  `json:"metadata"`
			Rule     string    `json:"rule"`
			Start    time.Time `json:"start"`
			Download uint64    `json:"download"`
		}
		rows := make([]row, 125)
		for i := range rows {
			rows[i] = row{
				ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", i),
				Metadata: metadata{
					Host: strings.Repeat("very-long-domain-", 3) + fmt.Sprintf("%03d.test", i), Process: "Code.exe", Network: "tcp", DestinationPort: 443,
				},
				Rule: "DomainSuffix", Start: time.Unix(int64(i), 0), Download: uint64(i),
			}
		}
		raw, _ := json.Marshal(rows)
		fmt.Fprintf(w, `{"uploadTotal":8,"downloadTotal":9000,"connections":%s}`, raw)
	})
	var wg sync.WaitGroup
	for _, q := range []string{"query=very-long-domain&order=start&limit=50", "query=very-long-domain&order=download&limit=20", "query=very-long-domain&order=upload&offset=50&limit=20"} {
		wg.Go(func() {
			r := httptest.NewRequest("GET", "http://127.0.0.1:9780/api/mihomo/connections?source="+url.QueryEscape(f.source)+"&"+q, nil)
			r.Header.Set("X-Orbit", "1")
			r.Header.Set("X-Orbit-Key", f.s.operator)
			r.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Errorf("bad status %d %s", w.Code, w.Body)
				return
			}
			var body []byte
			if w.Header().Get("Content-Encoding") == "gzip" {
				reader, err := gzip.NewReader(w.Body)
				if err != nil {
					t.Error(err)
					return
				}
				body, err = io.ReadAll(reader)
				reader.Close()
				if err != nil {
					t.Error(err)
					return
				}
			} else {
				t.Error("expected compressed page")
				return
			}
			var page mihomoConnectionPage
			wantRows := 50
			if strings.Contains(q, "limit=20") {
				wantRows = 20
			}
			if err := json.Unmarshal(body, &page); err != nil || len(page.Connections) != wantRows || page.Matched != 125 {
				t.Errorf("bad decode %q %v %+v", q, err, page)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 1 {
		t.Fatalf("expected one upstream collection for window, got %d", reads.Load())
	}
}

func containsSensitive(raw []byte) bool {
	return bytes.Contains(raw, []byte("192.0.2.1")) || bytes.Contains(raw, []byte("secret"))
}
