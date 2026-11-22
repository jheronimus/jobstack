package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	DefaultAppID      = 2040
	DefaultAppHash    = "b18441a1ff607e10a989891a5462e627"
	DefaultBotBaseURL = "https://api.telegram.org"

	DefaultRPCTimeout = 30 * time.Second
	FloodWaitBudget   = 90 * time.Second
)

var (
	ErrFloodWaitExceeded = errors.New("telegram flood wait exceeds fetch budget")

	urlRegex = regexp.MustCompile(`https?://[^\s<>"'{}|\\^` + "`" + `]+`)

	digestKeywordRegex   = regexp.MustCompile(`(?i)(?:дайджест|подборк[аи]|ваканси[йи]\s+недели|топ-\d+\s+вакансий|свежие\s+вакансии)`)
	numberedVacancyRegex = regexp.MustCompile(`(?m)^\s*(?:[1-9]\.|\d+\))\s+[^\n]+(?:https?://|–|-|—)`)
	vacancyURLRegex      = regexp.MustCompile(`(?i)(?:hh\.ru/vacancy/|careerspace\.app/job/|notion\.site/|tinkoff\.ru/career/|yandex\.ru/jobs/|[a-z0-9_-]+/vacanc(?:y|ies)/)`)

	metaDescRegex    = regexp.MustCompile(`(?i)<meta\s+[^>]*(?:name|property)=["'](?:og:description|description)["'][^>]*content=["']([^"']*)["']`)
	metaDescAltRegex = regexp.MustCompile(`(?i)<meta\s+[^>]*content=["']([^"']*)["'][^>]*(?:name|property)=["'](?:og:description|description)["']`)
)

// FloodWaitAction tells the fetch loop how to react to a FLOOD_WAIT error.
type FloodWaitAction int

const (
	FloodWaitRetry FloodWaitAction = iota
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
type HistoryInvoke func(ctx context.Context) (gotd.MessagesMessagesClass, error)

// Watermarks stores per-channel incremental fetch positions.
type Watermarks interface {
	LastMessageIDs(ctx context.Context) (map[int64]int64, error)
	SaveLastMessageID(ctx context.Context, channelID, messageID int64) error
}

// FetchHistory runs one channel history request under a per-RPC deadline,
// retrying once after a budgeted FLOOD_WAIT.
func FetchHistory(ctx context.Context, rpcTimeout time.Duration, invoke HistoryInvoke) (gotd.MessagesMessagesClass, error) {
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

type QRAuth struct {
	URL        string
	Token      string
	ExpiresAt  time.Time
	IsComplete bool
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

type TGClient struct {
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

// NewTGClient creates a new TGClient configured for Telegram Bot and MTProto interactions.
func NewTGClient(botToken string, chatID int64) *TGClient {
	return NewTGClientWithBaseURL(DefaultBotBaseURL, botToken, chatID)
}

// NewTGClientWithBaseURL creates a TGClient with a custom Telegram Bot API base URL.
func NewTGClientWithBaseURL(botBaseURL, botToken string, chatID int64) *TGClient {
	if botBaseURL == "" {
		botBaseURL = DefaultBotBaseURL
	}
	return &TGClient{
		AppID:      DefaultAppID,
		AppHash:    DefaultAppHash,
		BotBaseURL: strings.TrimRight(botBaseURL, "/"),
		BotToken:   botToken,
		ChatID:     chatID,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// FindSession returns the first usable Telegram session file in configDir,
// falling back to daemon-wide locations only when configDir is empty.
func FindSession(configDir string) string {
	if configDir != "" {
		candidates := []string{
			filepath.Join(configDir, "telegram.session"),
			filepath.Join(configDir, "tg_session.session"),
			filepath.Join(configDir, "telethon.session"),
		}
		for _, candidate := range candidates {
			if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() && fi.Size() > 0 {
				return candidate
			}
		}
		return ""
	}

	var candidates []string
	candidates = append(candidates, "/etc/jobstack/telegram.session")
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		candidates = append(candidates, filepath.Join(homeDir, ".config", "jobstack", "telegram.session"))
	}
	for _, candidate := range candidates {
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return candidate
		}
	}
	return ""
}

func (c *TGClient) newTelegramClient(ctx context.Context) (*telegram.Client, error) {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, fmt.Errorf("load session storage: %w", err)
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	return telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	}), nil
}

// Credentials returns the Telegram app ID and hash.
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

// Auth verifies that an existing session file is present and actively authenticated.
func (c *TGClient) Auth(ctx context.Context) error {
	sessionPath := c.SessionPath
	if sessionPath == "" {
		return errors.New("telegram session path is empty")
	}

	fi, err := os.Stat(sessionPath)
	if err != nil || fi.Size() == 0 {
		return errors.New("telegram session file does not exist or is empty")
	}

	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return fmt.Errorf("load session storage: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var authErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		status, err := client.Auth().Status(runCtx)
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

func (c *TGClient) CheckHealth(ctx context.Context) (HealthStatus, error) {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return HealthStatus{
			IsHealthy: false,
			Message:   fmt.Sprintf("create health request: %v", err),
		}, err
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return HealthStatus{
			IsHealthy: false,
			Message:   fmt.Sprintf("Telegram API недоступен (%s)", baseURL),
		}, err
	}
	_ = resp.Body.Close()

	return HealthStatus{
		IsHealthy: true,
		Message:   "Telegram API и прокси активны",
	}, nil
}

// StartQRAuth begins an interactive QR login flow via MTProto.
func (c *TGClient) StartQRAuth(ctx context.Context) (*QRAuth, error) {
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

	dispatcher := gotd.NewUpdateDispatcher()
	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
		UpdateHandler:  dispatcher,
	})

	loggedIn := qrlogin.OnLoginToken(dispatcher)

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		_ = client.Run(bgCtx, func(ctx context.Context) error {
			qrObj := client.QR()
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

	for range 30 {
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
func (c *TGClient) StartPhoneAuth(ctx context.Context, phone string) (string, error) {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return "", err
	}

	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var codeHash string
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sendErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		sent, err := client.Auth().SendCode(runCtx, phone, auth.SendCodeOptions{})
		if err != nil {
			sendErr = err
			return err
		}
		switch s := sent.(type) {
		case *gotd.AuthSentCode:
			codeHash = s.PhoneCodeHash
		case *gotd.AuthSentCodeSuccess:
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

// CompletePhoneAuth signs in with a login code and optional 2FA password.
func (c *TGClient) CompletePhoneAuth(
	ctx context.Context,
	phone, code, phoneCodeHash, password string,
) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}

	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var signErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		_, err := client.Auth().SignIn(runCtx, phone, code, phoneCodeHash)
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

func (c *TGClient) buildSessionStorage(ctx context.Context) (session.Storage, error) {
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

// --- Telegram Pipeline Engine ---

func (c *TGClient) FetchDialogs(ctx context.Context) ([]DialogInfo, error) {
	if c.SessionPath == "" {
		return nil, errors.New("cannot fetch telegram dialogs: session path not configured")
	}

	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return nil, err
	}

	var result []DialogInfo
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()

		var offsetPeer gotd.InputPeerClass = &gotd.InputPeerEmpty{}
		var offsetID int
		var offsetDate int
		seen := make(map[int64]bool)

		for {
			dialogs, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesDialogsClass, error) {
				return api.MessagesGetDialogs(rpcCtx, &gotd.MessagesGetDialogsRequest{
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
				chats    []gotd.ChatClass
				messages []gotd.MessageClass
				dlgs     []gotd.DialogClass
			)
			switch d := dialogs.(type) {
			case *gotd.MessagesDialogs:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			case *gotd.MessagesDialogsSlice:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			}

			for _, chat := range chats {
				if ch, ok := chat.(*gotd.Channel); ok {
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
			if _, isSlice := dialogs.(*gotd.MessagesDialogsSlice); !isSlice {
				break
			}

			lastMsg := messages[len(messages)-1]
			lastDate := 0
			lastMsgID := 0
			if m, ok := lastMsg.(*gotd.Message); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			} else if m, ok := lastMsg.(*gotd.MessageService); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			}
			if lastMsgID == 0 || (lastMsgID == offsetID && lastDate == offsetDate) {
				break
			}
			offsetID = lastMsgID
			offsetDate = lastDate

			lastDlg := dlgs[len(dlgs)-1]
			if d, ok := lastDlg.(*gotd.Dialog); ok {
				switch p := d.Peer.(type) {
				case *gotd.PeerChannel:
					var hash int64
					for _, c := range chats {
						if ch, ok := c.(*gotd.Channel); ok && ch.ID == p.ChannelID {
							hash = ch.AccessHash
							break
						}
					}
					offsetPeer = &gotd.InputPeerChannel{ChannelID: p.ChannelID, AccessHash: hash}
				case *gotd.PeerChat:
					offsetPeer = &gotd.InputPeerChat{ChatID: p.ChatID}
				case *gotd.PeerUser:
					offsetPeer = &gotd.InputPeerUser{UserID: p.UserID}
				default:
					offsetPeer = &gotd.InputPeerEmpty{}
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
func (c *TGClient) LeaveChannel(ctx context.Context, channelID int64, accessHash int64) error {
	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	return client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.UpdatesClass, error) {
			return api.ChannelsLeaveChannel(rpcCtx, &gotd.InputChannel{
				ChannelID:  channelID,
				AccessHash: accessHash,
			})
		})
		return err
	})
}

// JoinInvite joins a private Telegram channel or group via an invite link
// (https://t.me/+HASH or https://t.me/joinchat/HASH) or a bare invite hash,
// returning the title of the chat that was joined.
func (c *TGClient) JoinInvite(ctx context.Context, invite string) (string, error) {
	hash, ok := InviteHashFromLink(invite)
	if !ok {
		return "", fmt.Errorf("invalid invite link or hash: %q", invite)
	}

	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return "", err
	}

	var title string
	var peer gotd.InputPeerClass
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesChatInviteJoinResultClass, error) {
			res, err := api.MessagesImportChatInvite(rpcCtx, hash)
			if err != nil {
				return nil, err
			}
			if ok, isOk := res.(*gotd.MessagesChatInviteJoinResultOk); isOk {
				title = ChatTitleFromUpdates(ok.Updates)
				peer = InputPeerFromUpdates(ok.Updates)
			}
			return res, nil
		})
		if err != nil {
			return err
		}
		muteJoinedPeer(ctx, api, peer, title)
		return nil
	})
	return title, err
}

// IsInviteTarget reports whether the target is a private invite link
// (https://t.me/+HASH or t.me/joinchat/HASH) as opposed to a public username.
func IsInviteTarget(target string) bool {
	s := strings.TrimSpace(target)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return strings.HasPrefix(s, "+") || strings.HasPrefix(s, "joinchat/")
}

// InviteHashFromLink extracts the invite hash from a t.me private invite link
// (https://t.me/+HASH or t.me/joinchat/HASH).
func InviteHashFromLink(link string) (string, bool) {
	if !IsInviteTarget(link) {
		return "", false
	}
	s := strings.TrimSpace(link)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if rest, found := strings.CutPrefix(s, "+"); found {
		return rest, rest != ""
	}
	rest, found := strings.CutPrefix(s, "joinchat/")
	return rest, found && rest != ""
}

// ChatTitleFromUpdates extracts the chat title from a join or import response.
func ChatTitleFromUpdates(upd gotd.UpdatesClass) string {
	updates, ok := upd.(*gotd.Updates)
	if !ok {
		return ""
	}
	for _, chat := range updates.Chats {
		switch ch := chat.(type) {
		case *gotd.Chat:
			return ch.Title
		case *gotd.Channel:
			return ch.Title
		}
	}
	return ""
}

// JoinUsername joins a public Telegram channel or group by @username or t.me link,
// returning the title of the chat that was joined.
func (c *TGClient) JoinUsername(ctx context.Context, target string) (string, error) {
	username, ok := UsernameFromTarget(target)
	if !ok {
		return "", fmt.Errorf("invalid public channel username or link: %q", target)
	}

	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return "", err
	}

	var title string
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		resolved, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (*gotd.ContactsResolvedPeer, error) {
			return api.ContactsResolveUsername(rpcCtx, &gotd.ContactsResolveUsernameRequest{Username: username})
		})
		if err != nil {
			return err
		}
		peer, ok := resolved.Peer.(*gotd.PeerChannel)
		if !ok {
			return fmt.Errorf("%q did not resolve to a channel or group", username)
		}
		var accessHash int64
		for _, chat := range resolved.Chats {
			if ch, isChannel := chat.(*gotd.Channel); isChannel && ch.ID == peer.ChannelID {
				accessHash = ch.AccessHash
				break
			}
		}
		_, err = invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesChatInviteJoinResultClass, error) {
			res, err := api.ChannelsJoinChannel(rpcCtx, &gotd.InputChannel{
				ChannelID:  peer.ChannelID,
				AccessHash: accessHash,
			})
			if err != nil {
				return nil, err
			}
			if ok, isOk := res.(*gotd.MessagesChatInviteJoinResultOk); isOk {
				title = ChatTitleFromUpdates(ok.Updates)
			}
			return res, nil
		})
		if err != nil {
			return err
		}
		muteJoinedPeer(ctx, api, &gotd.InputPeerChannel{ChannelID: peer.ChannelID, AccessHash: accessHash}, title)
		return nil
	})
	return title, err
}

// UsernameFromTarget extracts a public channel username from an @name handle,
// a t.me/name link, or a bare name.
func UsernameFromTarget(target string) (string, bool) {
	s := strings.TrimSpace(target)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimPrefix(s, "@")
	if s == "" || strings.HasPrefix(s, "+") || strings.ContainsAny(s, "/ ") {
		return "", false
	}
	return s, true
}

// InputPeerFromUpdates returns the input peer of the first chat in a join
// response, or nil when the updates carry no chat.
func InputPeerFromUpdates(upd gotd.UpdatesClass) gotd.InputPeerClass {
	updates, ok := upd.(*gotd.Updates)
	if !ok {
		return nil
	}
	for _, chat := range updates.Chats {
		switch ch := chat.(type) {
		case *gotd.Channel:
			return &gotd.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}
		case *gotd.Chat:
			return &gotd.InputPeerChat{ChatID: ch.ID}
		}
	}
	return nil
}

// MuteUntilForever returns a mute timestamp that Telegram clients render as "forever".
func MuteUntilForever() int {
	return int(math.MaxInt32)
}

// MuteChannel disables notifications for a channel or group by ID and access hash.
func (c *TGClient) MuteChannel(ctx context.Context, channelID int64, accessHash int64) error {
	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	return client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		return mutePeerRPC(ctx, api, &gotd.InputPeerChannel{ChannelID: channelID, AccessHash: accessHash})
	})
}

// mutePeerRPC sets the "muted forever" notification setting for the peer.
func mutePeerRPC(ctx context.Context, api *gotd.Client, peer gotd.InputPeerClass) error {
	_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (bool, error) {
		return api.AccountUpdateNotifySettings(rpcCtx, &gotd.AccountUpdateNotifySettingsRequest{
			Peer: &gotd.InputNotifyPeer{Peer: peer},
			Settings: gotd.InputPeerNotifySettings{
				MuteUntil: MuteUntilForever(),
			},
		})
	})
	return err
}

// muteJoinedPeer disables notifications for a freshly joined chat so that other
// clients on this account stay quiet; failures are logged but do not fail the join.
func muteJoinedPeer(ctx context.Context, api *gotd.Client, peer gotd.InputPeerClass, title string) {
	if peer == nil {
		slog.Warn("joined chat could not be muted: no peer in response", "title", title)
		return
	}
	if err := mutePeerRPC(ctx, api, peer); err != nil {
		slog.Warn("joined chat could not be muted", "title", title, "error", err)
		return
	}
	slog.Info("joined chat muted", "title", title)
}

// FetchPosts connects to Telegram via MTProto and fetches posts newer than watermarks.

// ============================================================================
