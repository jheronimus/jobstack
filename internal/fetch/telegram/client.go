package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"jobstack/internal/store"
)

// ChannelTarget defines a Telegram channel to monitor and its category.
type ChannelTarget struct {
	ID         int64  `json:"id"`
	AccessHash int64  `json:"access_hash"`
	Username   string `json:"username"`
	Category   string `json:"category"`
}

// ClientConfig holds MTProto user client authentication configuration.
type ClientConfig struct {
	AppID       int    `json:"app_id"`
	AppHash     string `json:"app_hash"`
	SessionPath string `json:"session_path"`
}

// Fetcher handles fetching messages from Telegram channels using MTProto.
type Fetcher struct {
	cfg ClientConfig
}

// NewFetcher creates a new Telegram channel fetcher.
func NewFetcher(cfg ClientConfig) *Fetcher {
	return &Fetcher{cfg: cfg}
}

// FetchChannelMessages connects via MTProto, retrieves new messages for a channel, and returns parsed inputs.
func (f *Fetcher) FetchChannelMessages(ctx context.Context, target ChannelTarget, sinceMsgID int64, limit int) ([]MessageInput, error) {
	if limit <= 0 {
		limit = 100
	}

	var results []MessageInput

	var storage session.Storage
	if strings.HasSuffix(f.cfg.SessionPath, ".session") {
		sessData, err := LoadTelethonSession(ctx, f.cfg.SessionPath)
		if err != nil {
			return nil, fmt.Errorf("load telethon session: %w", err)
		}
		memStorage := &session.StorageMemory{}
		loader := &session.Loader{Storage: memStorage}
		if err := loader.Save(ctx, sessData); err != nil {
			return nil, fmt.Errorf("store session in memory: %w", err)
		}
		storage = memStorage
	} else {
		storage = &session.FileStorage{Path: f.cfg.SessionPath}
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	err := client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		var inputPeer tg.InputPeerClass
		if target.AccessHash != 0 && target.ID != 0 {
			inputPeer = &tg.InputPeerChannel{
				ChannelID:  target.ID,
				AccessHash: target.AccessHash,
			}
		} else if target.Username != "" {
			resolved, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: target.Username})
			if err != nil {
				return fmt.Errorf("resolve username %q: %w", target.Username, err)
			}
			if len(resolved.Chats) == 0 {
				return fmt.Errorf("no chat found for username %q", target.Username)
			}
			channel, ok := resolved.Chats[0].(*tg.Channel)
			if !ok {
				return fmt.Errorf("peer %q is not a channel", target.Username)
			}
			inputPeer = &tg.InputPeerChannel{
				ChannelID:  channel.ID,
				AccessHash: channel.AccessHash,
			}
		} else {
			return fmt.Errorf("invalid channel target: must specify ID+AccessHash or Username")
		}

		history, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer:      inputPeer,
			MinID:     int(sinceMsgID),
			Limit:     limit,
			OffsetID:  0,
			AddOffset: 0,
		})
		if err != nil {
			return fmt.Errorf("get channel history: %w", err)
		}

		var messagesSlice []tg.MessageClass
		switch h := history.(type) {
		case *tg.MessagesChannelMessages:
			messagesSlice = h.Messages
		case *tg.MessagesMessages:
			messagesSlice = h.Messages
		case *tg.MessagesMessagesSlice:
			messagesSlice = h.Messages
		}

		for _, m := range messagesSlice {
			msg, ok := m.(*tg.Message)
			if !ok {
				continue
			}

			results = append(results, MessageInput{
				ChannelID:       target.ID,
				ChannelUsername: target.Username,
				Category:        target.Category,
				MessageID:       int64(msg.ID),
				Text:            msg.Message,
				Date:            time.Unix(int64(msg.Date), 0).UTC(),
				Views:           msg.Views,
				Forwards:        msg.Forwards,
			})
		}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("mtproto client run: %w", err)
	}

	return results, nil
}

// FetchAndStoreChannel fetches new messages since the last saved checkpoint and stores them in the database.
func (f *Fetcher) FetchAndStoreChannel(ctx context.Context, st *store.Store, target ChannelTarget, limit int) (int, error) {
	sinceMsgID, err := st.GetLatestMessageID(ctx, target.ID)
	if err != nil {
		return 0, fmt.Errorf("get latest message id for channel %d: %w", target.ID, err)
	}

	messages, err := f.FetchChannelMessages(ctx, target, sinceMsgID, limit)
	if err != nil {
		return 0, fmt.Errorf("fetch channel messages: %w", err)
	}

	return IngestMessages(ctx, st, messages)
}
