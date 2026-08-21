package telegram_test

import (
	"testing"

	"github.com/gotd/td/tg"
	"jobstack/internal/fetch/telegram"
)

func TestChannelsFromChats(t *testing.T) {
	chats := []tg.ChatClass{
		&tg.Channel{
			ID:         300,
			AccessHash: 3333,
			Title:      "Зэпэшки",
			Username:   "zepeshki",
			Broadcast:  true,
		},
		&tg.Channel{
			ID:         100,
			AccessHash: 1111,
			Title:      "Айтишники 2ГИС",
			Usernames: []tg.Username{
				{Username: "gis_it"},
			},
			Broadcast: true,
		},
		&tg.Channel{
			ID:        200,
			Title:     "Dev Chat",
			Megagroup: true,
			Min:       true,
		},
		&tg.Chat{
			ID:    400,
			Title: "Plain group",
		},
		&tg.ChatForbidden{
			ID:    500,
			Title: "Forbidden",
		},
	}

	got := telegram.ChannelsFromChats(chats)
	if len(got) != 3 {
		t.Fatalf("expected 3 channels, got %d: %+v", len(got), got)
	}

	if got[0].ID != 200 || got[0].Title != "Dev Chat" {
		t.Errorf("unexpected first channel: %+v", got[0])
	}
	if got[1].ID != 100 || got[1].Username != "gis_it" {
		t.Errorf("unexpected second channel: %+v", got[1])
	}
	if !got[2].Broadcast {
		t.Errorf("expected broadcast flag for %q", got[2].Title)
	}
	if got[0].Broadcast {
		t.Errorf("megagroup must not be broadcast")
	}
	if got[0].AccessHash != 0 {
		t.Errorf("min channel access hash should be zero, got %d", got[0].AccessHash)
	}

	sorted := true
	for i := 1; i < len(got); i++ {
		if got[i-1].Title > got[i].Title {
			sorted = false
		}
	}
	if !sorted {
		t.Error("channels are not sorted by title")
	}
}

func TestChannelsFromChatsEmpty(t *testing.T) {
	got := telegram.ChannelsFromChats(nil)
	if len(got) != 0 {
		t.Fatalf("expected empty result, got %+v", got)
	}
}
