package tg_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"jobstack/internal/db"
	"jobstack/internal/tg"
)

func TestPlanFloodWait(t *testing.T) {
	tests := []struct {
		name string
		wait time.Duration
		want tg.FloodWaitAction
	}{
		{"zero waits retry", 0, tg.FloodWaitRetry},
		{"budget waits retry", tg.FloodWaitBudget, tg.FloodWaitRetry},
		{"beyond budget aborts", tg.FloodWaitBudget + time.Second, tg.FloodWaitAbort},
		{"half-hour waits abort", 30 * time.Minute, tg.FloodWaitAbort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tg.PlanFloodWait(tt.wait); got != tt.want {
				t.Fatalf("PlanFloodWait(%s) = %v, want %v", tt.wait, got, tt.want)
			}
		})
	}
}

func TestFetchHistorySuccess(t *testing.T) {
	calls := 0
	history, err := tg.FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return &gotd.MessagesMessages{}, nil
	})
	if err != nil {
		t.Fatalf("FetchHistory: %v", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1", calls)
	}
	if history == nil {
		t.Fatal("history is nil")
	}
}

func TestFetchHistoryRetriesAfterFloodWait(t *testing.T) {
	calls := 0
	history, err := tg.FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		if calls == 1 {
			return nil, tgerr.New(420, "FLOOD_WAIT_0")
		}
		return &gotd.MessagesMessages{}, nil
	})
	if err != nil {
		t.Fatalf("FetchHistory: %v", err)
	}
	if calls != 2 {
		t.Fatalf("invoke calls = %d, want 2 (flood-wait retry)", calls)
	}
	if history == nil {
		t.Fatal("history is nil")
	}
}

func TestFetchHistoryAbortsOnLongFloodWait(t *testing.T) {
	calls := 0
	start := time.Now()
	_, err := tg.FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return nil, tgerr.New(420, "FLOOD_WAIT_3600")
	})
	elapsed := time.Since(start)
	if !errors.Is(err, tg.ErrFloodWaitExceeded) {
		t.Fatalf("FetchHistory error = %v, want ErrFloodWaitExceeded", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1 (no retry after abort)", calls)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("abort took %s, want immediate return without sleeping", elapsed)
	}
}

func TestFetchHistoryBoundsBlackHoledRequest(t *testing.T) {
	start := time.Now()
	_, err := tg.FetchHistory(context.Background(), 50*time.Millisecond, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("FetchHistory error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("black-holed request took %s, want it bounded by the RPC timeout", elapsed)
	}
}

func TestFetchHistoryFloodWaitSleepHonorsParentCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := tg.FetchHistory(ctx, 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return nil, tgerr.New(420, "FLOOD_WAIT_60")
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FetchHistory error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1 (retry never reached)", calls)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("canceled flood wait took %s, want immediate return", elapsed)
	}
}

func TestFetchHistoryPassesRPCTimeoutToInvoke(t *testing.T) {
	var gotDeadline bool
	_, _ = tg.FetchHistory(context.Background(), 120*time.Millisecond, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		_, gotDeadline = ctx.Deadline()
		return nil, errors.New("stop")
	})
	if !gotDeadline {
		t.Fatal("invoke received a context without deadline")
	}
}

// db.Store must satisfy the incremental fetch watermark contract.
var _ tg.Watermarks = (*db.Store)(nil)

func TestPostsFromMessages_WatermarkFiltering(t *testing.T) {
	msgs := []gotd.MessageClass{
		&gotd.Message{ID: 98, Message: "old pinned post"}, // at-or-below watermark: dropped
		&gotd.MessageService{ID: 99},                      // not a message: ignored
		&gotd.Message{ID: 100, Message: "   "},            // empty text: dropped but advances max
		&gotd.Message{ID: 101, Message: "Product Lead, remote"},
		&gotd.Message{
			ID:      102,
			Message: "vacancy digest",
			Entities: []gotd.MessageEntityClass{
				&gotd.MessageEntityTextURL{Length: 6, URL: "https://example.com/jobs"},
			},
		},
	}

	posts, maxID := tg.PostsFromMessages(777, msgs, 98)
	if maxID != 102 {
		t.Fatalf("maxID = %d, want 102 (must advance past empty-text messages)", maxID)
	}
	if len(posts) != 2 {
		t.Fatalf("posts = %d, want 2", len(posts))
	}
	if posts[0].ID != "tg:777:101" || posts[0].MessageID != 101 {
		t.Fatalf("first post = %+v, want message 101", posts[0])
	}
	if posts[0].Category != "telegram" || posts[0].ChannelID != 777 {
		t.Fatalf("post metadata wrong: %+v", posts[0])
	}
	if !strings.Contains(posts[1].Text, "https://example.com/jobs") {
		t.Fatalf("text URL entity not appended: %q", posts[1].Text)
	}
}

func TestPostsFromMessagesWithChannel_GeneratesPublicLinks(t *testing.T) {
	msgs := []gotd.MessageClass{
		&gotd.Message{ID: 201, Message: "Senior Marketing Manager"},
	}

	posts, maxID := tg.PostsFromMessagesWithChannel(888, "normrabota", msgs, 200)
	if maxID != 201 {
		t.Fatalf("maxID = %d, want 201", maxID)
	}
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(posts))
	}
	if posts[0].URL != "https://t.me/normrabota/201" {
		t.Fatalf("expected public URL 'https://t.me/normrabota/201', got %q", posts[0].URL)
	}
	if posts[0].Channel != "normrabota" {
		t.Fatalf("expected channel 'normrabota', got %q", posts[0].Channel)
	}
}

func TestPostsFromMessages_AllOldOrEmpty(t *testing.T) {
	msgs := []gotd.MessageClass{
		&gotd.Message{ID: 50, Message: "old"},
		&gotd.Message{ID: 51, Message: ""},
	}
	posts, maxID := tg.PostsFromMessages(1, msgs, 50)
	if len(posts) != 0 {
		t.Fatalf("posts = %d, want 0", len(posts))
	}
	if maxID != 51 {
		t.Fatalf("maxID = %d, want 51", maxID)
	}
}

func TestPostsFromMessages_EmptyInputKeepsWatermark(t *testing.T) {
	posts, maxID := tg.PostsFromMessages(1, nil, 500)
	if len(posts) != 0 || maxID != 500 {
		t.Fatalf("posts=%d maxID=%d, want 0/500 (watermark must not regress)", len(posts), maxID)
	}
}

func TestJitterPaceStaysInBounds(t *testing.T) {
	for i := 0; i < 200; i++ {
		d := tg.JitterPace()
		if d < time.Second || d >= 3*time.Second {
			t.Fatalf("jitter pace %s outside [1s, 3s)", d)
		}
	}
}

func TestCommitEligibleChannels(t *testing.T) {
	fetched := map[int64]int{1: 3, 2: 5, 3: 0, 4: 2}
	// Channel 2 missed two posts (interrupted mid-run); channel 4 had a
	// processing failure on one post. Neither may advance its watermark.
	processed := map[int64]int{1: 3, 2: 3, 3: 0, 4: 1}

	eligible := tg.CommitEligibleChannels(fetched, processed)
	if len(eligible) != 2 || eligible[0] != 1 || eligible[1] != 3 {
		t.Fatalf("eligible = %v, want [1 3]", eligible)
	}
}

func TestCommitEligibleChannels_EmptyRun(t *testing.T) {
	if got := tg.CommitEligibleChannels(nil, nil); len(got) != 0 {
		t.Fatalf("eligible = %v, want empty", got)
	}
}
