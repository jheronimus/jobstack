package telegram

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// ChannelDetail holds metadata about a single Telegram channel for the browser UI.
type ChannelDetail struct {
	ID              int64      `json:"id"`
	AccessHash      int64      `json:"access_hash"`
	Title           string     `json:"title"`
	Username        string     `json:"username,omitempty"`
	LastMessageDate *time.Time `json:"last_message_date,omitempty"`
	LastMessageID   int64      `json:"last_message_id,omitempty"`
	Link            string     `json:"link"`
}

// FormattedLastMessage returns a friendly human-readable date/time string.
func (c *ChannelDetail) FormattedLastMessage() string {
	return FormatRelativeTime(c.LastMessageDate)
}

// FolderInfo describes a Telegram folder (dialog filter) and its associated channels.
type FolderInfo struct {
	ID       int             `json:"id"`
	Title    string          `json:"title"`
	Channels []ChannelDetail `json:"channels"`
}

// BrowserData contains all folders and unassigned channels for the interactive WebUI.
type BrowserData struct {
	Folders    []FolderInfo    `json:"folders"`
	Unassigned []ChannelDetail `json:"unassigned"`
}

// GetBrowserData connects via MTProto and builds a live tree of folders, channels, and unassigned chats.
func (f *Fetcher) GetBrowserData(ctx context.Context) (*BrowserData, error) {
	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var data BrowserData
	err = client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		// 1. Fetch folders
		filtersRes, err := api.MessagesGetDialogFilters(ctx)
		if err != nil {
			return fmt.Errorf("get dialog filters: %w", err)
		}

		// 2. Fetch all live dialogs with channels and top message metadata
		chatsMap, topDates, topMsgIDs, err := fetchDialogChannelsWithMeta(ctx, api)
		if err != nil {
			return fmt.Errorf("fetch dialogs with meta: %w", err)
		}

		allChannels := make(map[int64]ChannelDetail, len(chatsMap))
		for chID, ch := range chatsMap {
			detail := ChannelDetail{
				ID:         ch.ID,
				AccessHash: ch.AccessHash,
				Title:      ch.Title,
			}
			if ch.Username != "" {
				detail.Username = ch.Username
				detail.Link = "https://t.me/" + ch.Username
			} else if len(ch.Usernames) > 0 {
				for _, u := range ch.Usernames {
					if u.Active && u.Username != "" {
						detail.Username = u.Username
						detail.Link = "https://t.me/" + detail.Username
						break
					}
				}
				if detail.Username == "" && len(ch.Usernames) > 0 {
					detail.Username = ch.Usernames[0].Username
					detail.Link = "https://t.me/" + detail.Username
				}
			}

			if d, ok := topDates[chID]; ok {
				detail.LastMessageDate = &d
			}
			if mid, ok := topMsgIDs[chID]; ok {
				detail.LastMessageID = mid
			}

			if detail.Link == "" {
				if detail.LastMessageID > 0 {
					detail.Link = fmt.Sprintf("https://t.me/c/%d/%d", ch.ID, detail.LastMessageID)
				} else {
					detail.Link = fmt.Sprintf("https://t.me/c/%d/1", ch.ID)
				}
			}

			allChannels[chID] = detail
		}

		assignedIDs := make(map[int64]bool)

		// 3. Map channels to their folders
		for _, filterClass := range filtersRes.Filters {
			var (
				folderID     int
				folderTitle  string
				includePeers []tg.InputPeerClass
			)

			switch df := filterClass.(type) {
			case *tg.DialogFilter:
				folderID = df.ID
				folderTitle = df.Title.Text
				includePeers = append(includePeers, df.IncludePeers...)
				includePeers = append(includePeers, df.PinnedPeers...)
			case *tg.DialogFilterChatlist:
				folderID = df.ID
				folderTitle = df.Title.Text
				includePeers = append(includePeers, df.IncludePeers...)
				includePeers = append(includePeers, df.PinnedPeers...)
			}

			if folderTitle == "" {
				continue
			}

			var folderChannels []ChannelDetail
			seenInFolder := make(map[int64]bool)

			for _, p := range includePeers {
				var chID int64
				switch peer := p.(type) {
				case *tg.InputPeerChannel:
					chID = peer.ChannelID
				case *tg.InputPeerChannelFromMessage:
					chID = peer.ChannelID
				}
				if chID == 0 || seenInFolder[chID] {
					continue
				}
				seenInFolder[chID] = true
				assignedIDs[chID] = true

				if ch, exists := allChannels[chID]; exists {
					folderChannels = append(folderChannels, ch)
				}
			}

			sort.Slice(folderChannels, func(i, j int) bool {
				return folderChannels[i].Title < folderChannels[j].Title
			})

			data.Folders = append(data.Folders, FolderInfo{
				ID:       folderID,
				Title:    folderTitle,
				Channels: folderChannels,
			})
		}

		// 4. Collect unassigned channels
		for chID, ch := range allChannels {
			if !assignedIDs[chID] {
				data.Unassigned = append(data.Unassigned, ch)
			}
		}

		sort.Slice(data.Unassigned, func(i, j int) bool {
			return data.Unassigned[i].Title < data.Unassigned[j].Title
		})

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("mtproto client run: %w", err)
	}

	return &data, nil
}

// AddChannelToFolder resolves a channel, joins it, and adds it to the specified folder in Telegram.
func (f *Fetcher) AddChannelToFolder(ctx context.Context, folderID int, rawInput string) (*ChannelDetail, error) {
	cleanName := CleanChannelInput(rawInput)
	if cleanName == "" {
		return nil, fmt.Errorf("empty channel identifier")
	}

	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var addedDetail ChannelDetail
	err = client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		resolved, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: cleanName})
		if err != nil {
			return fmt.Errorf("resolve username %q: %w", cleanName, err)
		}
		if len(resolved.Chats) == 0 {
			return fmt.Errorf("no channel found for %q", cleanName)
		}

		channel, ok := resolved.Chats[0].(*tg.Channel)
		if !ok || !channel.Broadcast {
			return fmt.Errorf("%q не является каналом (чаты и группы не поддерживаются)", cleanName)
		}

		inputPeer := &tg.InputPeerChannel{
			ChannelID:  channel.ID,
			AccessHash: channel.AccessHash,
		}

		// Join channel if not already a participant
		_, _ = api.ChannelsJoinChannel(ctx, &tg.InputChannel{
			ChannelID:  channel.ID,
			AccessHash: channel.AccessHash,
		})

		// Add peer to the specified dialog folder
		filtersRes, err := api.MessagesGetDialogFilters(ctx)
		if err != nil {
			return fmt.Errorf("get dialog filters: %w", err)
		}

		for _, filterClass := range filtersRes.Filters {
			switch df := filterClass.(type) {
			case *tg.DialogFilter:
				if df.ID == folderID {
					df.IncludePeers = appendPeerIfMissing(df.IncludePeers, inputPeer)
					if _, err := api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
						ID:     folderID,
						Filter: df,
					}); err != nil {
						return fmt.Errorf("update dialog filter %d: %w", folderID, err)
					}
				}
			case *tg.DialogFilterChatlist:
				if df.ID == folderID {
					df.IncludePeers = appendPeerIfMissing(df.IncludePeers, inputPeer)
					if _, err := api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
						ID:     folderID,
						Filter: df,
					}); err != nil {
						return fmt.Errorf("update dialog filter chatlist %d: %w", folderID, err)
					}
				}
			}
		}

		now := time.Now().UTC()
		addedDetail = ChannelDetail{
			ID:              channel.ID,
			AccessHash:      channel.AccessHash,
			Title:           channel.Title,
			Username:        channel.Username,
			LastMessageDate: &now,
			Link:            "https://t.me/" + channel.Username,
		}
		if channel.Username == "" && len(channel.Usernames) > 0 {
			addedDetail.Username = channel.Usernames[0].Username
			addedDetail.Link = "https://t.me/" + addedDetail.Username
		} else if channel.Username == "" {
			addedDetail.Link = fmt.Sprintf("https://t.me/c/%d", channel.ID)
		}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("mtproto client run: %w", err)
	}

	return &addedDetail, nil
}

// MoveChannelToFolder adds an existing channel to the specified folder in Telegram.
func (f *Fetcher) MoveChannelToFolder(ctx context.Context, folderID int, channelID int64, accessHash int64) error {
	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	return client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		inputPeer := &tg.InputPeerChannel{
			ChannelID:  channelID,
			AccessHash: accessHash,
		}

		filtersRes, err := api.MessagesGetDialogFilters(ctx)
		if err != nil {
			return fmt.Errorf("get dialog filters: %w", err)
		}

		for _, filterClass := range filtersRes.Filters {
			switch df := filterClass.(type) {
			case *tg.DialogFilter:
				if df.ID == folderID {
					df.IncludePeers = appendPeerIfMissing(df.IncludePeers, inputPeer)
					if _, err := api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
						ID:     folderID,
						Filter: df,
					}); err != nil {
						return fmt.Errorf("update dialog filter %d: %w", folderID, err)
					}
				}
			case *tg.DialogFilterChatlist:
				if df.ID == folderID {
					df.IncludePeers = appendPeerIfMissing(df.IncludePeers, inputPeer)
					if _, err := api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
						ID:     folderID,
						Filter: df,
					}); err != nil {
						return fmt.Errorf("update dialog filter chatlist %d: %w", folderID, err)
					}
				}
			}
		}
		return nil
	})
}

// LeaveChannel makes the account leave a Telegram channel.
func (f *Fetcher) LeaveChannel(ctx context.Context, channelID int64, accessHash int64) error {
	storage, err := f.buildSessionStorage(ctx)
	if err != nil {
		return err
	}

	client := telegram.NewClient(f.cfg.AppID, f.cfg.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	return client.Run(ctx, func(ctx context.Context) error {
		api := client.API()

		if accessHash == 0 {
			chats, err := fetchAllDialogChats(ctx, api)
			if err != nil {
				return err
			}
			for _, ch := range ChannelsFromChats(chats) {
				if ch.ID == channelID {
					accessHash = ch.AccessHash
					break
				}
			}
		}

		if accessHash == 0 {
			return fmt.Errorf("cannot resolve access hash for channel %d", channelID)
		}

		_, err := api.ChannelsLeaveChannel(ctx, &tg.InputChannel{
			ChannelID:  channelID,
			AccessHash: accessHash,
		})
		if err != nil {
			if strings.Contains(err.Error(), "USER_NOT_PARTICIPANT") {
				return nil
			}
			return fmt.Errorf("leave channel %d: %w", channelID, err)
		}
		return nil
	})
}

func appendPeerIfMissing(peers []tg.InputPeerClass, newPeer *tg.InputPeerChannel) []tg.InputPeerClass {
	for _, p := range peers {
		if ch, ok := p.(*tg.InputPeerChannel); ok && ch.ChannelID == newPeer.ChannelID {
			return peers
		}
	}
	return append(peers, newPeer)
}

// fetchDialogChannelsWithMeta fetches all dialog channels along with their top message dates and IDs.
func fetchDialogChannelsWithMeta(ctx context.Context, api *tg.Client) (map[int64]*tg.Channel, map[int64]time.Time, map[int64]int64, error) {
	var (
		channels   = make(map[int64]*tg.Channel)
		topDates   = make(map[int64]time.Time)
		topMsgIDs  = make(map[int64]int64)
		offsetID   int
		seenDialog = map[int64]bool{}
	)

	for page := 0; page < 50; page++ {
		res, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
			OffsetID:   offsetID,
			Limit:      dialogPageSize,
			OffsetPeer: &tg.InputPeerEmpty{},
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("get dialogs (page %d): %w", page, err)
		}

		var (
			dialogs  []tg.DialogClass
			chats    []tg.ChatClass
			messages []tg.MessageClass
		)

		switch d := res.(type) {
		case *tg.MessagesDialogs:
			dialogs, chats, messages = d.Dialogs, d.Chats, d.Messages
		case *tg.MessagesDialogsSlice:
			dialogs, chats, messages = d.Dialogs, d.Chats, d.Messages
		}

		for _, c := range chats {
			if ch, ok := c.(*tg.Channel); ok && ch.Broadcast && !ch.Left {
				channels[ch.ID] = ch
			}
		}

		msgMap := make(map[int]time.Time)
		for _, m := range messages {
			if msg, ok := m.(*tg.Message); ok {
				msgMap[msg.ID] = time.Unix(int64(msg.Date), 0).UTC()
			}
		}

		for _, dClass := range dialogs {
			d, ok := dClass.(*tg.Dialog)
			if !ok {
				continue
			}
			var chID int64
			switch p := d.Peer.(type) {
			case *tg.PeerChannel:
				chID = p.ChannelID
			}
			if chID == 0 {
				continue
			}
			topMsgIDs[chID] = int64(d.TopMessage)
			if t, ok := msgMap[d.TopMessage]; ok {
				topDates[chID] = t
			}
			seenDialog[chID] = true
		}

		lastMsgID := lastTopMessageID(dialogs, messages)
		if len(dialogs) < dialogPageSize || lastMsgID == 0 || lastMsgID == offsetID {
			break
		}
		offsetID = lastMsgID
	}

	return channels, topDates, topMsgIDs, nil
}

// CleanChannelInput normalizes user channel inputs (e.g. "@my_channel", "https://t.me/my_channel").
func CleanChannelInput(input string) string {
	input = strings.TrimSpace(input)
	input = strings.TrimPrefix(input, "https://")
	input = strings.TrimPrefix(input, "http://")
	input = strings.TrimPrefix(input, "t.me/")
	input = strings.TrimPrefix(input, "@")
	if idx := strings.Index(input, "/"); idx != -1 {
		input = input[:idx]
	}
	if idx := strings.Index(input, "?"); idx != -1 {
		input = input[:idx]
	}
	return strings.TrimSpace(input)
}

var ruMonths = []string{
	"", "янв", "фев", "мар", "апр", "май", "июн",
	"июл", "авг", "сен", "окт", "ноя", "дек",
}

// FormatRelativeTime converts a timestamp into an intuitive human-readable Russian string.
func FormatRelativeTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "Нет сообщений"
	}
	loc := time.FixedZone("GMT+3", 3*60*60)
	local := t.In(loc)
	now := time.Now().In(loc)

	diff := now.Sub(local)
	if diff < 0 {
		diff = 0
	}

	if diff < 2*time.Minute {
		return "только что"
	}
	if diff < time.Hour {
		return fmt.Sprintf("%d мин назад", int(diff.Minutes()))
	}

	isToday := now.Year() == local.Year() && now.YearDay() == local.YearDay()
	if isToday {
		return fmt.Sprintf("сегодня в %02d:%02d", local.Hour(), local.Minute())
	}

	yesterday := now.AddDate(0, 0, -1)
	isYesterday := yesterday.Year() == local.Year() && yesterday.YearDay() == local.YearDay()
	if isYesterday {
		return fmt.Sprintf("вчера в %02d:%02d", local.Hour(), local.Minute())
	}

	month := local.Month()
	monthStr := "мес"
	if int(month) < len(ruMonths) {
		monthStr = ruMonths[month]
	}

	if now.Year() == local.Year() {
		return fmt.Sprintf("%d %s, %02d:%02d", local.Day(), monthStr, local.Hour(), local.Minute())
	}
	return fmt.Sprintf("%d %s %d", local.Day(), monthStr, local.Year())
}
