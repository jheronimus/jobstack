package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	tgfetch "jobstack/internal/fetch/telegram"

	_ "modernc.org/sqlite"
)

type channelStat struct {
	Messages int
	Rejected int
}

func main() {
	configDir := flag.String("config-dir", "/etc/jobstack", "directory containing the Telegram session file")
	sessionPath := flag.String("session", "", "explicit session file path (overrides -config-dir)")
	dbPath := flag.String("db", "/var/lib/jobstack/jobstack.db", "path to jobstack.db for ingestion statistics")
	leaveFlag := flag.String("leave", "", "comma-separated channel IDs to leave (empty = list only)")
	timeout := flag.Duration("timeout", 90*time.Second, "MTProto operation timeout")
	flag.Parse()

	appID, _ := strconv.Atoi(os.Getenv("TG_API_ID"))
	appHash := os.Getenv("TG_API_HASH")
	if appID == 0 {
		appID = tgfetch.DefaultAppID
	}
	if appHash == "" {
		appHash = tgfetch.DefaultAppHash
	}


	path := *sessionPath
	if path == "" {
		path = findSessionFile(*configDir)
	}
	if path == "" {
		fatal(fmt.Sprintf("no Telegram session file found in %s (use -session)", *configDir))
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	fetcher := tgfetch.NewFetcher(tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: path,
	})

	stats := readChannelStats(*dbPath)

	channels, err := fetcher.ListChannels(ctx)
	if err != nil {
		fatal(err.Error())
	}

	if strings.TrimSpace(*leaveFlag) == "" {
		printTable(channels, stats)
		return
	}

	ids, err := parseIDs(*leaveFlag)
	if err != nil {
		fatal(err.Error())
	}
	byID := make(map[int64]tgfetch.ChannelInfo)
	for _, ch := range channels {
		byID[ch.ID] = ch
	}

	fmt.Println("Leaving the following channels:")
	for _, id := range ids {
		title := "(not found in dialogs)"
		if ch, ok := byID[id]; ok {
			title = fmt.Sprintf("%q [t.me/%s]", ch.Title, ch.Username)
		}
		fmt.Printf("  %d  %s\n", id, title)
	}
	fmt.Println()

	results, err := fetcher.LeaveChannels(ctx, ids)
	if err != nil {
		fatal(err.Error())
	}

	var failed int
	for _, r := range results {
		if r.Err != nil {
			failed++
			fmt.Printf("FAIL  %-12d %v\n", r.ChannelID, r.Err)
			continue
		}
		fmt.Printf("LEFT  %-12d %s\n", r.ChannelID, r.Title)
	}
	fmt.Printf("\ndone: %d left, %d failed\n", len(results)-failed, failed)
	if failed > 0 {
		os.Exit(1)
	}
}

func printTable(channels []tgfetch.ChannelInfo, stats map[int64]channelStat) {
	type row struct {
		id       int64
		title    string
		username string
		msgs     int
		rejected int
		ratio    float64
	}

	var rows []row
	for _, ch := range channels {
		r := row{id: ch.ID, title: ch.Title, username: ch.Username}
		if st, ok := stats[ch.ID]; ok {
			r.msgs, r.rejected = st.Messages, st.Rejected
			if st.Messages > 0 {
				r.ratio = float64(st.Rejected) / float64(st.Messages)
			}
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].ratio != rows[j].ratio {
			return rows[i].ratio > rows[j].ratio
		}
		return rows[i].msgs > rows[j].msgs
	})

	fmt.Printf("%-13s %-38s %-24s %6s %6s %7s\n", "CHANNEL ID", "TITLE", "USERNAME", "MSGS", "REJ", "REJ%")
	for _, r := range rows {
		fmt.Printf("%-13d %-38.38s %-24.24s %6d %6d %6.0f%%\n",
			r.id, r.title, r.username, r.msgs, r.rejected, r.ratio*100)
	}
	fmt.Printf("\n%d channels total (stats from local jobstack.db)\n", len(rows))
}

func readChannelStats(dbPath string) map[int64]channelStat {
	stats := make(map[int64]channelStat)
	if dbPath == "" {
		return stats
	}
	st, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		fmt.Fprintf(os.Stderr, "warn: cannot open db %s: %v\n", dbPath, err)
		return stats
	}
	defer func() { _ = st.Close() }()

	const q = `
	SELECT ch, COUNT(*) AS msgs, SUM(rej) FROM (
		SELECT CAST(substr(a.id, 4, instr(substr(a.id, 4), ':') - 1) AS INTEGER) AS ch,
		       CASE WHEN j.ads_id IS NULL THEN 1 ELSE 0 END AS rej
		FROM ads a LEFT JOIN jobs j ON j.ads_id = a.id
		WHERE a.source = 'telegram'
	) GROUP BY ch;`

	rows, err := st.Query(q)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warn: cannot query stats: %v\n", err)
		return stats
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			id        int64
			msgs, rej int
		)
		if err := rows.Scan(&id, &msgs, &rej); err != nil {
			continue
		}
		stats[id] = channelStat{Messages: msgs, Rejected: rej}
	}
	return stats
}

func parseIDs(raw string) ([]int64, error) {
	var ids []int64
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid channel id %q", part)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no channel ids given")
	}
	return ids, nil
}

func findSessionFile(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "session.session"),
		filepath.Join(configDir, "anon.session"),
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.Size() > 0 {
			return c
		}
	}
	return ""
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "error:", msg)
	os.Exit(1)
}
