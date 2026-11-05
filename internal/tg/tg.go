package tg

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	_ "modernc.org/sqlite"
)

const (
	DefaultAppID      = 2040
	DefaultAppHash    = "b18441a1ff607e10a989891a5462e627"
	DefaultBotBaseURL = "https://api.telegram.org"

	// DefaultRPCTimeout bounds a single MTProto request. Telegram silently
	// drops responses from rate-limited sessions, so without a per-request
	// deadline one black-holed call stalls the pipeline until the run
	// deadline expires.
	DefaultRPCTimeout = 30 * time.Second
	// FloodWaitBudget is the longest server-requested FLOOD_WAIT we honor
	// with a sleep-and-retry. Longer waits abort the run so the next
	// scheduled attempt retries instead of burning the whole budget asleep.
	FloodWaitBudget = 90 * time.Second
)

// ErrFloodWaitExceeded reports a FLOOD_WAIT longer than FloodWaitBudget.
var ErrFloodWaitExceeded = errors.New("telegram flood wait exceeds fetch budget")

// FloodWaitAction tells the fetch loop how to react to a FLOOD_WAIT error.
type FloodWaitAction int

const (
	// FloodWaitRetry sleeps the requested duration, then retries once.
	FloodWaitRetry FloodWaitAction = iota
	// FloodWaitAbort gives up on the whole run: the wait is account-wide,
	// so grinding through remaining channels is pointless.
	FloodWaitAbort
)

// PlanFloodWait maps a server-requested FLOOD_WAIT duration to an action.
func PlanFloodWait(wait time.Duration) FloodWaitAction {
	if wait > FloodWaitBudget {
		return FloodWaitAbort
	}
	return FloodWaitRetry
}

// HistoryInvoke issues one messages.getHistory request.
type HistoryInvoke func(ctx context.Context) (tg.MessagesMessagesClass, error)

// Watermarks stores per-channel incremental fetch positions (highest message
// ID already ingested). Implementations must tolerate replay: cursors are
// committed only after a run fully succeeds, so interrupted runs re-fetch.
type Watermarks interface {
	LastMessageIDs(ctx context.Context) (map[int64]int64, error)
	SaveLastMessageID(ctx context.Context, channelID, messageID int64) error
}

// FetchHistory runs one channel history request under a per-RPC deadline,
// retrying once after a budgeted FLOOD_WAIT. Waits beyond FloodWaitBudget
// return an error wrapping ErrFloodWaitExceeded.
func FetchHistory(ctx context.Context, rpcTimeout time.Duration, invoke HistoryInvoke) (tg.MessagesMessagesClass, error) {
	history, err := invokeRPC(ctx, rpcTimeout, invoke)
	if err == nil {
		return history, nil
	}

	wait, ok := tgerr.AsFloodWait(err)
	if !ok {
		return nil, err
	}
	slog.Info("telegram flood wait encountered, backing off", "duration", wait)
	if PlanFloodWait(wait) == FloodWaitAbort {
		return nil, fmt.Errorf("%w: %s", ErrFloodWaitExceeded, wait)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(wait):
	}
	return invokeRPC(ctx, rpcTimeout, invoke)
}

func invokeRPC[T any](ctx context.Context, rpcTimeout time.Duration, invoke func(context.Context) (T, error)) (T, error) {
	if rpcTimeout <= 0 {
		rpcTimeout = DefaultRPCTimeout
	}
	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	return invoke(rpcCtx)
}

// Post represents a single raw post retrieved from a Telegram channel.
type Post struct {
	ID        string    `json:"id"`
	ChannelID int64     `json:"channel_id"`
	Channel   string    `json:"channel"`
	Category  string    `json:"category"`
	MessageID int64     `json:"message_id"`
	Text      string    `json:"text"`
	Date      time.Time `json:"date"`
	URL       string    `json:"url"`
}

// HealthStatus reports reachability and readiness of the Telegram Bot API or proxy.
type HealthStatus struct {
	IsConfigured bool   `json:"is_configured"`
	IsHealthy    bool   `json:"is_healthy"`
	Message      string `json:"message"`
	Endpoint     string `json:"endpoint"`
}

// QRAuth represents the state of an in-progress QR login session.
type QRAuth struct {
	URL        string
	Token      string
	ExpiresAt  time.Time
	IsComplete bool
}

// Client coordinates both Telegram Bot API and MTProto operations.
type Client struct {
	AppID       int
	AppHash     string
	SessionPath string

	BotToken   string
	ChatID     int64
	BotBaseURL string
	HTTPClient *http.Client

	mu       sync.Mutex
	activeQR *QRAuth
}

// New creates a new Client configured for Telegram Bot and MTProto interactions.
func New(botToken string, chatID int64) *Client {
	return NewWithBaseURL(DefaultBotBaseURL, botToken, chatID)
}

// FindSession returns the first usable Telegram session file in configDir,
// falling back to the daemon-wide locations. It returns "" when none exist.
func FindSession(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "tg_session.session"),
		filepath.Join(configDir, "telethon.session"),
		"/etc/jobstack/telegram.session",
		"/home/user/.config/jobstack/telegram.session",
	}
	for _, candidate := range candidates {
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return candidate
		}
	}
	return ""
}

// Credentials returns the Telegram app ID and hash, preferring the TG_API_ID
// and TG_API_HASH environment variables over the stored settings.
func Credentials(storedID, storedHash string) (int, string) {
	appID, _ := strconv.Atoi(os.Getenv("TG_API_ID"))
	appHash := os.Getenv("TG_API_HASH")
	if appID == 0 {
		appID, _ = strconv.Atoi(storedID)
	}
	if appHash == "" {
		appHash = storedHash
	}
	return appID, appHash
}

// NewWithBaseURL creates a Client with a custom Telegram Bot API base URL (useful for proxies or tests).
func NewWithBaseURL(botBaseURL, botToken string, chatID int64) *Client {
	if botBaseURL == "" {
		botBaseURL = DefaultBotBaseURL
	}
	return &Client{
		AppID:      DefaultAppID,
		AppHash:    DefaultAppHash,
		BotBaseURL: strings.TrimRight(botBaseURL, "/"),
		BotToken:   botToken,
		ChatID:     chatID,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// Auth verifies that an existing session file is present and actively authenticated.
func (c *Client) Auth(ctx context.Context) error {
	sessionPath := c.SessionPath
	if sessionPath == "" {
		return errors.New("telegram session path is empty")
	}

	fi, err := os.Stat(sessionPath)
	if err != nil || fi.Size() == 0 {
		return errors.New("telegram session file does not exist or is empty")
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return fmt.Errorf("load session storage: %w", err)
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	tgClient := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var authErr error
	err = tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		status, err := tgClient.Auth().Status(runCtx)
		if err != nil {
			authErr = fmt.Errorf("check auth status: %w", err)
			return authErr
		}
		if !status.Authorized {
			authErr = errors.New("session exists but is not authorized")
			return authErr
		}
		return nil
	})
	if authErr != nil {
		return authErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

// DialogInfo represents an active Telegram channel or group dialog.
type DialogInfo struct {
	ID         int64  `json:"id"`
	AccessHash int64  `json:"access_hash"`
	Title      string `json:"title"`
	Username   string `json:"username,omitempty"`
	IsChannel  bool   `json:"is_channel"`
	IsGroup    bool   `json:"is_group"`
}

// FetchDialogs connects via MTProto and returns all active channels and groups.
func (c *Client) FetchDialogs(ctx context.Context) ([]DialogInfo, error) {
	if c.SessionPath == "" {
		return nil, errors.New("cannot fetch telegram dialogs: session path not configured")
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	tgClient := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	var result []DialogInfo
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := tgClient.API()

		var offsetPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
		var offsetID int
		var offsetDate int
		seen := make(map[int64]bool)

		for {
			dialogs, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (tg.MessagesDialogsClass, error) {
				return api.MessagesGetDialogs(rpcCtx, &tg.MessagesGetDialogsRequest{
					OffsetPeer: offsetPeer,
					OffsetID:   offsetID,
					OffsetDate: offsetDate,
					Limit:      100,
				})
			})
			if err != nil {
				return fmt.Errorf("load telegram dialogs: %w", err)
			}

			var (
				chats    []tg.ChatClass
				messages []tg.MessageClass
				dlgs     []tg.DialogClass
			)
			switch d := dialogs.(type) {
			case *tg.MessagesDialogs:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			case *tg.MessagesDialogsSlice:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			}

			for _, chat := range chats {
				if ch, ok := chat.(*tg.Channel); ok {
					if seen[ch.ID] || ch.Left {
						continue
					}
					seen[ch.ID] = true
					result = append(result, DialogInfo{
						ID:         ch.ID,
						AccessHash: ch.AccessHash,
						Title:      ch.Title,
						Username:   ch.Username,
						IsChannel:  ch.Broadcast,
						IsGroup:    ch.Megagroup || !ch.Broadcast,
					})
				}
			}

			if len(dlgs) == 0 || len(messages) == 0 {
				break
			}
			if _, isSlice := dialogs.(*tg.MessagesDialogsSlice); !isSlice {
				break
			}

			lastMsg := messages[len(messages)-1]
			lastDate := 0
			lastMsgID := 0
			if m, ok := lastMsg.(*tg.Message); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			} else if m, ok := lastMsg.(*tg.MessageService); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			}
			if lastMsgID == 0 || (lastMsgID == offsetID && lastDate == offsetDate) {
				break
			}
			offsetID = lastMsgID
			offsetDate = lastDate

			lastDlg := dlgs[len(dlgs)-1]
			if d, ok := lastDlg.(*tg.Dialog); ok {
				switch p := d.Peer.(type) {
				case *tg.PeerChannel:
					var hash int64
					for _, c := range chats {
						if ch, ok := c.(*tg.Channel); ok && ch.ID == p.ChannelID {
							hash = ch.AccessHash
							break
						}
					}
					offsetPeer = &tg.InputPeerChannel{ChannelID: p.ChannelID, AccessHash: hash}
				case *tg.PeerChat:
					offsetPeer = &tg.InputPeerChat{ChatID: p.ChatID}
				case *tg.PeerUser:
					offsetPeer = &tg.InputPeerUser{UserID: p.UserID}
				default:
					offsetPeer = &tg.InputPeerEmpty{}
				}
			}
		}

		return nil
	})

	if err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	return result, nil
}

// LeaveChannel leaves a channel or supergroup by channel ID and access hash.
func (c *Client) LeaveChannel(ctx context.Context, channelID int64, accessHash int64) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}
	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	tgClient := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	return tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := tgClient.API()
		_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (tg.UpdatesClass, error) {
			return api.ChannelsLeaveChannel(rpcCtx, &tg.InputChannel{
				ChannelID:  channelID,
				AccessHash: accessHash,
			})
		})
		return err
	})
}

// FetchPosts connects to Telegram via MTProto and fetches posts newer than
// the per-channel watermarks. It returns the posts plus the per-channel
// highest fetched message IDs; the caller commits them as new watermarks
// only after the posts are fully processed.
func (c *Client) FetchPosts(ctx context.Context, limitPerChannel int, wm Watermarks) ([]Post, map[int64]int64, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	if c.SessionPath == "" {
		return nil, nil, errors.New("cannot fetch telegram posts: session path not configured")
	}

	var watermarks map[int64]int64

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, nil, err
	}
	if wm != nil {
		watermarks, err = wm.LastMessageIDs(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("load channel watermarks: %w", err)
		}
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	tgClient := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	var posts []Post
	cursors := make(map[int64]int64)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := tgClient.API()

		dialogs, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (tg.MessagesDialogsClass, error) {
			return api.MessagesGetDialogs(rpcCtx, &tg.MessagesGetDialogsRequest{
				OffsetPeer: &tg.InputPeerEmpty{},
				Limit:      100,
			})
		})
		if err != nil {
			return fmt.Errorf("load telegram dialogs: %w", err)
		}

		type targetChannel struct {
			ID         int64
			AccessHash int64
			Title      string
			Username   string
			Category   string
		}

		var targets []targetChannel
		seenChannels := make(map[int64]bool)

		var chats []tg.ChatClass
		switch d := dialogs.(type) {
		case *tg.MessagesDialogs:
			chats = d.Chats
		case *tg.MessagesDialogsSlice:
			chats = d.Chats
		}

		for _, chat := range chats {
			if ch, ok := chat.(*tg.Channel); ok {
				if !ch.Broadcast || ch.Megagroup || ch.Left {
					continue
				}
				if !seenChannels[ch.ID] {
					seenChannels[ch.ID] = true
					cleanUsername := strings.TrimPrefix(ch.Username, "@")
					targets = append(targets, targetChannel{
						ID:         ch.ID,
						AccessHash: ch.AccessHash,
						Title:      ch.Title,
						Username:   cleanUsername,
						Category:   "telegram",
					})
					if cs, ok := wm.(interface {
						SaveChannelMetadata(ctx context.Context, channelID int64, username, title string) error
					}); ok && wm != nil {
						_ = cs.SaveChannelMetadata(ctx, ch.ID, cleanUsername, ch.Title)
					}
				}
			}
		}

		// 2. Fetch only messages newer than each channel's watermark.
		failedChannels := 0
		for _, target := range targets {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			minID := watermarks[target.ID]
			history, err := FetchHistory(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (tg.MessagesMessagesClass, error) {
				return api.MessagesGetHistory(rpcCtx, &tg.MessagesGetHistoryRequest{
					Peer: &tg.InputPeerChannel{
						ChannelID:  target.ID,
						AccessHash: target.AccessHash,
					},
					Limit: limitPerChannel,
					MinID: int(minID),
				})
			})
			if errors.Is(err, ErrFloodWaitExceeded) {
				return err
			}
			if err != nil {
				failedChannels++
				slog.Warn("failed to fetch telegram channel history", "channel_id", target.ID, "error", err)
				continue
			}

			var msgs []tg.MessageClass
			switch h := history.(type) {
			case *tg.MessagesChannelMessages:
				msgs = h.Messages
			case *tg.MessagesMessages:
				msgs = h.Messages
			case *tg.MessagesMessagesSlice:
				msgs = h.Messages
			}

			channelPosts, maxID := PostsFromMessagesWithChannel(target.ID, target.Username, msgs, minID)
			if maxID > minID {
				cursors[target.ID] = maxID
			}
			posts = append(posts, channelPosts...)

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(JitterPace()):
			}
		}

		slog.Info("telegram fetch completed",
			"channels", len(targets),
			"failed", failedChannels,
			"posts", len(posts))
		if len(targets) > 0 && failedChannels == len(targets) {
			return fmt.Errorf("all %d telegram channel fetches failed", len(targets))
		}

		return nil
	})

	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("telegram mtproto run: %w", err)
	}

	return posts, cursors, nil
}

// JitterPace returns a randomized delay between channel fetches; a fixed
// rhythm reads as bot traffic to server-side rate limiters.
func JitterPace() time.Duration {
	return time.Duration(1000+rand.Int64N(2000)) * time.Millisecond
}

// PostsFromMessages converts channel messages into posts using fallback private channel URLs.
func PostsFromMessages(channelID int64, msgs []tg.MessageClass, minID int64) ([]Post, int64) {
	return PostsFromMessagesWithChannel(channelID, "", msgs, minID)
}

// PostsFromMessagesWithChannel converts channel messages into posts, generating canonical public
// https://t.me/<username>/<id> URLs when channelUsername is available, or fallback /c/<id>/<id> URLs otherwise.
// The ID filter also drops pinned old messages the server may return despite MinID.
func PostsFromMessagesWithChannel(channelID int64, channelUsername string, msgs []tg.MessageClass, minID int64) ([]Post, int64) {
	var posts []Post
	maxID := minID
	cleanUsername := strings.TrimPrefix(channelUsername, "@")
	for _, m := range msgs {
		msg, ok := m.(*tg.Message)
		if !ok {
			continue
		}
		if int64(msg.ID) > maxID {
			maxID = int64(msg.ID)
		}
		if int64(msg.ID) <= minID || strings.TrimSpace(msg.Message) == "" {
			continue
		}

		text := msg.Message
		for _, ent := range msg.Entities {
			if textURL, ok := ent.(*tg.MessageEntityTextURL); ok && textURL.URL != "" {
				if !strings.Contains(text, textURL.URL) {
					text += "\n" + textURL.URL
				}
			}
		}

		postID := fmt.Sprintf("tg:%d:%d", channelID, msg.ID)
		var postURL string
		if cleanUsername != "" {
			postURL = fmt.Sprintf("https://t.me/%s/%d", cleanUsername, msg.ID)
		} else {
			postURL = fmt.Sprintf("https://t.me/c/%d/%d", channelID, msg.ID)
		}

		posts = append(posts, Post{
			ID:        postID,
			ChannelID: channelID,
			Channel:   cleanUsername,
			Category:  "telegram",
			MessageID: int64(msg.ID),
			Text:      text,
			Date:      time.Unix(int64(msg.Date), 0).UTC(),
			URL:       postURL,
		})
	}
	return posts, maxID
}

// Send delivers a text message to the configured ChatID via Telegram Bot API with HTML parse mode.
func (c *Client) Send(ctx context.Context, message string) error {
	if c.BotToken == "" {
		return errors.New("telegram bot token is empty")
	}
	if c.ChatID == 0 {
		return errors.New("telegram chat ID is zero")
	}

	return c.sendMessage(ctx, c.ChatID, message, "HTML")
}

func (c *Client) sendMessage(ctx context.Context, chatID int64, text, parseMode string) error {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}

	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, c.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(jsonBytes))
	if err != nil {
		return fmt.Errorf("create send request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		if parseMode != "" {
			slog.Warn("telegram HTML parse error, retrying as plain text", "status", resp.StatusCode)
			return c.sendMessage(ctx, chatID, text, "")
		}
		return fmt.Errorf("telegram API error HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &tgResp); err == nil && !tgResp.OK {
		return fmt.Errorf("telegram API error: %s", tgResp.Description)
	}

	return nil
}

// CheckHealth verifies reachability of the Telegram Bot API or proxy endpoint.
func (c *Client) CheckHealth(ctx context.Context) (HealthStatus, error) {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("create health request: %v", err),
			Endpoint:     baseURL,
		}, err
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Telegram API недоступен (%s)", baseURL),
			Endpoint:     baseURL,
		}, err
	}
	_ = resp.Body.Close()

	return HealthStatus{
		IsConfigured: true,
		IsHealthy:    true,
		Message:      "Telegram API и прокси активны",
		Endpoint:     baseURL,
	}, nil
}

// Streamlined QR & Phone authentication methods for WebUI integration

// StartQRAuth begins an interactive QR login flow via MTProto.
func (c *Client) StartQRAuth(ctx context.Context) (*QRAuth, error) {
	c.mu.Lock()
	if c.activeQR != nil && time.Now().Before(c.activeQR.ExpiresAt) && !c.activeQR.IsComplete {
		defer c.mu.Unlock()
		return c.activeQR, nil
	}

	qrSession := &QRAuth{
		ExpiresAt: time.Now().Add(60 * time.Second),
	}
	c.activeQR = qrSession
	c.mu.Unlock()

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	dispatcher := tg.NewUpdateDispatcher()
	tgClient := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
		UpdateHandler:  dispatcher,
	})

	loggedIn := qrlogin.OnLoginToken(dispatcher)

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		_ = tgClient.Run(bgCtx, func(ctx context.Context) error {
			qrObj := tgClient.QR()
			show := func(ctx context.Context, token qrlogin.Token) error {
				c.mu.Lock()
				qrSession.URL = token.URL()
				qrSession.Token = token.String()
				qrSession.ExpiresAt = token.Expires()
				c.mu.Unlock()
				return nil
			}

			_, err := qrObj.Auth(ctx, loggedIn, show)
			c.mu.Lock()
			defer c.mu.Unlock()

			if err != nil {
				return err
			}

			qrSession.IsComplete = true
			return nil
		})
	}()

	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		c.mu.Lock()
		if qrSession.URL != "" {
			c.mu.Unlock()
			break
		}
		c.mu.Unlock()
	}

	return qrSession, nil
}

// StartPhoneAuth requests a login code and returns Telegram's code hash.
func (c *Client) StartPhoneAuth(ctx context.Context, phone string) (string, error) {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return "", err
	}

	tgClient := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var codeHash string
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sendErr error
	err = tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		sent, err := tgClient.Auth().SendCode(runCtx, phone, auth.SendCodeOptions{})
		if err != nil {
			sendErr = err
			return err
		}
		switch s := sent.(type) {
		case *tg.AuthSentCode:
			codeHash = s.PhoneCodeHash
		case *tg.AuthSentCodeSuccess:
			codeHash = "success"
		default:
			sendErr = errors.New("unexpected auth response from telegram")
			return sendErr
		}
		return nil
	})

	if sendErr != nil {
		return "", sendErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err != nil {
		return "", err
	}

	return codeHash, nil
}

// CompletePhoneAuth signs in with a login code and, when needed, a 2FA password.
func (c *Client) CompletePhoneAuth(
	ctx context.Context,
	phone, code, phoneCodeHash, password string,
) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}

	tgClient := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var signErr error
	err = tgClient.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		_, err := tgClient.Auth().SignIn(runCtx, phone, code, phoneCodeHash)
		signErr = err
		return err
	})
	if signErr != nil {
		return signErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err == nil || password == "" {
		return err
	}

	passwordClient := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})
	pwdCtx, pwdCancel := context.WithCancel(ctx)
	defer pwdCancel()
	var pwdErr error
	err = passwordClient.Run(pwdCtx, func(pwdCtx context.Context) error {
		defer pwdCancel()
		_, err := passwordClient.Auth().Password(pwdCtx, password)
		pwdErr = err
		return err
	})
	if pwdErr != nil {
		return pwdErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

// Internal session loaders

func (c *Client) buildSessionStorage(ctx context.Context) (session.Storage, error) {
	if c.SessionPath == "" {
		return nil, errors.New("empty session path")
	}

	if strings.HasSuffix(c.SessionPath, ".session") {
		sessData, err := loadTelethonSession(ctx, c.SessionPath)
		if err == nil && sessData != nil {
			memStorage := &session.StorageMemory{}
			loader := &session.Loader{Storage: memStorage}
			if err := loader.Save(ctx, sessData); err != nil {
				return nil, fmt.Errorf("save session to memory: %w", err)
			}
			return memStorage, nil
		}
	}

	dir := filepath.Dir(c.SessionPath)
	_ = os.MkdirAll(dir, 0755)
	return &session.FileStorage{Path: c.SessionPath}, nil
}

func loadTelethonSession(ctx context.Context, sessionPath string) (*session.Data, error) {
	dsn := sessionPath
	if !strings.Contains(dsn, "mode=ro") && !strings.Contains(dsn, ":memory:") {
		if strings.Contains(dsn, "?") {
			dsn += "&mode=ro"
		} else {
			dsn += "?mode=ro"
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var (
		serverAddr string
		port       int
		authKey    []byte
	)

	err = db.QueryRowContext(ctx, "SELECT server_address, port, auth_key FROM sessions LIMIT 1").Scan(&serverAddr, &port, &authKey)
	if err != nil {
		return nil, err
	}
	if len(authKey) != 256 {
		return nil, fmt.Errorf("invalid auth key length: %d", len(authKey))
	}

	var key crypto.Key
	copy(key[:], authKey)
	authKeyWithID := key.WithID()

	dc := 2
	switch {
	case strings.HasPrefix(serverAddr, "149.154.175.50"):
		dc = 1
	case strings.HasPrefix(serverAddr, "149.154.167.50") || strings.HasPrefix(serverAddr, "149.154.167.51"):
		dc = 2
	case strings.HasPrefix(serverAddr, "149.154.175.100"):
		dc = 3
	case strings.HasPrefix(serverAddr, "149.154.167.91"):
		dc = 4
	case strings.HasPrefix(serverAddr, "91.108.56.165"):
		dc = 5
	}

	return &session.Data{
		DC:        dc,
		Addr:      fmt.Sprintf("%s:%d", serverAddr, port),
		AuthKey:   authKeyWithID.Value[:],
		AuthKeyID: authKeyWithID.ID[:],
	}, nil
}
