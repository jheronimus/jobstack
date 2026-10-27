package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/model"
)

// swiperDeckLimit is the number of cards served per deck snapshot.
const swiperDeckLimit = 10

// Card is one normalized job rendered for the user to swipe.
type Card struct {
	AdsID       string    `json:"ads_id"`
	Title       string    `json:"title"`
	Employer    string    `json:"employer"`
	Location    string    `json:"location,omitempty"`
	WorkMode    string    `json:"work_mode,omitempty"`
	Salary      string    `json:"salary,omitempty"`
	Body        string    `json:"body"`
	URL         string    `json:"url,omitempty"`
	RetrievedAt time.Time `json:"retrieved_at"`
}

type deckResponse struct {
	Cards          []Card `json:"cards"`
	RemainingToday int    `json:"remaining_today"`
}

type verdictRequest struct {
	AdsID   string `json:"ads_id"`
	Verdict bool   `json:"verdict"`
}

type bugRequest struct {
	AdsID string `json:"ads_id"`
	Note  string `json:"note"`
}

type undoRequest struct {
	AdsID  string `json:"ads_id"`
	Action string `json:"action"`
}

func (s *Server) handleSwiper(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/swiper" {
		http.Redirect(w, r, "/swiper/", http.StatusPermanentRedirect)
		return
	}
	if r.URL.Path != "/swiper/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "swiper.html", nil); err != nil {
		slog.Error("failed to execute swiper template", "error", err)
		http.Error(w, "Template Error", http.StatusInternalServerError)
	}
}

func (s *Server) handleSwiperDeck(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(AppLocation)
	since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UTC()

	candidates, err := s.st.GetServableJobs(r.Context(), since, swiperDeckLimit)
	if err != nil {
		slog.Error("swiper deck error", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to load cards")
		return
	}
	remaining, err := s.st.CountServableJobs(r.Context(), since)
	if err != nil {
		slog.Error("swiper count error", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to load cards")
		return
	}

	cards := make([]Card, 0, len(candidates))
	for _, c := range candidates {
		cards = append(cards, Card{
			AdsID:       c.AdsID,
			Title:       c.Title,
			Employer:    c.Employer,
			Location:    c.Location,
			WorkMode:    c.WorkMode,
			Salary:      c.Salary,
			Body:        c.Body,
			URL:         c.PrimaryURL(),
			RetrievedAt: c.ProcessedAt,
		})
	}

	remToday := 0
	if remaining > len(cards) {
		remToday = remaining - len(cards)
	}

	writeJSON(w, http.StatusOK, deckResponse{
		Cards:          cards,
		RemainingToday: remToday,
	})
}

func (s *Server) handleSwiperVerdict(w http.ResponseWriter, r *http.Request) {
	var req verdictRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	adsID := strings.TrimSpace(req.AdsID)
	if adsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}

	if err := s.st.AddVerdict(r.Context(), model.LeaderboardVerdict{
		AdsID:      adsID,
		Verdict:    req.Verdict,
		ReviewedAt: time.Now().UTC(),
	}); err != nil {
		slog.Error("swiper verdict error", "ads_id", adsID, "error", err)
		writeJSONError(w, http.StatusBadRequest, "failed to record verdict")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSwiperBug(w http.ResponseWriter, r *http.Request) {
	var req bugRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	adsID := strings.TrimSpace(req.AdsID)
	if adsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}
	note := strings.TrimSpace(req.Note)
	if note == "" {
		writeJSONError(w, http.StatusBadRequest, "note is required")
		return
	}

	if err := s.st.ReportBug(r.Context(), model.BugReport{
		AdsID:   adsID,
		Note:    note,
		FiledAt: time.Now().UTC(),
	}); err != nil {
		slog.Error("swiper bug error", "ads_id", adsID, "error", err)
		writeJSONError(w, http.StatusBadRequest, "failed to report bug")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSwiperUndo(w http.ResponseWriter, r *http.Request) {
	var req undoRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	adsID := strings.TrimSpace(req.AdsID)
	if adsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}
	if req.Action != "verdict" && req.Action != "bug" {
		writeJSONError(w, http.StatusBadRequest, "action must be 'verdict' or 'bug'")
		return
	}

	var err error
	switch req.Action {
	case "verdict":
		err = s.st.DeleteVerdict(r.Context(), adsID)
	case "bug":
		err = s.st.DeleteBug(r.Context(), adsID)
	}
	if err != nil {
		slog.Error("swiper undo error", "ads_id", adsID, "action", req.Action, "error", err)
		writeJSONError(w, http.StatusBadRequest, "failed to undo")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSONError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Error("write JSON response", "error", err)
	}
}
