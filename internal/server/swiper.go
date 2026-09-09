package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"jobstack/internal/swiper"
)

// swiperDeckLimit is the number of cards served per deck snapshot.
const swiperDeckLimit = 10

type deckResponse struct {
	Cards          []swiper.Card `json:"cards"`
	RemainingToday int           `json:"remaining_today"`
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
	sw := swiper.New(s.st, nil)
	deck, err := sw.Deck(r.Context(), swiperDeckLimit)
	if err != nil {
		slog.Error("swiper deck error", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to load cards")
		return
	}
	writeJSON(w, http.StatusOK, deckResponse{
		Cards:          deck.Cards,
		RemainingToday: deck.RemainingToday,
	})
}

func (s *Server) handleSwiperVerdict(w http.ResponseWriter, r *http.Request) {
	var req verdictRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.AdsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}

	sw := swiper.New(s.st, nil)
	if err := sw.Swipe(r.Context(), req.AdsID, req.Verdict); err != nil {
		slog.Error("swiper verdict error", "ads_id", req.AdsID, "error", err)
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
	if req.AdsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}

	sw := swiper.New(s.st, nil)
	if err := sw.ReportBug(r.Context(), req.AdsID, req.Note); err != nil {
		if errors.Is(err, swiper.ErrEmptyNote) {
			writeJSONError(w, http.StatusBadRequest, "note is required")
			return
		}
		slog.Error("swiper bug error", "ads_id", req.AdsID, "error", err)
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
	if req.AdsID == "" {
		writeJSONError(w, http.StatusBadRequest, "ads_id is required")
		return
	}
	if req.Action != swiper.ActionVerdict && req.Action != swiper.ActionBug {
		writeJSONError(w, http.StatusBadRequest, "action must be 'verdict' or 'bug'")
		return
	}

	sw := swiper.New(s.st, nil)
	if err := sw.Undo(r.Context(), req.AdsID, req.Action); err != nil {
		slog.Error("swiper undo error", "ads_id", req.AdsID, "action", req.Action, "error", err)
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
