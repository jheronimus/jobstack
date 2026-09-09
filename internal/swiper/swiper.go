// Package swiper serves normalized jobs as swipeable cards and records the
// human verdicts (match / no-match / bug) that refine LLM ranking and
// source pruning. It is the domain layer behind the /swiper WebUI.
package swiper

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jobstack/internal/db"
)

// Location is the fixed GMT+3 timezone used for the "today" deck window.
var Location = time.FixedZone("GMT+3", 3*60*60)

// ErrEmptyNote is returned when a bug report is submitted without a note.
var ErrEmptyNote = errors.New("bug note is required")

// Action identifiers for Undo.
const (
	ActionVerdict = "verdict"
	ActionBug     = "bug"
)

// Store is the persistence interface swiper depends on.
type Store interface {
	GetServableJobs(ctx context.Context, since time.Time, limit int) ([]db.CandidateJob, error)
	CountServableJobs(ctx context.Context, since time.Time) (int, error)
	AddVerdict(ctx context.Context, verdict db.LeaderboardVerdict) error
	DeleteVerdict(ctx context.Context, adsID string) error
	ReportBug(ctx context.Context, bug db.BugReport) error
	DeleteBug(ctx context.Context, adsID string) error
}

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

// Deck is a snapshot of cards served to the client plus how many fresh jobs
// remain available for later refills.
type Deck struct {
	Cards          []Card `json:"cards"`
	RemainingToday int    `json:"remaining_today"`
}

// Swiper is the job-match card domain service.
type Swiper struct {
	st  Store
	now func() time.Time
}

// New creates a Swiper backed by the given store. If now is nil, time.Now is used.
func New(st Store, now func() time.Time) *Swiper {
	if now == nil {
		now = time.Now
	}
	return &Swiper{st: st, now: now}
}

// Deck builds a snapshot of the current servable cards, freshest first,
// limited to limit cards, excluding anything already in the leaderboard or bugs.
func (s *Swiper) Deck(ctx context.Context, limit int) (Deck, error) {
	since := startOfToday(s.now().In(Location))
	candidates, err := s.st.GetServableJobs(ctx, since, limit)
	if err != nil {
		return Deck{}, fmt.Errorf("load servable jobs: %w", err)
	}
	remaining, err := s.st.CountServableJobs(ctx, since)
	if err != nil {
		return Deck{}, fmt.Errorf("count servable jobs: %w", err)
	}

	cards := make([]Card, 0, len(candidates))
	for _, c := range candidates {
		cards = append(cards, toCard(c))
	}
	if remaining > len(cards) {
		remaining = remaining - len(cards)
	} else {
		remaining = 0
	}
	return Deck{Cards: cards, RemainingToday: remaining}, nil
}

// Swipe records a user verdict (match or no-match) for an ad.
func (s *Swiper) Swipe(ctx context.Context, adsID string, match bool) error {
	if strings.TrimSpace(adsID) == "" {
		return fmt.Errorf("ads_id is required")
	}
	return s.st.AddVerdict(ctx, db.LeaderboardVerdict{
		AdsID:      adsID,
		Verdict:    match,
		ReviewedAt: s.now().UTC(),
	})
}

// ReportBug records a normalization bug note for an ad. The note is required.
func (s *Swiper) ReportBug(ctx context.Context, adsID, note string) error {
	if strings.TrimSpace(adsID) == "" {
		return fmt.Errorf("ads_id is required")
	}
	if strings.TrimSpace(note) == "" {
		return ErrEmptyNote
	}
	return s.st.ReportBug(ctx, db.BugReport{
		AdsID:   adsID,
		Note:    strings.TrimSpace(note),
		FiledAt: s.now().UTC(),
	})
}

// Undo reverts the latest swiper action for an ad: it removes the recorded
// verdict or bug note so the ad becomes servable again.
func (s *Swiper) Undo(ctx context.Context, adsID, action string) error {
	if strings.TrimSpace(adsID) == "" {
		return fmt.Errorf("ads_id is required")
	}
	switch action {
	case ActionVerdict:
		return s.st.DeleteVerdict(ctx, adsID)
	case ActionBug:
		return s.st.DeleteBug(ctx, adsID)
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}

func startOfToday(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).UTC()
}

func toCard(c db.CandidateJob) Card {
	return Card{
		AdsID:       c.AdsID,
		Title:       c.Title,
		Employer:    c.Employer,
		Location:    c.Location,
		WorkMode:    c.WorkMode,
		Salary:      c.Salary,
		Body:        c.Body,
		URL:         c.PrimaryURL(),
		RetrievedAt: c.ProcessedAt,
	}
}
