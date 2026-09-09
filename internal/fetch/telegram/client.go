package telegram

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"jobstack/internal/db"
)

// DefaultAppID and DefaultAppHash provide standard Telegram Desktop application credentials
// when not explicitly specified via environment or settings.
const (
	DefaultAppID   = 2040
	DefaultAppHash = "b18441a1ff607e10a989891a5462e627"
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
	if cfg.AppID == 0 {
		cfg.AppID = DefaultAppID
	}
	if cfg.AppHash == "" {
		cfg.AppHash = DefaultAppHash
	}
	return &Fetcher{cfg: cfg}
}


// FetchChannelMessages connects via MTProto, retrieves new messages for a channel, and returns parsed inputs.
func (f *Fetcher) FetchChannelMessages(ctx context.Context, target ChannelTarget, sinceMsgID int64, limit int) ([]MessageInput, error) {
	if limit <= 0 {
		limit = 100
	}

	var results []MessageInput

	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	err = client.Run(ctx, func(ctx context.Context) error {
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
				Text:            ExtractMessageText(msg),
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
func (f *Fetcher) FetchAndStoreChannel(ctx context.Context, st *db.Store, target ChannelTarget, limit int) (int, error) {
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

// FetchAllFolders connects via MTProto, discovers all folders from user account, and fetches new messages from all channels in those folders.
func (f *Fetcher) FetchAllFolders(ctx context.Context, st *db.Store, limitPerChannel int) (int, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return 0, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	totalSaved := 0

	err = client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		filtersRes, err := api.MessagesGetDialogFilters(ctx)
		if err != nil {
			return fmt.Errorf("get dialog filters: %w", err)
		}

		seenInBatch := make(map[int64]bool)

		for _, filterClass := range filtersRes.Filters {
			var (
				folderTitle  string
				includePeers []tg.InputPeerClass
			)

			switch df := filterClass.(type) {
			case *tg.DialogFilter:
				folderTitle = df.Title.Text
				includePeers = append(includePeers, df.IncludePeers...)
				includePeers = append(includePeers, df.PinnedPeers...)
			case *tg.DialogFilterChatlist:
				folderTitle = df.Title.Text
				includePeers = append(includePeers, df.IncludePeers...)
				includePeers = append(includePeers, df.PinnedPeers...)
			}

			if folderTitle == "" || len(includePeers) == 0 {
				continue
			}

			for _, p := range includePeers {
				var (
					channelID int64
					inputPeer tg.InputPeerClass
				)
				switch peer := p.(type) {
				case *tg.InputPeerChannel:
					channelID = peer.ChannelID
					inputPeer = peer
				case *tg.InputPeerChannelFromMessage:
					channelID = peer.ChannelID
					inputPeer = peer
				}

				if channelID == 0 || seenInBatch[channelID] {
					continue
				}
				seenInBatch[channelID] = true

				sinceMsgID, _ := st.GetLatestMessageID(ctx, channelID)

				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(200 * time.Millisecond):
				}

				var (
					history tg.MessagesMessagesClass
					fetchErr error
				)
				for attempt := 0; attempt < 3; attempt++ {
					history, fetchErr = api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
						Peer:      inputPeer,
						MinID:     int(sinceMsgID),
						Limit:     limitPerChannel,
						OffsetID:  0,
						AddOffset: 0,
					})
					if fetchErr == nil {
						break
					}
					if waited, waitErr := tgerr.FloodWait(ctx, fetchErr); waited {
						slog.Info("telegram flood wait applied, retrying", "channel_id", channelID, "attempt", attempt+1)
						continue
					} else if waitErr != nil {
						slog.Warn("telegram flood wait error", "error", waitErr)
						break
					}
					slog.Warn("get channel history failed", "channel_id", channelID, "error", fetchErr)
					break
				}
				if fetchErr != nil {
					continue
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

				var batch []MessageInput
				for _, m := range messagesSlice {
					msg, ok := m.(*tg.Message)
					if !ok {
						continue
					}
					batch = append(batch, MessageInput{
						ChannelID: channelID,
						Category:  folderTitle,
						MessageID: int64(msg.ID),
						Text:      ExtractMessageText(msg),
						Date:      time.Unix(int64(msg.Date), 0).UTC(),
						Views:     msg.Views,
						Forwards:  msg.Forwards,
					})
				}

				if len(batch) > 0 {
					saved, err := IngestMessages(ctx, st, batch)
					if err == nil {
						totalSaved += saved
					}
				}
			}
		}

		return nil
	})

	if err != nil {
		return totalSaved, fmt.Errorf("fetch all folders: %w", err)
	}

	return totalSaved, nil
}

func (f *Fetcher) buildSessionStorage(ctx context.Context) (session.Storage, error) {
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
		return memStorage, nil
	}
	return &session.FileStorage{Path: f.cfg.SessionPath}, nil
}

// ExtractMessageText extracts the message text and appends any external URLs
// contained in text URL entities (e.g. [hyperlinks](https://...)) so they are not lost.
func ExtractMessageText(msg *tg.Message) string {
	text := msg.Message
	for _, ent := range msg.Entities {
		if textURL, ok := ent.(*tg.MessageEntityTextURL); ok && textURL.URL != "" {
			if !strings.Contains(text, textURL.URL) {
				text += "\n" + textURL.URL
			}
		}
	}
	return text
}

