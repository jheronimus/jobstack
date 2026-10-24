package tg_test

import (
	"context"
	"errors"
	"testing"
	"time"

	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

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
