package telegram

import (
	"context"
	"fmt"
	"sort"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// ChannelInfo describes a Telegram channel or supergroup discovered in the account's dialogs.
type ChannelInfo struct {
	ID         int64  `json:"id"`
	AccessHash int64  `json:"access_hash"`
	Title      string `json:"title"`
	Username   string `json:"username,omitempty"`
	Broadcast  bool   `json:"broadcast"`
}

// LeaveResult reports the outcome of a single leave-channel operation.
type LeaveResult struct {
	ChannelID int64
	Title     string
	Err       error
}

const dialogPageSize = 100

// ListChannels connects via MTProto and returns all channels and supergroups found in the account's dialogs.
func (f *Fetcher) ListChannels(ctx context.Context) ([]ChannelInfo, error) {
	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var channels []ChannelInfo
	err = client.Run(ctx, func(ctx context.Context) error {
		chats, err := fetchAllDialogChats(ctx, client.API())
		if err != nil {
			return err
		}
		channels = ChannelsFromChats(chats)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("mtproto client run: %w", err)
	}
	return channels, nil
}

// LeaveChannels makes the account leave the specified channels. Access hashes are resolved from live dialogs first.
func (f *Fetcher) LeaveChannels(ctx context.Context, ids []int64) ([]LeaveResult, error) {
	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	results := make([]LeaveResult, 0, len(ids))
	err = client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		chats, err := fetchAllDialogChats(ctx, api)
		if err != nil {
			return err
		}
		byID := make(map[int64]ChannelInfo)
		for _, ch := range ChannelsFromChats(chats) {
			byID[ch.ID] = ch
		}

		for _, id := range ids {
			info, ok := byID[id]
			res := LeaveResult{ChannelID: id, Title: info.Title}
			if !ok {
				res.Err = fmt.Errorf("channel %d not found in account dialogs", id)
				results = append(results, res)
				continue
			}
			if _, err := api.ChannelsLeaveChannel(ctx, &tg.InputChannel{
				ChannelID:  info.ID,
				AccessHash: info.AccessHash,
			}); err != nil {
				res.Err = fmt.Errorf("leave channel: %w", err)
			}
			results = append(results, res)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("mtproto client run: %w", err)
	}
	return results, nil
}

// fetchAllDialogChats paginates messages.getDialogs and accumulates all chat objects visible to the account.
func fetchAllDialogChats(ctx context.Context, api *tg.Client) ([]tg.ChatClass, error) {
	var (
		allChats []tg.ChatClass
		offsetID int
		seen     = map[int64]bool{}
	)
	for page := 0; page < 50; page++ {
		res, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
			OffsetID:   offsetID,
			Limit:      dialogPageSize,
			OffsetPeer: &tg.InputPeerEmpty{},
		})
		if err != nil {
			return nil, fmt.Errorf("get dialogs (page %d): %w", page, err)
		}

		dialogs, chats := 0, []tg.ChatClass(nil)
		switch d := res.(type) {
		case *tg.MessagesDialogs:
			dialogs, chats = len(d.Dialogs), d.Chats
		case *tg.MessagesDialogsSlice:
			dialogs, chats = len(d.Dialogs), d.Chats
		}
		allChats = append(allChats, chats...)

		var lastMsgID int
		switch d := res.(type) {
		case *tg.MessagesDialogs:
			lastMsgID = lastTopMessageID(d.Dialogs, d.Messages)
		case *tg.MessagesDialogsSlice:
			lastMsgID = lastTopMessageID(d.Dialogs, d.Messages)
		}
		if dialogs < dialogPageSize || lastMsgID == 0 || lastMsgID == offsetID {
			return allChats, nil
		}
		offsetID = lastMsgID

		for _, c := range chats {
			if ch, ok := c.(*tg.Channel); ok && !seen[ch.ID] {
				seen[ch.ID] = true
			}
		}
	}
	return allChats, nil
}

func lastTopMessageID(dialogs []tg.DialogClass, messages []tg.MessageClass) int {
	if len(dialogs) == 0 {
		return 0
	}
	topID := 0
	if d, ok := dialogs[len(dialogs)-1].(*tg.Dialog); ok {
		topID = d.TopMessage
	}
	for _, m := range messages {
		if msg, ok := m.(*tg.Message); ok && msg.ID == topID {
			return msg.ID
		}
	}
	return topID
}

// ChannelsFromChats extracts channel/supergroup info from Telegram chat objects, sorted by title.
func ChannelsFromChats(chats []tg.ChatClass) []ChannelInfo {
	var out []ChannelInfo
	for _, c := range chats {
		ch, ok := c.(*tg.Channel)
		if !ok || ch.Left {
			continue
		}
		info := ChannelInfo{
			ID:         ch.ID,
			AccessHash: ch.AccessHash,
			Title:      ch.Title,
			Broadcast:  ch.Broadcast,
		}
		if ch.Username != "" {
			info.Username = ch.Username
		} else if len(ch.Usernames) > 0 {
			info.Username = ch.Usernames[0].Username
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}
