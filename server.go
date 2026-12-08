package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/detention-demurrage-claim-capturer/internal/detention"
)

const (
	maxBodyBytes  = 1 << 20  // 1 MiB: every JSON request is small
	maxPhotoBytes = 12 << 20 // 12 MiB: a full-size phone camera JPEG
)

// Server wires the local web interface and the JSON API over one Store. The
// interface is served from the binary and talks to /api on the same origin;
// nothing goes anywhere else.
type Server struct {
	store     *Store
	ui        fs.FS
	mux       *http.ServeMux
	now       func() time.Time
	statement *template.Template
}

// NewServer builds the router. now is the clock live gate logs are stamped
// with; tests pass a fixed one.
func NewServer(store *Store, ui fs.FS, now func() time.Time) (*Server, error) {
	tmpl, err := template.New("statement").Funcs(template.FuncMap{
		"money": func(m detention.Money, c detention.Currency) string { return m.Format(c) },
		"when": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.Format("02 Jan 2006 15:04 -07:00")
		},
		"hm": detention.HoursMinutes,
		"geo": func(p *detention.Point) string {
			if p == nil {
				return "no position"
			}
			return fmt.Sprintf("%.5f, %.5f ±%.0f m", p.Lat, p.Lon, p.AccuracyM)
		},
		"short": func(h string) string {
			if len(h) > 12 {
				return h[:12]
			}
			return h
		},
		"calendar": func(b detention.Basis) bool { return b == detention.CalendarDay },
		"inc":      func(i int) int { return i + 1 },
		"same":     func(a, b time.Time) bool { return a.Equal(b) },
		"gate": func(name string, e detention.Evidence) map[string]any {
			return map[string]any{"Name": name, "E": e}
		},
	}).Parse(statementTemplate)
	if err != nil {
		return nil, fmt.Errorf("statement template: %w", err)
	}
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), now: now, statement: tmpl}
	s.routes()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))
	s.mux.HandleFunc("GET /statement", s.handleStatementPage)

	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("PUT /api/business", s.handlePutBusiness)
	s.mux.HandleFunc("PUT /api/contract", s.handlePutContract)
	s.mux.HandleFunc("DELETE /api/contract", s.handleDeleteContract)
	s.mux.HandleFunc("PUT /api/trip", s.handlePutTrip)
	s.mux.HandleFunc("DELETE /api/trip", s.handleDeleteTrip)
	s.mux.HandleFunc("POST /api/gate", s.handleGate)
	s.mux.HandleFunc("POST /api/photo", s.handlePostPhoto)
	s.mux.HandleFunc("GET /api/photo/{hash}", s.handleGetPhoto)
	s.mux.HandleFunc("GET /api/draft", s.handleDraft)
	s.mux.HandleFunc("POST /api/claims", s.handleIssue)
	s.mux.HandleFunc("PUT /api/claim", s.handleUpdateClaim)
	s.mux.HandleFunc("GET /api/claim.csv", s.handleClaimCSV)
	s.mux.HandleFunc("GET /api/claim.txt", s.handleClaimText)
}

// ---------- reads ----------

type stateResponse struct {
	Now       time.Time            `json:"now"`
	DataFile  string               `json:"dataFile"`
	PhotoDir  string               `json:"photoDir"`
	Business  detention.Business   `json:"business"`
	Contracts []detention.Contract `json:"contracts"`
	Trips     []detention.Trip     `json:"trips"`
	Board     []detention.Result   `json:"board"`
	Claims    []detention.Claim    `json:"claims"`
	Summary   []detention.Summary  `json:"summary"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	out := stateResponse{Now: now, DataFile: s.store.Path(), PhotoDir: s.store.PhotoDir()}
	s.store.Read(func(b *detention.Book) {
		out.Business = b.Business
		out.Contracts = append([]detention.Contract{}, b.Contracts...)
		out.Trips = append([]detention.Trip{}, b.Trips...)
		out.Claims = append([]detention.Claim{}, b.Claims...)
		out.Board = b.Board(now)
		out.Summary = b.Summarise(now)
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDraft(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var st detention.Statement
	var err error
	s.store.Read(func(b *detention.Book) {
		st, err = b.Draft(q.Get("contract"), q.Get("from"), q.Get("to"), s.now())
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// ---------- writes ----------

func (s *Server) handlePutBusiness(w http.ResponseWriter, r *http.Request) {
	var in detention.Business
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Prefix = strings.ToUpper(strings.TrimSpace(in.Prefix))
	if len(in.Prefix) > 8 || strings.ContainsAny(in.Prefix, " /\\") {
		writeError(w, http.StatusBadRequest, errors.New("the claim number prefix must be short, with no spaces or slashes"))
		return
	}
	if err := s.store.Write(func(b *detention.Book) error { b.Business = in; return nil }); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) handlePutContract(w http.ResponseWriter, r *http.Request) {
	var in detention.Contract
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out detention.Contract
	err := s.store.Write(func(b *detention.Book) error {
		var err error
		out, err = b.PutContract(in)
		return err
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteContract(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Write(func(b *detention.Book) error { return b.DeleteContract(id) }); err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) handlePutTrip(w http.ResponseWriter, r *http.Request) {
	var in detention.Trip
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out detention.Trip
	err := s.store.Write(func(b *detention.Book) error {
		var err error
		out, err = b.PutTrip(in)
		return err
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteTrip(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Write(func(b *detention.Book) error { return b.DeleteTrip(id) }); err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

type gateRequest struct {
	TripID string           `json:"tripId"`
	StopID string           `json:"stopId"`
	Which  string           `json:"which"`
	Live   bool             `json:"live"`
	At     time.Time        `json:"at"`
	Geo    *detention.Point `json:"geo"`
	Photo  string           `json:"photo"`
	Note   string           `json:"note"`
}

func (s *Server) handleGate(w http.ResponseWriter, r *http.Request) {
	var in gateRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !in.Live && in.At.IsZero() {
		writeError(w, http.StatusBadRequest, errors.New("a typed-in gate log needs the time"))
		return
	}
	if in.Photo != "" {
		if _, ok := s.store.PhotoPath(in.Photo); !ok {
			writeError(w, http.StatusBadRequest, errors.New("that photo was not uploaded to this tool"))
			return
		}
	}
	evidence := detention.Evidence{At: in.At, Live: in.Live, Geo: in.Geo, Photo: in.Photo, Note: strings.TrimSpace(in.Note)}
	var out detention.Trip
	err := s.store.Write(func(b *detention.Book) error {
		var err error
		out, err = b.Gate(in.TripID, in.StopID, in.Which, evidence, s.now())
		return err
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePostPhoto(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPhotoBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("could not read the photo: %w", err))
		return
	}
	if len(raw) > maxPhotoBytes {
		writeError(w, http.StatusRequestEntityTooLarge, errors.New("the photo is larger than 12 MB"))
		return
	}
	hash, err := s.store.SavePhoto(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sha256": hash})
}

func (s *Server) handleGetPhoto(w http.ResponseWriter, r *http.Request) {
	path, ok := s.store.PhotoPath(r.PathValue("hash"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeFile(w, r, path)
}

type issueRequest struct {
	ContractID string `json:"contractId"`
	From       string `json:"from"`
	To         string `json:"to"`
}

func (s *Server) handleIssue(w http.ResponseWriter, r *http.Request) {
	var in issueRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out detention.Claim
	err := s.store.Write(func(b *detention.Book) error {
		var err error
		out, err = b.Issue(in.ContractID, in.From, in.To, s.now())
		return err
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type claimUpdate struct {
	ID       string                `json:"id"`
	Status   detention.ClaimStatus `json:"status"`
	Received detention.Money       `json:"received"`
	Note     string                `json:"note"`
}

func (s *Server) handleUpdateClaim(w http.ResponseWriter, r *http.Request) {
	var in claimUpdate
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out detention.Claim
	err := s.store.Write(func(b *detention.Book) error {
		var err error
		out, err = b.UpdateClaim(in.ID, in.Status, in.Received, in.Note)
		return err
	})
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- the statement ----------

// findStatement returns an issued claim's frozen statement, or a draft for a
// contract and period, marked as such.
func (s *Server) findStatement(r *http.Request) (detention.Statement, bool, error) {
	q := r.URL.Query()
	var st detention.Statement
	var err error
	found := true
	s.store.Read(func(b *detention.Book) {
		if id := q.Get("claim"); id != "" {
			var c detention.Claim
			c, found = b.Claim(id)
			st = c.Statement
			return
		}
		st, err = b.Draft(q.Get("contract"), q.Get("from"), q.Get("to"), s.now())
	})
	if !found {
		err = detention.ErrNotFound
	}
	return st, st.Number == "", err
}

func (s *Server) handleStatementPage(w http.ResponseWriter, r *http.Request) {
	st, draft, err := s.findStatement(r)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.statement.Execute(w, map[string]any{"S": st, "Draft": draft, "Cur": st.Contract.Currency}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleClaimCSV(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.findStatement(r)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	name := st.Number
	if name == "" {
		name = "draft"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "detention-claim-"+name+".csv"))
	_ = st.WriteCSV(w)
}

func (s *Server) handleClaimText(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.findStatement(r)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, st.Text())
}

// ---------- plumbing ----------

func statusFor(err error) int {
	if errors.Is(err, detention.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
