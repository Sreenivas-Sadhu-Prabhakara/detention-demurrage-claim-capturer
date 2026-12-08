package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/detention-demurrage-claim-capturer/internal/detention"
)

// a 1×1 PNG
var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

type harness struct {
	t     *testing.T
	srv   *httptest.Server
	store *Store
	clock time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "book-data.json"))
	if err != nil {
		t.Fatal(err)
	}
	ui, _ := fs.Sub(webFiles, "web")
	h := &harness{t: t, store: store, clock: time.Date(2026, 11, 3, 8, 0, 0, 0, time.FixedZone("IST", 19800))}
	handler, err := NewServer(store, ui, func() time.Time { return h.clock })
	if err != nil {
		t.Fatal(err)
	}
	h.srv = httptest.NewServer(handler)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) do(method, path string, body any, want int) []byte {
	h.t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	case string:
		reader = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, reader)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		h.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, out)
	}
	return out
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return v
}

func TestEndToEndClaim(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/business", detention.Business{Name: "Sri Durga Transport", Prefix: "sdt"}, 200)

	contract := decode[detention.Contract](t, h.do("PUT", "/api/contract", detention.Contract{
		Party: "Acme Cements", Currency: detention.INR, FreeLoadingMin: 240, FreeUnloadingMin: 240,
		UnitMinutes: 60, Slabs: []detention.Slab{{Rate: 50000}}, TaxLabel: "GST", TaxBps: 1800,
	}, 200))
	if contract.ID == "" || contract.GeofenceM != 500 {
		t.Fatalf("contract %+v", contract)
	}

	trip := decode[detention.Trip](t, h.do("PUT", "/api/trip", detention.Trip{
		ContractID: contract.ID, Vehicle: "ka01ab1234", Document: "LR 5512",
		Stops: []detention.Stop{{Kind: detention.Loading, Place: "Kurnool plant"}},
	}, 200))
	stop := trip.Stops[0].ID

	photo := decode[map[string]string](t, h.do("POST", "/api/photo", pngBytes, 200))["sha256"]
	if len(photo) != 64 {
		t.Fatalf("photo hash %q", photo)
	}
	h.do("POST", "/api/photo", "not an image", 400)
	h.do("GET", "/api/photo/"+photo, nil, 200)
	h.do("GET", "/api/photo/"+strings.Repeat("0", 64), nil, 404)
	h.do("GET", "/api/photo/..%2Fbook-data.json", nil, 404)

	h.do("POST", "/api/gate", map[string]any{"tripId": trip.ID, "stopId": stop, "which": "in", "live": true,
		"geo": map[string]float64{"lat": 15.83, "lon": 78.04, "accuracyM": 12}, "photo": photo}, 200)
	h.do("POST", "/api/gate", map[string]any{"tripId": trip.ID, "stopId": stop, "which": "out", "live": true,
		"photo": strings.Repeat("b", 64)}, 400) // never uploaded
	h.clock = h.clock.Add(7*time.Hour + 5*time.Minute)
	h.do("POST", "/api/gate", map[string]any{"tripId": trip.ID, "stopId": stop, "which": "out", "live": true,
		"geo": map[string]float64{"lat": 15.8301, "lon": 78.0401, "accuracyM": 10}, "photo": photo}, 200)

	state := decode[stateResponse](t, h.do("GET", "/api/state", nil, 200))
	if len(state.Board) != 1 || state.Board[0].Status != detention.Breach || state.Board[0].Units != 4 {
		t.Fatalf("board %+v", state.Board)
	}
	if state.Board[0].Proof.Grade != detention.Strong {
		t.Fatalf("proof %+v", state.Board[0].Proof)
	}

	q := "?contract=" + contract.ID + "&from=2026-11-01&to=2026-11-30"
	draft := decode[detention.Statement](t, h.do("GET", "/api/draft"+q, nil, 200))
	if draft.Total != 236000 {
		t.Fatalf("draft total %d", draft.Total)
	}
	page := string(h.do("GET", "/statement"+q, nil, 200))
	if !strings.Contains(page, "DRAFT") {
		t.Fatal("draft page not marked")
	}

	claim := decode[detention.Claim](t, h.do("POST", "/api/claims", map[string]string{
		"contractId": contract.ID, "from": "2026-11-01", "to": "2026-11-30"}, 200))
	if claim.ID != "SDT-2026-0001" {
		t.Fatalf("claim id %s", claim.ID)
	}
	h.do("POST", "/api/claims", map[string]string{"contractId": contract.ID, "from": "2026-11-01", "to": "2026-11-30"}, 400)

	page = string(h.do("GET", "/statement?claim="+claim.ID, nil, 200))
	for _, want := range []string{"SDT-2026-0001", "Acme Cements", "₹2,360.00", "KA01AB1234", "api/photo/" + photo, "logged live", "proof: strong"} {
		if !strings.Contains(page, want) {
			t.Errorf("statement page missing %q", want)
		}
	}
	if strings.Contains(page, "DRAFT") {
		t.Error("issued statement marked draft")
	}
	csvOut := string(h.do("GET", "/api/claim.csv?claim="+claim.ID, nil, 200))
	if !strings.Contains(csvOut, "2360.00") {
		t.Errorf("csv: %s", csvOut)
	}
	if text := string(h.do("GET", "/api/claim.txt?claim="+claim.ID, nil, 200)); !strings.Contains(text, "Total claimed ₹2,360.00") {
		t.Errorf("text: %s", text)
	}
	h.do("GET", "/statement?claim=nope", nil, 404)

	// the claimed stop is locked against edits
	trip.Stops[0].Place = "Elsewhere"
	h.do("PUT", "/api/trip", trip, 400)
	h.do("DELETE", "/api/trip?id="+trip.ID, nil, 400)

	h.do("PUT", "/api/claim", map[string]any{"id": claim.ID, "status": "part_settled", "received": 100000}, 200)
	state = decode[stateResponse](t, h.do("GET", "/api/state", nil, 200))
	if state.Summary[0].Outstanding != 136000 || state.Summary[0].Received != 100000 {
		t.Fatalf("summary %+v", state.Summary)
	}

	// everything survived on disk
	reopened, err := OpenStore(h.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	reopened.Read(func(b *detention.Book) {
		if len(b.Claims) != 1 || b.Claims[0].Received != 100000 || b.Business.Prefix != "SDT" {
			t.Fatalf("reloaded %+v", b.Claims)
		}
	})
	info, err := os.Stat(h.store.Path())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("data file mode %v %v", info.Mode(), err)
	}
}

func TestRejectedWritesLeaveBookUnchanged(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/contract", map[string]any{"party": "X", "currency": "INR", "unitMinutes": 60, "slabs": []any{}}, 400)
	h.do("PUT", "/api/contract", map[string]any{"party": "X", "currency": "INR", "surprise": 1}, 400)
	h.do("PUT", "/api/trip", detention.Trip{ContractID: "missing", Vehicle: "A", Stops: []detention.Stop{{Kind: "loading", Place: "P"}}}, 400)
	h.do("POST", "/api/gate", map[string]any{"tripId": "x", "stopId": "y", "which": "in", "live": true}, 404)
	h.do("POST", "/api/gate", map[string]any{"tripId": "x", "stopId": "y", "which": "in"}, 400)
	h.do("PUT", "/api/business", detention.Business{Prefix: "A B"}, 400)
	state := decode[stateResponse](t, h.do("GET", "/api/state", nil, 200))
	if len(state.Contracts) != 0 || len(state.Trips) != 0 {
		t.Fatalf("state changed: %+v", state)
	}
	if _, err := os.Stat(h.store.Path()); err == nil {
		t.Fatal("a rejected write created the data file")
	}
}

func TestServesInterface(t *testing.T) {
	h := newHarness(t)
	page := string(h.do("GET", "/", nil, 200))
	if !strings.Contains(page, "<title>Detention") {
		t.Fatal("index not served")
	}
	h.do("GET", "/assets/app.js", nil, 200)
}
